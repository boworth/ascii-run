package process

import "time"

// State represents the current lifecycle state of a managed process.
type State int

const (
	StateStopped  State = iota
	StateBuilding       // build command is running
	StateRunning        // process is live
	StateCrashed        // process exited unexpectedly
	StateStopping       // SIGTERM sent, waiting for exit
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

// EntryType distinguishes standard log lines from special display types.
type EntryType int

const (
	EntryStandard EntryType = iota
	EntryASCII              // pre-formatted display block
	EntryDump               // backend-only trace data
	EntryProfile            // aggregated profiler stats
	EntryTrace              // delve tracepoint capture
)

// LogLine represents a single log entry — either raw (captured from stdout/stderr)
// or structured (received via gRPC from the logger client).
type LogLine struct {
	Time       time.Time
	Stream     string            // "stdout", "stderr", "system", "build" (raw only)
	Text       string            // raw text or structured message
	Level      string            // "debug", "info", "warn", "error" (empty for raw)
	Component  string            // package/component name (empty for raw)
	Fields     map[string]string // structured key-value pairs
	SourceFile string
	SourceLine int
	SourceFunc string
	Type       EntryType
	Structured bool // true = arrived via gRPC, false = captured from stdout/stderr
}

// Snapshot is a consistent, point-in-time view of a process's mutable fields.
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
