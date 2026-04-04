package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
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

// Request is a command from the CLI to the daemon.
type Request struct {
	Cmd     string   `json:"cmd"`               // run, stop, restart, status, attach, kill_ghost
	Name    string   `json:"name"`              // process name
	Profile string   `json:"profile,omitempty"` // arg profile name
	Args    []string `json:"args,omitempty"`    // raw pass-through args
	// for kill_ghost
	PID   int  `json:"pid,omitempty"`
	Debug bool `json:"debug,omitempty"` // launch under Delve
}

// Response is the daemon's reply.
type Response struct {
	OK    bool        `json:"ok"`
	Error string      `json:"error,omitempty"`
	Data  interface{} `json:"data,omitempty"`
}

// LogEvent is a single log entry sent over the attach stream.
type LogEvent struct {
	Time       string            `json:"time"`
	Stream     string            `json:"stream,omitempty"` // stdout, stderr, system, build (raw)
	Text       string            `json:"text"`
	Level      string            `json:"level,omitempty"` // debug, info, warn, error
	Component  string            `json:"component,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
	SourceFile string            `json:"source_file,omitempty"`
	SourceLine int               `json:"source_line,omitempty"`
	SourceFunc string            `json:"source_func,omitempty"`
	EntryType  string            `json:"entry_type,omitempty"` // standard, ascii, dump, profile
	Structured bool              `json:"structured,omitempty"`
}

// ProcessInfo is returned by status commands.
type ProcessInfo struct {
	Name      string `json:"name"`
	State     string `json:"state"`
	PID       int    `json:"pid"`
	Lang      string `json:"lang"`
	ExitCode  int    `json:"exit_code"`
	Restarts  int    `json:"restarts"`
	StartedAt string `json:"started_at,omitempty"`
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

func (d *Daemon) handleConn(conn net.Conn) {
	decoder := json.NewDecoder(conn)
	var req Request
	if err := decoder.Decode(&req); err != nil {
		if err != io.EOF {
			writeResponse(conn, Response{OK: false, Error: "invalid request"})
		}
		conn.Close()
		return
	}

	// attach is special — long-lived streaming connection
	if req.Cmd == "attach" {
		d.handleAttach(conn, req.Name)
		return
	}

	defer conn.Close()
	resp := d.handleRequest(req)
	writeResponse(conn, resp)
}

func writeResponse(conn net.Conn, resp Response) {
	data, _ := json.Marshal(resp)
	conn.Write(data)
	conn.Write([]byte("\n"))
}

func (d *Daemon) handleRequest(req Request) Response {
	switch req.Cmd {
	case "run":
		return d.cmdRun(req.Name, req.Profile, req.Args, req.Debug)
	case "stop":
		return d.cmdStop(req.Name)
	case "restart":
		return d.cmdRestart(req.Name)
	case "status":
		return d.cmdStatus()
	case "status_one":
		return d.cmdStatusOne(req.Name)
	case "kill_ghost":
		return d.cmdKillGhost(req.PID)
	case "reload":
		return d.cmdReload()
	case "metrics":
		return d.cmdMetrics()
	case "trace_set":
		if len(req.Args) == 0 {
			return Response{OK: false, Error: "missing function name"}
		}
		return d.cmdTraceSet(req.Name, req.Args[0])
	case "trace_list":
		return d.cmdTraceList(req.Name)
	case "trace_clear":
		id := constants.TraceClearAll
		if len(req.Args) > 0 {
			id = req.Args[0]
		}
		return d.cmdTraceClear(req.Name, id)
	default:
		return Response{OK: false, Error: fmt.Sprintf("unknown command: %s", req.Cmd)}
	}
}

func (d *Daemon) handleAttach(conn net.Conn, name string) {
	defer conn.Close()

	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		writeResponse(conn, Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)})
		return
	}

	// send OK header so client knows we're streaming
	writeResponse(conn, Response{OK: true, Data: map[string]string{"state": p.GetState().String()}})

	encoder := json.NewEncoder(conn)

	// send backlog
	for _, line := range p.GetLogs() {
		if err := encoder.Encode(logLineToEvent(line)); err != nil {
			return
		}
	}

	// subscribe to new lines
	ch := make(chan process.LogLine, attachSubscriberBufSize)
	unsub := p.Subscribe(func(line process.LogLine) {
		select {
		case ch <- line:
		default:
		}
	})
	defer unsub()

	for {
		select {
		case line := <-ch:
			if err := encoder.Encode(logLineToEvent(line)); err != nil {
				return
			}
		case <-d.quit:
			return
		}
	}
}

func (d *Daemon) cmdRun(name string, profile string, extraArgs []string, debug bool) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	// validate profile exists if specified
	if profile != "" && profile != "--" {
		if _, ok := p.Config.Args[profile]; !ok {
			available := make([]string, 0, len(p.Config.Args))
			for k := range p.Config.Args {
				available = append(available, k)
			}
			if len(available) == 0 {
				return Response{OK: false, Error: fmt.Sprintf("no arg profiles configured for %s", name)}
			}
			return Response{OK: false, Error: fmt.Sprintf("unknown arg profile %q for %s. Available: %v", profile, name, available)}
		}
	}

	// resolve the run command with profile/args
	p.SetRunCmd(p.Config.ResolveRunCmd(profile, extraArgs))

	// ghost detection
	ghostPID, _ := process.FindGhostPID(p.Config)
	if ghostPID > 0 {
		return Response{
			OK:    false,
			Error: fmt.Sprintf("found existing process (pid %d) that may be a prior instance of %s. Use 'ascii kill-ghost %s' or stop it manually.", ghostPID, name, name),
			Data:  map[string]int{"ghost_pid": ghostPID},
		}
	}

	// build
	if err := p.Build(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	// start
	var startErr error
	if debug {
		startErr = p.StartDebug()
	} else {
		startErr = p.Start()
	}
	if startErr != nil {
		return Response{OK: false, Error: startErr.Error()}
	}

	gitCommit, gitBranch, gitDirty := gitContextForPath(p.Config.Path)

	pid := p.GetPID()
	runID := newRunID(name)
	d.mu.Lock()
	d.pidIndex[pid] = p
	d.runIDs[name] = runID
	d.mu.Unlock()

	if d.ingestor != nil {
		if err := d.ingestor.BeginRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			StartedAt:   time.Now(),
			Status:      constants.RunStatusRunning,
			GitCommit:   gitCommit,
			GitBranch:   gitBranch,
			GitDirty:    gitDirty,
		}); err != nil {
			_ = p.Stop()
			d.mu.Lock()
			delete(d.pidIndex, pid)
			delete(d.runIDs, name)
			d.mu.Unlock()
			return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store: %v", err)}
		}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": pid, "run_id": runID}}
}

func (d *Daemon) cmdStop(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	pid := p.GetPID()
	if err := p.Stop(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	var runID string
	d.mu.Lock()
	delete(d.pidIndex, pid)
	runID = d.runIDs[name]
	delete(d.runIDs, name)
	d.mu.Unlock()

	if d.ingestor != nil && runID != "" {
		if err := d.ingestor.EndRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			EndedAt:     time.Now(),
			Status:      constants.RunStatusStopped,
		}); err != nil {
			return Response{OK: false, Error: fmt.Sprintf("process stopped but failed to finalize run store: %v", err)}
		}
	}

	return Response{OK: true}
}

func (d *Daemon) cmdRestart(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	oldPID := p.GetPID()

	d.mu.Lock()
	oldRunID := d.runIDs[name]
	d.mu.Unlock()

	if err := p.Restart(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	// end the old run before starting a new one
	if d.ingestor != nil && oldRunID != "" {
		_ = d.ingestor.EndRun(store.RunMeta{
			RunID:       oldRunID,
			ProcessName: name,
			EndedAt:     time.Now(),
			Status:      constants.RunStatusStopped,
		})
	}

	gitCommit, gitBranch, gitDirty := gitContextForPath(p.Config.Path)

	newPID := p.GetPID()
	runID := newRunID(name)
	d.mu.Lock()
	if oldPID > 0 {
		delete(d.pidIndex, oldPID)
	}
	d.pidIndex[newPID] = p
	d.runIDs[name] = runID
	d.mu.Unlock()

	if d.ingestor != nil {
		if err := d.ingestor.BeginRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			StartedAt:   time.Now(),
			Status:      constants.RunStatusRunning,
			GitCommit:   gitCommit,
			GitBranch:   gitBranch,
			GitDirty:    gitDirty,
		}); err != nil {
			_ = p.Stop()
			curPID := p.GetPID()
			d.mu.Lock()
			delete(d.pidIndex, curPID)
			delete(d.runIDs, name)
			d.mu.Unlock()
			return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store after restart: %v", err)}
		}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": newPID, "run_id": runID}}
}

func (d *Daemon) cmdStatus() Response {
	d.mu.Lock()
	procs := make([]*process.Process, 0, len(d.processes))
	for _, p := range d.processes {
		procs = append(procs, p)
	}
	d.mu.Unlock()

	infos := make([]ProcessInfo, 0, len(procs))
	for _, p := range procs {
		snap := p.Info()
		info := ProcessInfo{
			Name:     snap.Name,
			State:    snap.State.String(),
			PID:      snap.PID,
			Lang:     snap.Lang,
			ExitCode: snap.ExitCode,
			Restarts: snap.Restarts,
		}
		if !snap.StartedAt.IsZero() {
			info.StartedAt = snap.StartedAt.Format(constants.TimeFormatHMS)
		}
		infos = append(infos, info)
	}

	return Response{OK: true, Data: infos}
}

func (d *Daemon) cmdStatusOne(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	snap := p.Info()
	info := ProcessInfo{
		Name:     snap.Name,
		State:    snap.State.String(),
		PID:      snap.PID,
		Lang:     snap.Lang,
		ExitCode: snap.ExitCode,
		Restarts: snap.Restarts,
	}
	if !snap.StartedAt.IsZero() {
		info.StartedAt = snap.StartedAt.Format(constants.TimeFormatHMS)
	}

	return Response{OK: true, Data: info}
}

func (d *Daemon) cmdKillGhost(pid int) Response {
	if pid <= 0 {
		return Response{OK: false, Error: "invalid pid"}
	}
	if err := process.KillPID(pid); err != nil {
		return Response{OK: false, Error: fmt.Sprintf("failed to kill pid %d: %v", pid, err)}
	}
	return Response{OK: true}
}

func (d *Daemon) cmdReload() Response {
	cfg, err := config.Load(d.cfgPath)
	if err != nil {
		return Response{OK: false, Error: fmt.Sprintf("reload failed: %v", err)}
	}

	d.mu.Lock()
	d.cfg = cfg
	// add new processes, keep existing ones
	for name, pcfg := range cfg.Processes {
		if _, exists := d.processes[name]; !exists {
			d.processes[name] = process.New(name, pcfg)
		} else {
			// update config for existing process (only if stopped)
			if d.processes[name].GetState() == process.StateStopped {
				d.processes[name].Config = pcfg
			}
		}
	}
	// refresh PID index for currently running processes
	d.pidIndex = make(map[int]*process.Process)
	for _, p := range d.processes {
		snap := p.Info()
		if snap.PID > 0 && snap.State == process.StateRunning {
			d.pidIndex[snap.PID] = p
		}
	}
	for name := range d.runIDs {
		if _, exists := d.processes[name]; !exists {
			delete(d.runIDs, name)
		}
	}
	d.mu.Unlock()

	return Response{OK: true}
}

func (d *Daemon) cmdMetrics() Response {
	metrics := map[string]interface{}{
		"route": map[string]int64{
			"received": d.routeReceived.Load(),
			"routed":   d.routeRouted.Load(),
			"unknown":  d.routeUnknown.Load(),
		},
	}

	if d.ingestor != nil {
		metrics["worker"] = d.ingestor.Stats()
	}
	if d.dbSink != nil {
		metrics["duckdb"] = d.dbSink.Stats()
	}

	return Response{OK: true, Data: metrics}
}

func (d *Daemon) cmdTraceSet(name, funcName string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode (use: ascii run --debug %s)", name, name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}
	tp, err := dc.SetTracepoint(funcName)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: map[string]interface{}{"id": tp.ID, "func": tp.FuncName}}
}

func (d *Daemon) cmdTraceList(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode", name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}
	tps, err := dc.ListTracepoints()
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	var list []map[string]interface{}
	for _, tp := range tps {
		list = append(list, map[string]interface{}{
			"id":        tp.ID,
			"func":      tp.FuncName,
			"hit_count": tp.HitCount,
		})
	}
	return Response{OK: true, Data: list}
}

func (d *Daemon) cmdTraceClear(name, idStr string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode", name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}

	id := -1 // clear all
	if idStr != constants.TraceClearAll {
		var err error
		id, err = strconv.Atoi(idStr)
		if err != nil {
			return Response{OK: false, Error: fmt.Sprintf("invalid tracepoint id: %s", idStr)}
		}
	}

	if err := dc.ClearTracepoint(id); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true}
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
