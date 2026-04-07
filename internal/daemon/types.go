package daemon

const (
	CmdRun        = "run"
	CmdStop       = "stop"
	CmdRestart    = "restart"
	CmdStatus     = "status"
	CmdStatusOne  = "status_one"
	CmdAttach     = "attach"
	CmdKillGhost  = "kill_ghost"
	CmdReload     = "reload"
	CmdMetrics    = "metrics"
	CmdTraceSet   = "trace_set"
	CmdTraceList  = "trace_list"
	CmdTraceClear = "trace_clear"
	CmdLogs       = "logs"
	CmdProfile    = "profile"
)

// Request is a command from the CLI to the daemon.
type Request struct {
	Cmd     string   `json:"cmd"`               // run, stop, restart, status, attach, kill_ghost, logs, profile
	Name    string   `json:"name"`              // process name
	Profile string   `json:"profile,omitempty"` // arg profile name
	Args    []string `json:"args,omitempty"`    // raw pass-through args
	// for kill_ghost
	PID   int  `json:"pid,omitempty"`
	Debug bool `json:"debug,omitempty"` // launch under Delve
	// for query commands (logs, profile)
	Levels     []string `json:"levels,omitempty"`
	Components []string `json:"components,omitempty"`
	SourceFunc string   `json:"source_func,omitempty"`
	Search     string   `json:"search,omitempty"`
	LastDur    string   `json:"last_dur,omitempty"`    // e.g. "5m", "1h"
	Limit      int      `json:"limit,omitempty"`
	InspectKey string   `json:"inspect_key,omitempty"`
	AroundKey  string   `json:"around_key,omitempty"`
	Diff       bool     `json:"diff,omitempty"`
	DiffRun    string   `json:"diff_run,omitempty"`
	DiffWindow string   `json:"diff_window,omitempty"` // duration string
	SortBy     string   `json:"sort_by,omitempty"`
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
