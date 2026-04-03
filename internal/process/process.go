package process

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bo/ascii/internal/config"
)

type State int

const (
	StateStopped State = iota
	StateBuilding
	StateRunning
	StateCrashed
	StateStopping
)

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

// LogLine is a raw captured line from stdout/stderr before it goes through the logger.
type LogLine struct {
	Time   time.Time
	Stream string // "stdout" or "stderr"
	Text   string
}

type Process struct {
	Name   string
	Config *config.ProcessConfig
	RunCmd string // resolved run command (with profile/args applied)
	State  State
	PID    int
	ExitCode int
	StartedAt time.Time
	StoppedAt time.Time
	Restarts  int

	cmd         *exec.Cmd
	mu          sync.Mutex
	logBuf      []LogLine                  // ring buffer of recent output
	subscribers map[uint64]func(LogLine)   // attach clients
	subID       uint64
}

func New(name string, cfg *config.ProcessConfig) *Process {
	return &Process{
		Name:        name,
		Config:      cfg,
		State:       StateStopped,
		logBuf:      make([]LogLine, 0, 1500),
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
	out := make([]LogLine, len(p.logBuf))
	copy(out, p.logBuf)
	return out
}

func (p *Process) appendLog(stream, text string) {
	line := LogLine{Time: time.Now(), Stream: stream, Text: text}
	p.mu.Lock()
	if len(p.logBuf) >= 1500 {
		p.logBuf = p.logBuf[1:]
	}
	p.logBuf = append(p.logBuf, line)
	// snapshot subscribers under lock
	subs := make([]func(LogLine), 0, len(p.subscribers))
	for _, fn := range p.subscribers {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	// notify outside lock
	for _, fn := range subs {
		fn(line)
	}
}

// Build runs the build command in the process's working directory.
// Clears prior logs — each run starts fresh.
func (p *Process) Build() error {
	p.mu.Lock()
	p.State = StateBuilding
	p.logBuf = make([]LogLine, 0, 1500)
	p.ExitCode = -1
	p.PID = 0
	p.Restarts = 0
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("building: %s", p.Config.Build))

	cmd := exec.Command("sh", "-c", p.Config.Build)
	cmd.Dir = p.Config.Path
	cmd.Env = p.buildEnv()

	output, err := cmd.CombinedOutput()
	if len(output) > 0 {
		for _, line := range strings.Split(strings.TrimRight(string(output), "\n"), "\n") {
			p.appendLog("build", line)
		}
	}

	if err != nil {
		p.mu.Lock()
		p.State = StateStopped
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
	if p.State == StateRunning {
		p.mu.Unlock()
		return fmt.Errorf("process %s is already running", p.Name)
	}
	p.mu.Unlock()

	runCmd := p.RunCmd
	if runCmd == "" {
		runCmd = p.Config.Run
	}
	cmd := exec.Command("sh", "-c", runCmd)
	cmd.Dir = p.Config.Path
	cmd.Env = p.buildEnv()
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
		p.State = StateStopped
		p.mu.Unlock()
		return fmt.Errorf("start failed: %w", err)
	}

	p.mu.Lock()
	p.cmd = cmd
	p.PID = cmd.Process.Pid
	p.State = StateRunning
	p.StartedAt = time.Now()
	p.ExitCode = -1
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("started (pid %d)", p.PID))

	// capture stdout/stderr in background
	go p.captureStream("stdout", bufio.NewScanner(stdout))
	go p.captureStream("stderr", bufio.NewScanner(stderr))

	// wait for exit in background
	go p.waitForExit()

	return nil
}

func (p *Process) captureStream(name string, scanner *bufio.Scanner) {
	for scanner.Scan() {
		p.appendLog(name, scanner.Text())
	}
}

func (p *Process) waitForExit() {
	err := p.cmd.Wait()

	p.mu.Lock()
	p.StoppedAt = time.Now()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			p.ExitCode = exitErr.ExitCode()
		}
		if p.State != StateStopping {
			p.State = StateCrashed
		} else {
			p.State = StateStopped
		}
	} else {
		p.ExitCode = 0
		p.State = StateStopped
	}
	state := p.State
	code := p.ExitCode
	p.mu.Unlock()

	p.appendLog("system", fmt.Sprintf("exited (code %d, state %s)", code, state))
}

// Stop sends SIGTERM and waits up to StopTimeout, then SIGKILL.
func (p *Process) Stop() error {
	p.mu.Lock()
	if p.State != StateRunning {
		p.mu.Unlock()
		return fmt.Errorf("process %s is not running (state: %s)", p.Name, p.State)
	}
	p.State = StateStopping
	cmd := p.cmd
	timeout := p.Config.StopTimeout
	p.mu.Unlock()

	p.appendLog("system", "stopping (SIGTERM)")

	// send SIGTERM to process group
	syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)

	// wait for exit or timeout
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()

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
	wasRunning := p.State == StateRunning
	p.Restarts++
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
