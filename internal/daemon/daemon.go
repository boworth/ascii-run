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
	"github.com/bo/ascii/internal/store"
	pb "github.com/bo/ascii/proto/logpb"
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

// Daemon is the core process manager.
type Daemon struct {
	cfg        *config.Config
	cfgPath    string
	processes  map[string]*process.Process
	pidIndex   map[int]*process.Process
	runIDs     map[string]string
	listener   net.Listener
	grpcServer *asciigrpc.Server
	ingestor   *store.Worker
	dbSink     *store.DuckDBSink

	routeReceived atomic.Int64
	routeRouted   atomic.Int64
	routeUnknown  atomic.Int64

	mu           sync.Mutex
	quit         chan struct{}
	shutdownOnce sync.Once
}

func New(cfgPath string, cfg *config.Config) *Daemon {
	d := &Daemon{
		cfg:       cfg,
		cfgPath:   cfgPath,
		processes: make(map[string]*process.Process),
		pidIndex:  make(map[int]*process.Process),
		runIDs:    make(map[string]string),
		ingestor:  store.NewWorker(store.Config{}),
		quit:      make(chan struct{}),
	}

	// initialize process objects for all configured processes
	for name, pcfg := range cfg.Processes {
		d.processes[name] = process.New(name, pcfg)
	}

	return d
}

// RouteLog receives a structured log entry from the gRPC server and routes it
// to the correct process by explicit process name first, then PID fallback.
func (d *Daemon) RouteLog(pid int, processName string, entry *pb.LogEntry) {
	d.routeReceived.Add(1)
	d.mu.Lock()
	var target *process.Process
	var runID string
	if processName != "" {
		target = d.processes[processName]
	}
	if target == nil && pid > 0 {
		target = d.pidIndex[pid]
		if target == nil {
			for _, p := range d.processes {
				if p.GetPID() == pid {
					target = p
					d.pidIndex[pid] = p
					break
				}
			}
		}
	}
	if target != nil {
		runID = d.runIDs[target.Name]
	}
	d.mu.Unlock()

	if target == nil {
		d.routeUnknown.Add(1)
		return // unknown sender, drop
	}

	// convert proto entry to LogLine
	level := strings.ToLower(entry.Level.String())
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
	for _, f := range entry.Fields {
		if f == nil {
			continue
		}
		fields[f.Key] = f.Value
	}

	ts := time.Now()
	if entry.Time != nil {
		ts = entry.Time.AsTime()
	}

	var srcFile, srcFunc string
	var srcLine int
	if entry.Source != nil {
		srcFile = entry.Source.File
		srcLine = int(entry.Source.Line)
		srcFunc = entry.Source.Func
	}

	line := process.LogLine{
		Time:       ts,
		Text:       entry.Message,
		Level:      level,
		Component:  entry.Component,
		Fields:     fields,
		SourceFile: srcFile,
		SourceLine: srcLine,
		SourceFunc: srcFunc,
		Type:       entryType,
	}

	target.AppendStructured(line)
	d.routeRouted.Add(1)

	if d.ingestor != nil {
		d.ingestor.Ingest(store.Input{
			RunID:       runID,
			ProcessName: target.Name,
			ProcessPID:  target.GetPID(),
			Entry:       entry,
			ReceivedAt:  time.Now(),
		})
	}
}

// Run starts the daemon: writes PID file, listens on unix socket, handles signals.
func (d *Daemon) Run() error {
	if err := EnsureDir(); err != nil {
		return fmt.Errorf("creating ascii dir: %w", err)
	}

	// write PID file
	if err := os.WriteFile(PIDPath(), []byte(fmt.Sprintf("%d", os.Getpid())), constants.FilePerm); err != nil {
		return fmt.Errorf("writing pid file: %w", err)
	}
	defer os.Remove(PIDPath())

	// clean up stale socket
	sockPath := SocketPath()
	os.Remove(sockPath)

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	d.listener = listener
	defer listener.Close()
	defer os.Remove(sockPath)

	if d.ingestor != nil {
		dbSink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: AgentStorePath()})
		if err != nil {
			return fmt.Errorf("init embedded duckdb store: %w", err)
		}
		d.dbSink = dbSink
		d.ingestor.SetSink(dbSink)
		d.ingestor.Start()
	}

	// start gRPC log server
	d.grpcServer = asciigrpc.New(d)
	if err := d.grpcServer.Listen(); err != nil {
		return fmt.Errorf("grpc server: %w", err)
	}
	go func() {
		if err := d.grpcServer.Serve(); err != nil {
			fmt.Fprintf(os.Stderr, "grpc server error: %v\n", err)
		}
	}()

	// handle signals
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigs
		d.Shutdown()
	}()

	fmt.Fprintf(os.Stderr, "ascii daemon running (pid %d, socket %s)\n", os.Getpid(), sockPath)

	// accept connections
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
		go d.handleConn(conn)
	}
}

func (d *Daemon) Shutdown() {
	d.shutdownOnce.Do(func() {
		fmt.Fprintf(os.Stderr, "ascii daemon shutting down\n")
		close(d.quit)

		// stop gRPC server
		if d.grpcServer != nil {
			d.grpcServer.Stop()
		}

		// stop all running processes
		d.mu.Lock()
		var wg sync.WaitGroup
		for _, p := range d.processes {
			if p.GetState() == process.StateRunning {
				wg.Add(1)
				go func(p *process.Process) {
					defer wg.Done()
					_ = p.Stop()
				}(p)
			}
		}
		runs := make(map[string]string, len(d.runIDs))
		for name, runID := range d.runIDs {
			runs[name] = runID
		}
		d.runIDs = make(map[string]string)
		d.mu.Unlock()
		wg.Wait()

		// finalize runs while DB is still open
		if d.ingestor != nil {
			for name, runID := range runs {
				if runID == "" {
					continue
				}
				_ = d.ingestor.EndRun(store.RunMeta{
					RunID:       runID,
					ProcessName: name,
					EndedAt:     time.Now(),
					Status:      constants.RunStatusStopped,
				})
			}
		}

		if d.ingestor != nil {
			d.ingestor.Stop()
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

func logLineToEvent(line process.LogLine) LogEvent {
	ev := LogEvent{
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
		ev.EntryType = "ascii"
	case process.EntryDump:
		ev.EntryType = "dump"
	case process.EntryProfile:
		ev.EntryType = "profile"
	case process.EntryTrace:
		ev.EntryType = "trace"
	default:
		ev.EntryType = "standard"
	}
	return ev
}

func gitContextForPath(path string) (commit, branch string, dirty bool) {
	if strings.TrimSpace(path) == "" {
		return "", "", false
	}

	run := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = path
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}

	if v, err := run("rev-parse", "--short", "HEAD"); err == nil {
		commit = v
	}
	if v, err := run("branch", "--show-current"); err == nil {
		branch = v
	}
	if v, err := run("status", "--porcelain"); err == nil {
		dirty = strings.TrimSpace(v) != ""
	}

	return commit, branch, dirty
}

// IsRunning checks if a daemon is already running by trying to connect to the socket.
func IsRunning() bool {
	conn, err := net.Dial("unix", SocketPath())
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// SendRequest sends a request to the running daemon and returns the response.
func newRunID(processName string) string {
	return fmt.Sprintf("%s-%d", processName, time.Now().UnixNano())
}

func SendRequest(req Request) (*Response, error) {
	conn, err := net.Dial("unix", SocketPath())
	if err != nil {
		return nil, fmt.Errorf("cannot connect to daemon (is it running?): %w", err)
	}
	defer conn.Close()

	data, _ := json.Marshal(req)
	conn.Write(data)
	conn.Write([]byte("\n"))

	var resp Response
	decoder := json.NewDecoder(conn)
	if err := decoder.Decode(&resp); err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	return &resp, nil
}
