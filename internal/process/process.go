package process

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	"github.com/bo/ascii/internal/delve"
)

type State int

const (
	StateStopped State = iota
	StateBuilding
	StateRunning
	StateCrashed
	StateStopping
)

const maxLogLines = 1500

func (s State) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateBuilding:
		return "building"
	case StateRunning:
		return "running"
	case StateCrashed:
		return "crashed"
	case StateStopping:
		return "stopping"
	default:
		return "unknown"
	}
}

// EntryType distinguishes standard log lines from special display types.
type EntryType int

const (
	EntryStandard EntryType = iota
	EntryASCII              // pre-formatted display block
	EntryDump               // backend-only trace data
	EntryProfile            // aggregated profiler stats
	EntryTrace              // delve tracepoint capture
)

// LogLine represents a single log entry, either raw (captured from stdout/stderr)
// or structured (received via gRPC from the logger client).
type LogLine struct {
	Time       time.Time
	Stream     string            // "stdout", "stderr", "system", "build" (raw capture)
	Text       string            // raw text or message
	Level      string            // "debug", "info", "warn", "error" (empty for raw)
	Component  string            // auto-detected package name (empty for raw)
	Fields     map[string]string // structured key-value pairs
	SourceFile string
	SourceLine int
	SourceFunc string
	Type       EntryType
	Structured bool // true when entry came via gRPC, false for raw stdout/stderr capture
}

// Snapshot is a consistent, point-in-time view of mutable process fields.
// Obtain one via Process.Info().
type Snapshot struct {
	Name      string
	State     State
	PID       int
	ExitCode  int
	StartedAt time.Time
	StoppedAt time.Time
	Restarts  int
	DebugMode bool
	Lang      string
	RunCmd    string
}

type Process struct {
	Name   string
	Config *config.ProcessConfig

	// guarded by mu — use accessor methods or Info() from outside the package
	runCmd    string // resolved run command (with profile/args applied)
	state     State
	pid       int
	exitCode  int
	startedAt time.Time
	stoppedAt time.Time
	restarts  int
	debugMode bool

	cmd         *exec.Cmd
	waitDone    chan struct{}
	mu          sync.Mutex
	logBuf      []LogLine                // fixed-size ring storage
	logHead     int                      // oldest entry index in logBuf
	logCount    int                      // number of valid entries in logBuf
	subscribers map[uint64]func(LogLine) // attach clients
	subID       uint64

	// stdout/stderr fallback log file — only opened when needed
	rawLogFile *os.File
	rawLogPath string

	// debug mode (Delve)
	delveClient *delve.Client
}

// Info returns a consistent snapshot of the process's mutable status fields.
func (p *Process) Info() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Snapshot{
		Name:      p.Name,
		State:     p.state,
		PID:       p.pid,
		ExitCode:  p.exitCode,
		StartedAt: p.startedAt,
		StoppedAt: p.stoppedAt,
		Restarts:  p.restarts,
		DebugMode: p.debugMode,
		Lang:      p.Config.Lang,
		RunCmd:    p.runCmd,
	}
}

// GetState returns the current process state.
func (p *Process) GetState() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// GetPID returns the current process PID.
func (p *Process) GetPID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pid
}

// IsDebugMode returns whether the process is running under Delve.
func (p *Process) IsDebugMode() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.debugMode
}

// SetRunCmd sets the resolved run command under the process lock.
func (p *Process) SetRunCmd(cmd string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runCmd = cmd
}

func New(name string, cfg *config.ProcessConfig) *Process {
	return &Process{
		Name:        name,
		Config:      cfg,
		state:       StateStopped,
		logBuf:      make([]LogLine, maxLogLines),
		subscribers: make(map[uint64]func(LogLine)),
	}
}

// Subscribe registers a callback for new log lines. Returns an unsubscribe function.
func (p *Process) Subscribe(fn func(LogLine)) func() {
	p.mu.Lock()
	p.subID++
	id := p.subID
	p.subscribers[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.subscribers, id)
		p.mu.Unlock()
	}
}

// SwapLogCallback is a convenience for single-callback use. Returns the previous callback.
// Deprecated: use Subscribe instead.
func (p *Process) SwapLogCallback(fn func(LogLine)) func(LogLine) {
	// no-op compatibility — attach uses Subscribe now
	return nil
}

func (p *Process) GetLogs() []LogLine {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]LogLine, p.logCount)
	for i := 0; i < p.logCount; i++ {
		idx := (p.logHead + i) % maxLogLines
		out[i] = p.logBuf[idx]
	}
	return out
}

// AppendStructured adds a structured log entry from the gRPC logger client.
func (p *Process) AppendStructured(line LogLine) {
	line.Structured = true
	p.appendLine(line)
}

func (p *Process) appendLog(stream, text string) {
	p.appendLine(LogLine{Time: time.Now(), Stream: stream, Text: text})
}

func (p *Process) appendLine(line LogLine) {
	p.mu.Lock()
	if p.logCount < maxLogLines {
		idx := (p.logHead + p.logCount) % maxLogLines
		p.logBuf[idx] = line
		p.logCount++
	} else {
		p.logBuf[p.logHead] = line
		p.logHead = (p.logHead + 1) % maxLogLines
	}

	subs := make([]func(LogLine), 0, len(p.subscribers))
	for _, fn := range p.subscribers {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	for _, fn := range subs {
		fn(line)
	}
}

// Build runs the build command in the process's working directory.
// Clears prior logs — each run starts fresh.
func (p *Process) Build() error {
	p.mu.Lock()
	p.state = StateBuilding
	p.logHead = 0
	p.logCount = 0
	p.exitCode = -1
	p.pid = 0
	p.restarts = 0
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("building: %s", p.Config.Build))

	cmd := exec.Command("sh", "-c", p.Config.Build)
	cmd.Dir = p.Config.Path
	cmd.Env = p.buildEnv()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.mu.Lock()
		p.state = StateStopped
		p.mu.Unlock()
		return fmt.Errorf("build stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		p.mu.Lock()
		p.state = StateStopped
		p.mu.Unlock()
		return fmt.Errorf("build stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		p.mu.Lock()
		p.state = StateStopped
		p.mu.Unlock()
		p.appendLog("system", fmt.Sprintf("build failed: %v", err))
		return fmt.Errorf("build start failed: %w", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		p.captureCmdOutput("build", stdout)
	}()
	go func() {
		defer wg.Done()
		p.captureCmdOutput("build", stderr)
	}()

	err = cmd.Wait()
	wg.Wait()

	if err != nil {
		p.mu.Lock()
		p.state = StateStopped
		p.mu.Unlock()
		p.appendLog("system", fmt.Sprintf("build failed: %v", err))
		return fmt.Errorf("build failed: %w", err)
	}

	p.appendLog("system", "build succeeded")
	return nil
}

// Start spawns the process. Call Build() first if needed.
func (p *Process) Start() error {
	p.mu.Lock()
	if p.state == StateRunning {
		p.mu.Unlock()
		return fmt.Errorf("process %s is already running", p.Name)
	}
	runCmd := p.runCmd
	p.mu.Unlock()

	if runCmd == "" {
		runCmd = p.Config.Run
	}
	cmd := exec.Command("sh", "-c", runCmd)
	cmd.Dir = p.Config.Path
	env := p.buildEnv()
	env = append(env, "ASCII_PROCESS_NAME="+p.Name)
	cmd.Env = env
	// detach from terminal — process group leader
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		p.mu.Lock()
		p.state = StateStopped
		p.mu.Unlock()
		return fmt.Errorf("start failed: %w", err)
	}

	p.mu.Lock()
	p.cmd = cmd
	p.waitDone = make(chan struct{})
	p.pid = cmd.Process.Pid
	p.state = StateRunning
	p.startedAt = time.Now()
	p.exitCode = -1
	pid := p.pid
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("started (pid %d)", pid))

	// capture stdout/stderr in background
	go p.captureStream("stdout", bufio.NewScanner(stdout))
	go p.captureStream("stderr", bufio.NewScanner(stderr))

	// wait for exit in background
	go p.waitForExit(cmd)

	return nil
}

// StartDebug launches the process under Delve in headless mode for tracing.
// The run command must resolve to a direct binary path, not a shell/make command.
func (p *Process) StartDebug() error {
	p.mu.Lock()
	if p.state == StateRunning {
		p.mu.Unlock()
		return fmt.Errorf("process %s is already running", p.Name)
	}
	p.mu.Unlock()

	if p.Config.Lang != "go" {
		return fmt.Errorf("debug mode only supports Go processes (lang: %s)", p.Config.Lang)
	}

	binaryPath, args := p.resolveDebugBinary()
	if binaryPath == "" {
		return fmt.Errorf("debug mode requires a direct binary path, not a shell/make command; set 'run' to a binary path in ascii.yaml")
	}

	// make binary path absolute relative to project dir
	if !filepath.IsAbs(binaryPath) {
		binaryPath = filepath.Join(p.Config.Path, binaryPath)
	}

	if _, err := os.Stat(binaryPath); err != nil {
		return fmt.Errorf("binary not found at %s (did you run build first?): %w", binaryPath, err)
	}

	env := p.buildEnv()
	env = append(env, "ASCII_PROCESS_NAME="+p.Name)

	client, err := delve.StartSession(p.Name, binaryPath, args, p.Config.Path, env)
	if err != nil {
		return fmt.Errorf("debug start failed: %w", err)
	}

	p.mu.Lock()
	p.delveClient = client
	p.debugMode = true
	p.pid = client.TargetPID()
	p.state = StateRunning
	p.startedAt = time.Now()
	p.exitCode = -1
	p.waitDone = make(chan struct{})
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("started in debug mode (pid %d, dlv pid %d)", client.TargetPID(), client.DlvCmd().Process.Pid))

	// wire trace callback
	client.OnTrace(func(ev delve.TraceEvent) {
		fields := make(map[string]string)
		for _, arg := range ev.Args {
			fields["arg."+arg.Name] = arg.Value
		}
		for _, ret := range ev.ReturnVals {
			fields["ret."+ret.Name] = ret.Value
		}
		fields["goroutine"] = fmt.Sprintf("%d", ev.GoroutineID)
		fields["hit_count"] = fmt.Sprintf("%d", ev.HitCount)

		line := LogLine{
			Time:       ev.Time,
			Text:       fmt.Sprintf("trace: %s", ev.FuncName),
			Level:      "debug",
			Component:  "delve",
			Fields:     fields,
			SourceFunc: ev.FuncName,
			Type:       EntryTrace,
			Structured: true,
		}
		p.AppendStructured(line)
	})

	// run event loop in background
	go func() {
		defer func() {
			p.mu.Lock()
			if p.state == StateRunning {
				p.state = StateStopped
				p.stoppedAt = time.Now()
			}
			close(p.waitDone)
			p.mu.Unlock()
		}()

		if err := client.RunEventLoop(); err != nil {
			p.appendLog("system", fmt.Sprintf("delve session ended: %v", err))
		} else {
			p.appendLog("system", "process exited (debug mode)")
		}
	}()

	return nil
}

// resolveDebugBinary extracts the binary path and args from the run command.
// Returns empty string if the command can't be resolved to a direct binary.
func (p *Process) resolveDebugBinary() (string, []string) {
	p.mu.Lock()
	runCmd := p.runCmd
	p.mu.Unlock()
	if runCmd == "" {
		runCmd = p.Config.Run
	}

	// skip make commands — can't pass to Delve
	if strings.HasPrefix(runCmd, "make ") {
		return "", nil
	}

	parts := strings.Fields(runCmd)
	if len(parts) == 0 {
		return "", nil
	}

	return parts[0], parts[1:]
}

// DelveClient returns the Delve client, or nil if not in debug mode.
func (p *Process) DelveClient() *delve.Client {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.delveClient
}

// captureStream reads stdout/stderr and discards it.
// The structured logger (gRPC) is the only path to the TUI ring buffer.
// If the process writes to stdout/stderr directly (e.g. panic, third-party lib),
// it gets written to a fallback log file so it's not lost.
func (p *Process) captureStream(name string, scanner *bufio.Scanner) {
	for scanner.Scan() {
		p.writeRawLog(name, scanner.Text())
	}
}

func (p *Process) captureCmdOutput(stream string, r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		p.appendLog(stream, scanner.Text())
	}
}

// writeRawLog writes a raw stdout/stderr line to the fallback log file.
// The file is created lazily on first write.
func (p *Process) writeRawLog(stream, text string) {
	p.mu.Lock()
	if p.rawLogFile == nil {
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, constants.AsciiDir, "logs")
		os.MkdirAll(dir, constants.DirPerm)
		p.rawLogPath = filepath.Join(dir, p.Name+".log")
		f, err := os.OpenFile(p.rawLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, constants.FilePerm)
		if err != nil {
			p.mu.Unlock()
			return // can't open log file, drop the line
		}
		p.rawLogFile = f
	}
	f := p.rawLogFile
	p.mu.Unlock()

	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format(constants.TimestampFormatMillis), stream, text)
	f.WriteString(line)
}

// RawLogPath returns the path to the fallback log file, or empty if none exists.
func (p *Process) RawLogPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rawLogPath
}

// closeRawLog closes the fallback log file if open.
func (p *Process) closeRawLog() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rawLogFile != nil {
		p.rawLogFile.Close()
		p.rawLogFile = nil
	}
}

func (p *Process) waitForExit(cmd *exec.Cmd) {
	err := cmd.Wait()

	p.mu.Lock()
	p.stoppedAt = time.Now()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			p.exitCode = exitErr.ExitCode()
		}
		if p.state != StateStopping {
			p.state = StateCrashed
		} else {
			p.state = StateStopped
		}
	} else {
		p.exitCode = 0
		p.state = StateStopped
	}
	state := p.state
	code := p.exitCode
	if p.waitDone != nil {
		close(p.waitDone)
		p.waitDone = nil
	}
	p.mu.Unlock()

	p.closeRawLog()
	p.appendLog("system", fmt.Sprintf("exited (code %d, state %s)", code, state))
}

// Stop sends SIGTERM and waits up to StopTimeout, then SIGKILL.
func (p *Process) Stop() error {
	p.mu.Lock()
	if p.state != StateRunning {
		p.mu.Unlock()
		return fmt.Errorf("process %s is not running (state: %s)", p.Name, p.state)
	}
	p.state = StateStopping
	cmd := p.cmd
	done := p.waitDone
	timeout := p.Config.StopTimeout
	debugMode := p.debugMode
	dc := p.delveClient
	p.mu.Unlock()

	if debugMode && dc != nil {
		p.appendLog("system", "stopping (delve detach)")
		dc.Close()
		p.mu.Lock()
		p.delveClient = nil
		p.debugMode = false
		p.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		return nil
	}

	p.appendLog("system", "stopping (SIGTERM)")
	if done == nil {
		return fmt.Errorf("process %s has no exit waiter", p.Name)
	}

	// send SIGTERM to process group
	syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

	// wait for exit or timeout
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		p.appendLog("system", fmt.Sprintf("stop timeout (%v), sending SIGKILL", timeout))
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return nil
	}
}

// Restart does stop + build + start.
func (p *Process) Restart() error {
	p.mu.Lock()
	wasRunning := p.state == StateRunning
	p.restarts++
	p.mu.Unlock()

	if wasRunning {
		if err := p.Stop(); err != nil {
			return err
		}
	}
	if err := p.Build(); err != nil {
		return err
	}
	return p.Start()
}

func (p *Process) buildEnv() []string {
	env := os.Environ()
	for k, v := range p.Config.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// FindGhostPID looks for an existing process running the same binary.
// Returns the PID if found, 0 if not.
func FindGhostPID(cfg *config.ProcessConfig) (int, error) {
	// extract the binary name from the run command
	// e.g. "make run" won't help, but "./bin/merge-worker" will
	// also check by looking at /proc for processes with matching cwd
	runParts := strings.Fields(cfg.Run)
	if len(runParts) == 0 {
		return 0, nil
	}

	binaryName := filepath.Base(runParts[0])
	if binaryName == "make" || binaryName == "sh" || binaryName == "bash" {
		// can't reliably detect by binary name when it's make/sh
		// fall back to checking /proc for processes with matching cwd
		return findByCwd(cfg.Path)
	}

	return findByName(binaryName)
}

func findByName(name string) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil // non-linux or no /proc
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil {
			continue
		}
		if filepath.Base(exe) == name {
			return pid, nil
		}
	}
	return 0, nil
}

func findByCwd(dir string) (int, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return 0, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil
	}
	myPid := os.Getpid()
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == myPid {
			continue
		}
		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if err != nil {
			continue
		}
		if cwd == absDir {
			// check it's not us or our parent
			if pid != os.Getpid() && pid != os.Getppid() {
				return pid, nil
			}
		}
	}
	return 0, nil
}

// KillPID sends SIGKILL to a process.
func KillPID(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGKILL)
}
