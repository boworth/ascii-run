package process

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bo/ascii/internal/delve"
)

// StartDebug launches the process under Delve in headless mode for function tracing.
// The run command must resolve to a direct binary path — make/shell commands are not supported.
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
		return fmt.Errorf("debug mode requires a direct binary path; set 'run' to a binary in ascii.yaml (not a make/shell command)")
	}
	if !filepath.IsAbs(binaryPath) {
		binaryPath = filepath.Join(p.Config.Path, binaryPath)
	}
	if _, err := os.Stat(binaryPath); err != nil {
		return fmt.Errorf("binary not found at %s (run build first?): %w", binaryPath, err)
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

	p.appendSystemLog(fmt.Sprintf("started in debug mode (pid %d, dlv pid %d)", client.TargetPID(), client.DlvCmd().Process.Pid))
	client.OnTrace(p.onTraceEvent)

	go p.runDebugEventLoop(client)

	return nil
}

// onTraceEvent translates a Delve trace event into a structured log line
// and forwards it to both the ring buffer and the daemon's ingestion pipeline.
func (p *Process) onTraceEvent(ev delve.TraceEvent) {
	fields := make(map[string]string, len(ev.Args)+len(ev.ReturnVals)+2)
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

	p.mu.Lock()
	fn := p.traceIngestFn
	p.mu.Unlock()
	if fn != nil {
		fn(line)
	}
}

// runDebugEventLoop drives the Delve continue/event loop in a goroutine and
// transitions the process state when the session ends.
func (p *Process) runDebugEventLoop(client *delve.Client) {
	defer func() {
		p.mu.Lock()
		if p.state == StateRunning {
			p.state = StateStopped
			p.stoppedAt = time.Now()
		}
		if p.waitDone != nil {
			close(p.waitDone)
			p.waitDone = nil
		}
		p.mu.Unlock()
	}()

	if err := client.RunEventLoop(); err != nil {
		p.appendSystemLog(fmt.Sprintf("delve session ended: %v", err))
	} else {
		p.appendSystemLog("process exited (debug mode)")
	}
}

// resolveDebugBinary extracts the binary path and arguments from the configured run command.
// Returns an empty string if the command cannot be passed directly to Delve (e.g. make/shell).
func (p *Process) resolveDebugBinary() (binary string, args []string) {
	p.mu.Lock()
	runCmd := p.runCmd
	p.mu.Unlock()
	if runCmd == "" {
		runCmd = p.Config.Run
	}

	if strings.HasPrefix(runCmd, "make ") {
		return "", nil
	}

	parts := strings.Fields(runCmd)
	if len(parts) == 0 {
		return "", nil
	}
	return parts[0], parts[1:]
}

// DelveClient returns the active Delve client, or nil if not in debug mode.
func (p *Process) DelveClient() *delve.Client {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.delveClient
}
