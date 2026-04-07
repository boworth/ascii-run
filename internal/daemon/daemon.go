package daemon

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	asciigrpc "github.com/bo/ascii/internal/grpc"
	"github.com/bo/ascii/internal/process"
	querysvc "github.com/bo/ascii/internal/query"
	"github.com/bo/ascii/internal/store"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	AsciiDir    = constants.AsciiDir
	SocketName  = "ascii.sock"
	PIDFileName = "ascii.pid"

	attachSubscriberBufSize = 256
)

// SocketPath returns the path to the daemon's unix socket.
func SocketPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, AsciiDir, SocketName)
}

// PIDPath returns the path to the daemon's PID file.
func PIDPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, AsciiDir, PIDFileName)
}

// AgentStorePath returns the path to the embedded DuckDB store file.
func AgentStorePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, AsciiDir, "agent_store.duckdb")
}

// EnsureDir creates ~/.ascii if it doesn't exist.
func EnsureDir() error {
	home, _ := os.UserHomeDir()
	return os.MkdirAll(filepath.Join(home, AsciiDir), constants.DirPerm)
}

// Daemon manages process lifecycle, daemon RPC transport, and structured log ingestion.
type Daemon struct {
	cfg     *config.Config
	cfgPath string

	processes map[string]*process.Process
	pidIndex  map[int]*process.Process
	runIDs    map[string]string

	listener   net.Listener
	grpcServer *asciigrpc.Server
	ingestor   *store.Worker
	dbSink     *store.DuckDBSink
	querySvc   *querysvc.DuckDBService

	routeReceived atomic.Int64
	routeRouted   atomic.Int64
	routeUnknown  atomic.Int64

	mu           sync.Mutex
	quit         chan struct{}
	shutdownOnce sync.Once
}

func New(cfgPath string, cfg *config.Config) *Daemon {
	daemon := &Daemon{
		cfg:       cfg,
		cfgPath:   cfgPath,
		processes: make(map[string]*process.Process),
		pidIndex:  make(map[int]*process.Process),
		runIDs:    make(map[string]string),
		ingestor:  store.NewWorker(store.Config{}),
		quit:      make(chan struct{}),
	}

	for processName, processCfg := range cfg.Processes {
		daemon.processes[processName] = process.New(processName, processCfg)
	}

	return daemon
}

// RouteLog routes structured logs from gRPC into the process log buffer and async store worker.
func (d *Daemon) RouteLog(pid int, processName string, entry *pb.LogEntry) {
	d.routeReceived.Add(1)

	targetProcess, runID := d.resolveRouteTarget(pid, processName)
	if targetProcess == nil {
		d.routeUnknown.Add(1)
		return
	}

	structuredLine := protoLogEntryToProcessLine(entry)
	targetProcess.AppendStructured(structuredLine)
	d.routeRouted.Add(1)

	if d.ingestor != nil {
		d.ingestor.Ingest(store.Input{
			RunID:       runID,
			ProcessName: targetProcess.Name,
			ProcessPID:  targetProcess.GetPID(),
			Entry:       entry,
			ReceivedAt:  time.Now(),
		})
	}
}

func (d *Daemon) resolveRouteTarget(pid int, processName string) (*process.Process, string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var targetProcess *process.Process
	if processName != "" {
		targetProcess = d.processes[processName]
	}

	if targetProcess == nil && pid > 0 {
		targetProcess = d.pidIndex[pid]
		if targetProcess == nil {
			for _, proc := range d.processes {
				if proc.GetPID() == pid {
					targetProcess = proc
					d.pidIndex[pid] = proc
					break
				}
			}
		}
	}

	if targetProcess == nil {
		return nil, ""
	}
	return targetProcess, d.runIDs[targetProcess.Name]
}

func protoLogEntryToProcessLine(entry *pb.LogEntry) process.LogLine {
	entryType := process.EntryStandard
	switch entry.Type {
	case pb.EntryType_ASCII:
		entryType = process.EntryASCII
	case pb.EntryType_DUMP:
		entryType = process.EntryDump
	case pb.EntryType_PROFILE:
		entryType = process.EntryProfile
	case pb.EntryType_TRACE:
		entryType = process.EntryTrace
	}

	fields := make(map[string]string, len(entry.Fields))
	for _, field := range entry.Fields {
		if field == nil {
			continue
		}
		fields[field.Key] = field.Value
	}

	timestamp := time.Now()
	if entry.Time != nil {
		timestamp = entry.Time.AsTime()
	}

	line := process.LogLine{
		Time:      timestamp,
		Text:      entry.Message,
		Level:     strings.ToLower(entry.Level.String()),
		Component: entry.Component,
		Fields:    fields,
		Type:      entryType,
	}

	if entry.Source != nil {
		line.SourceFile = entry.Source.File
		line.SourceLine = int(entry.Source.Line)
		line.SourceFunc = entry.Source.Func
	}

	return line
}

// Run starts the daemon: PID file, unix socket transport, background ingestor, and gRPC server.
func (d *Daemon) Run() error {
	if err := EnsureDir(); err != nil {
		return fmt.Errorf("creating ascii dir: %w", err)
	}

	if err := os.WriteFile(PIDPath(), []byte(fmt.Sprintf("%d", os.Getpid())), constants.FilePerm); err != nil {
		return fmt.Errorf("writing pid file: %w", err)
	}
	defer os.Remove(PIDPath())

	socketPath := SocketPath()
	_ = os.Remove(socketPath) // remove stale socket from previous daemon crash

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	d.listener = listener
	defer listener.Close()
	defer os.Remove(socketPath)

	if err := d.startIngestion(); err != nil {
		return err
	}

	// Share the existing DuckDB connection with the query service.
	if d.dbSink != nil && d.dbSink.DB() != nil {
		d.querySvc = querysvc.NewDuckDBServiceFromDB(d.dbSink.DB())
	}

	d.grpcServer = asciigrpc.New(d)
	if err := d.grpcServer.Listen(); err != nil {
		return fmt.Errorf("grpc server: %w", err)
	}
	go func() {
		if err := d.grpcServer.Serve(); err != nil {
			fmt.Fprintf(os.Stderr, "grpc server error: %v\n", err)
		}
	}()

	d.installSignalHandler()

	fmt.Fprintf(os.Stderr, "ascii daemon running (pid %d, socket %s)\n", os.Getpid(), socketPath)

	for {
		conn, err := listener.Accept()
		if err != nil {
			select {
			case <-d.quit:
				return nil
			default:
				continue
			}
		}
		go d.handleConnection(conn)
	}
}

func (d *Daemon) startIngestion() error {
	if d.ingestor == nil {
		return nil
	}

	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: AgentStorePath()})
	if err != nil {
		return fmt.Errorf("init embedded duckdb store: %w", err)
	}
	d.dbSink = sink
	d.ingestor.SetSink(sink)
	d.ingestor.Start()
	return nil
}

func (d *Daemon) installSignalHandler() {
	signalCh := make(chan os.Signal, 1)
	signal.Notify(signalCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-signalCh
		d.Shutdown()
	}()
}

func (d *Daemon) Shutdown() {
	d.shutdownOnce.Do(func() {
		fmt.Fprintf(os.Stderr, "ascii daemon shutting down\n")
		close(d.quit)

		if d.grpcServer != nil {
			d.grpcServer.Stop()
		}

		runsToFinalize := d.stopRunningProcesses()
		d.finalizeRuns(runsToFinalize)

		if d.ingestor != nil {
			d.ingestor.Stop()
		}
		if d.querySvc != nil {
			// Don't close — shared connection with dbSink.
			d.querySvc = nil
		}
		if d.dbSink != nil {
			_ = d.dbSink.Close()
			d.dbSink = nil
		}
		if d.listener != nil {
			_ = d.listener.Close()
		}
	})
}

func (d *Daemon) stopRunningProcesses() map[string]string {
	d.mu.Lock()

	var waitGroup sync.WaitGroup
	for _, proc := range d.processes {
		if proc.GetState() == process.StateRunning {
			waitGroup.Add(1)
			go func(proc *process.Process) {
				defer waitGroup.Done()
				_ = proc.Stop()
			}(proc)
		}
	}

	runs := make(map[string]string, len(d.runIDs))
	for processName, runID := range d.runIDs {
		runs[processName] = runID
	}
	d.runIDs = make(map[string]string)
	d.mu.Unlock()

	waitGroup.Wait()
	return runs
}

func (d *Daemon) finalizeRuns(runs map[string]string) {
	if d.ingestor == nil {
		return
	}

	endedAt := time.Now()
	for processName, runID := range runs {
		if runID == "" {
			continue
		}
		_ = d.ingestor.EndRun(store.RunMeta{
			RunID:       runID,
			ProcessName: processName,
			EndedAt:     endedAt,
			Status:      constants.RunStatusStopped,
		})
	}
}

func logLineToEvent(line process.LogLine) LogEvent {
	event := LogEvent{
		Time:       line.Time.Format(constants.TimeFormatHMS),
		Stream:     line.Stream,
		Text:       line.Text,
		Level:      line.Level,
		Component:  line.Component,
		Fields:     line.Fields,
		SourceFile: line.SourceFile,
		SourceLine: line.SourceLine,
		SourceFunc: line.SourceFunc,
		Structured: line.Structured,
	}

	switch line.Type {
	case process.EntryASCII:
		event.EntryType = "ascii"
	case process.EntryDump:
		event.EntryType = "dump"
	case process.EntryProfile:
		event.EntryType = "profile"
	case process.EntryTrace:
		event.EntryType = "trace"
	default:
		event.EntryType = "standard"
	}

	return event
}

// processLineToProtoEntry converts a process.LogLine back to a pb.LogEntry
// for feeding into the ingestion pipeline (used for trace events from Delve).
func processLineToProtoEntry(line process.LogLine) *pb.LogEntry {
	level := pb.Level_DEBUG
	switch line.Level {
	case "info":
		level = pb.Level_INFO
	case "warn":
		level = pb.Level_WARN
	case "error":
		level = pb.Level_ERROR
	}

	entryType := pb.EntryType_STANDARD
	switch line.Type {
	case process.EntryASCII:
		entryType = pb.EntryType_ASCII
	case process.EntryDump:
		entryType = pb.EntryType_DUMP
	case process.EntryProfile:
		entryType = pb.EntryType_PROFILE
	case process.EntryTrace:
		entryType = pb.EntryType_TRACE
	}

	var fields []*pb.Field
	for k, v := range line.Fields {
		fields = append(fields, &pb.Field{Key: k, Value: v})
	}

	entry := &pb.LogEntry{
		Time:      timestamppb.New(line.Time),
		Level:     level,
		Type:      entryType,
		Component: line.Component,
		Message:   line.Text,
		Fields:    fields,
	}

	if line.SourceFunc != "" || line.SourceFile != "" {
		entry.Source = &pb.SourceLocation{
			File: line.SourceFile,
			Line: int32(line.SourceLine),
			Func: line.SourceFunc,
		}
	}

	return entry
}

func gitContextForPath(path string) (commit, branch string, dirty bool) {
	if strings.TrimSpace(path) == "" {
		return "", "", false
	}

	runGit := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = path
		output, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(output)), nil
	}

	if value, err := runGit("rev-parse", "--short", "HEAD"); err == nil {
		commit = value
	}
	if value, err := runGit("branch", "--show-current"); err == nil {
		branch = value
	}
	if value, err := runGit("status", "--porcelain"); err == nil {
		dirty = strings.TrimSpace(value) != ""
	}

	return commit, branch, dirty
}

// IsRunning checks if a daemon is already running by trying to connect to the socket.
func IsRunning() bool {
	conn, err := net.Dial("unix", SocketPath())
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func newRunID(processName string) string {
	return fmt.Sprintf("%s-%d", processName, time.Now().UnixNano())
}

// SendRequest sends a request to the running daemon and returns the response.
func SendRequest(req Request) (*Response, error) {
	conn, err := net.Dial("unix", SocketPath())
	if err != nil {
		return nil, fmt.Errorf("cannot connect to daemon (is it running?): %w", err)
	}
	defer conn.Close()

	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encoding request: %w", err)
	}
	if _, err := conn.Write(data); err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}
	if _, err := conn.Write([]byte("\n")); err != nil {
		return nil, fmt.Errorf("sending request terminator: %w", err)
	}

	var resp Response
	decoder := json.NewDecoder(conn)
	if err := decoder.Decode(&resp); err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	return &resp, nil
}
