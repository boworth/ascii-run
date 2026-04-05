package process

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/delve"
)

// Process is a managed child process with an in-memory log buffer,
// structured log ingestion, and optional Delve debug session.
type Process struct {
	Name   string
	Config *config.ProcessConfig

	// mu guards all mutable fields below.
	mu sync.Mutex

	// Lifecycle state.
	runCmd    string // resolved command (profile/args applied); falls back to Config.Run
	state     State
	pid       int
	exitCode  int
	startedAt time.Time
	stoppedAt time.Time
	restarts  int

	// Active OS process.
	cmd      *exec.Cmd
	waitDone chan struct{} // closed when the process exits

	// Log ring buffer.
	logBuf      []LogLine
	logHead     int // index of the oldest entry
	logCount    int // number of valid entries
	subscribers map[uint64]func(LogLine)
	subID       uint64

	// Fallback log file for raw stdout/stderr (lazily opened).
	rawLogFile *os.File
	rawLogPath string

	// Debug session (Delve).
	debugMode   bool
	delveClient *delve.Client

	// traceIngestFn is called for each trace event so the daemon can persist it
	// to the ingestion pipeline. Set by the daemon after starting debug mode.
	traceIngestFn func(LogLine)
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

// Info returns a consistent point-in-time snapshot of all mutable process fields.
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

func (p *Process) GetState() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *Process) GetPID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pid
}

func (p *Process) IsDebugMode() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.debugMode
}

func (p *Process) SetRunCmd(cmd string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runCmd = cmd
}

// SetTraceIngestFn registers a callback that the daemon uses to persist trace events.
func (p *Process) SetTraceIngestFn(fn func(LogLine)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.traceIngestFn = fn
}

// Build runs the configured build command synchronously.
// Clears the log buffer so each run starts with a clean history.
func (p *Process) Build() error {
	p.mu.Lock()
	p.state = StateBuilding
	p.logHead = 0
	p.logCount = 0
	p.exitCode = -1
	p.pid = 0
	p.restarts = 0
	p.mu.Unlock()

	p.appendSystemLog(fmt.Sprintf("building: %s", p.Config.Build))

	cmd := exec.Command("sh", "-c", p.Config.Build)
	cmd.Dir = p.Config.Path
	cmd.Env = p.buildEnv()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return p.failBuild(fmt.Errorf("build stdout pipe: %w", err))
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return p.failBuild(fmt.Errorf("build stderr pipe: %w", err))
	}

	if err := cmd.Start(); err != nil {
		p.appendSystemLog(fmt.Sprintf("build failed: %v", err))
		return p.failBuild(fmt.Errorf("build start: %w", err))
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); p.captureBuildOutput("build", stdout) }()
	go func() { defer wg.Done(); p.captureBuildOutput("build", stderr) }()
	err = cmd.Wait()
	wg.Wait()

	if err != nil {
		p.appendSystemLog(fmt.Sprintf("build failed: %v", err))
		return p.failBuild(fmt.Errorf("build: %w", err))
	}

	p.appendSystemLog("build succeeded")
	return nil
}

func (p *Process) failBuild(err error) error {
	p.mu.Lock()
	p.state = StateStopped
	p.mu.Unlock()
	return err
}

// Start spawns the process. Call Build() first if a build step is needed.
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
	cmd.Env = append(p.buildEnv(), "ASCII_PROCESS_NAME="+p.Name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // detach from terminal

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
		return fmt.Errorf("start: %w", err)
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

	p.appendSystemLog(fmt.Sprintf("started (pid %d)", pid))

	go p.captureStream("stdout", bufio.NewScanner(stdout))
	go p.captureStream("stderr", bufio.NewScanner(stderr))
	go p.waitForExit(cmd)

	return nil
}

// Stop sends SIGTERM to the process group and waits up to StopTimeout, then SIGKILL.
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
		return p.stopDebugSession(dc, done)
	}

	return p.stopNormalProcess(cmd, done, timeout)
}

func (p *Process) stopDebugSession(dc *delve.Client, done chan struct{}) error {
	p.appendSystemLog("stopping (delve detach)")
	dc.Close()

	p.mu.Lock()
	p.delveClient = nil
	p.debugMode = false
	p.traceIngestFn = nil
	p.mu.Unlock()

	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

func (p *Process) stopNormalProcess(cmd *exec.Cmd, done chan struct{}, timeout time.Duration) error {
	if done == nil {
		return fmt.Errorf("process %s has no exit waiter", p.Name)
	}

	p.appendSystemLog("stopping (SIGTERM)")
	syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		p.appendSystemLog(fmt.Sprintf("stop timeout (%v), sending SIGKILL", timeout))
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return nil
	}
}

// Restart stops, rebuilds, and restarts the process.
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

// waitForExit waits for the OS process to exit and updates state accordingly.
func (p *Process) waitForExit(cmd *exec.Cmd) {
	err := cmd.Wait()

	p.mu.Lock()
	p.stoppedAt = time.Now()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			p.exitCode = exitErr.ExitCode()
		}
		if p.state == StateStopping {
			p.state = StateStopped
		} else {
			p.state = StateCrashed
		}
	} else {
		p.exitCode = 0
		p.state = StateStopped
	}
	finalState := p.state
	finalCode := p.exitCode
	if p.waitDone != nil {
		close(p.waitDone)
		p.waitDone = nil
	}
	p.mu.Unlock()

	p.closeRawLog()
	p.appendSystemLog(fmt.Sprintf("exited (code %d, state %s)", finalCode, finalState))
}

func (p *Process) buildEnv() []string {
	env := os.Environ()
	for k, v := range p.Config.Env {
		env = append(env, k+"="+v)
	}
	return env
}
