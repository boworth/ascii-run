package query

import "time"

// Service is the single read-path contract for agent and CLI query consumers.
// Implementations are backed by the embedded DuckDB store.
type Service interface {
	LogsAggregated(req LogsAggregatedRequest) (LogsAggregatedResult, error)
	LogsInspect(req LogsInspectRequest) (LogsInspectResult, error)
	LogsAround(req LogsAroundRequest) (LogsAroundResult, error)
	DiffRuns(req DiffRunsRequest) (DiffRunsResult, error)
	DiffWindows(req DiffWindowsRequest) (DiffWindowsResult, error)
	ProfileStats(req ProfileStatsRequest) (ProfileStatsResult, error)
	ProfileDiff(req ProfileDiffRequest) (ProfileDiffResult, error)
	StatusOverview(req StatusOverviewRequest) (StatusOverviewResult, error)
}

type LogsAggregatedRequest struct {
	ProcessName string
	RunID       string
	Levels      []string
	Components  []string
	SourceFunc  string
	Search      string
	Since       time.Time
	Limit       int
}

type LogsSummary struct {
	TotalEvents int64     `json:"total_events"`
	Errors      int64     `json:"errors"`
	Warns       int64     `json:"warns"`
	Infos       int64     `json:"infos"`
	DurationS   int64     `json:"duration_s"`
	FirstEvent  time.Time `json:"first_event"`
	LastEvent   time.Time `json:"last_event"`
}

type AsciiGroup struct {
	DedupKey  string    `json:"dedup_key"`
	Message   string    `json:"message"`
	Component string    `json:"component,omitempty"`
	Count     int64     `json:"count"`
	LastSeen  time.Time `json:"last_seen"`
}

type LogGroup struct {
	DedupKey     string            `json:"dedup_key"`
	Message      string            `json:"message"`
	Level        string            `json:"level"`
	Component    string            `json:"component,omitempty"`
	SourceFile   string            `json:"source_file,omitempty"`
	SourceLine   int               `json:"source_line,omitempty"`
	SourceFunc   string            `json:"source_func,omitempty"`
	Count        int64             `json:"count"`
	FirstSeen    time.Time         `json:"first_seen"`
	LastSeen     time.Time         `json:"last_seen"`
	SampleFields map[string]string `json:"sample_fields,omitempty"`
}

type LogsAggregatedResult struct {
	Process string       `json:"process"`
	RunID   string       `json:"run_id"`
	Summary LogsSummary  `json:"summary"`
	ASCII   []AsciiGroup `json:"ascii"`
	Groups  []LogGroup   `json:"groups"`
}

type LogsInspectRequest struct {
	ProcessName string
	RunID       string
	DedupKey    string
	Limit       int
}

type LogsInspectAggregate struct {
	DedupKey   string    `json:"dedup_key"`
	Message    string    `json:"message"`
	Level      string    `json:"level"`
	Component  string    `json:"component,omitempty"`
	SourceFile string    `json:"source_file,omitempty"`
	SourceFunc string    `json:"source_func,omitempty"`
	Count      int64     `json:"count"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
}

type LogEvent struct {
	EventTime  time.Time         `json:"event_time"`
	Level      string            `json:"level"`
	Component  string            `json:"component,omitempty"`
	Message    string            `json:"message"`
	SourceFile string            `json:"source_file,omitempty"`
	SourceLine int               `json:"source_line,omitempty"`
	SourceFunc string            `json:"source_func,omitempty"`
	Fields     map[string]string `json:"fields"`
}

type LogsInspectResult struct {
	Process   string               `json:"process"`
	RunID     string               `json:"run_id"`
	Aggregate LogsInspectAggregate `json:"aggregate"`
	Events    []LogEvent           `json:"events"`
}

type LogsAroundRequest struct {
	ProcessName   string
	RunID         string
	DedupKey      string
	WindowSeconds int
}

type LogsAroundAnchor struct {
	DedupKey   string            `json:"dedup_key"`
	EventTime  time.Time         `json:"event_time"`
	Message    string            `json:"message"`
	Level      string            `json:"level"`
	Component  string            `json:"component,omitempty"`
	SourceFile string            `json:"source_file,omitempty"`
	SourceLine int               `json:"source_line,omitempty"`
	SourceFunc string            `json:"source_func,omitempty"`
	Fields     map[string]string `json:"fields"`
}

type LogsAroundResult struct {
	Process       string           `json:"process"`
	RunID         string           `json:"run_id"`
	Anchor        LogsAroundAnchor `json:"anchor"`
	WindowSeconds int              `json:"window_seconds"`
	Events        []LogEvent       `json:"events"`
}

type DiffRunsRequest struct {
	ProcessName   string
	Component     string
	CurrentRunID  string
	BaselineRunID string
}

type RunContext struct {
	RunID     string    `json:"run_id"`
	GitCommit string    `json:"git_commit,omitempty"`
	GitBranch string    `json:"git_branch,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

type DiffSampleEvent struct {
	EventTime time.Time         `json:"event_time"`
	Fields    map[string]string `json:"fields"`
}

type DiffNewGroup struct {
	DedupKey     string            `json:"dedup_key"`
	Message      string            `json:"message"`
	Level        string            `json:"level"`
	SourceFile   string            `json:"source_file,omitempty"`
	SourceLine   int               `json:"source_line,omitempty"`
	SourceFunc   string            `json:"source_func,omitempty"`
	Count        int64             `json:"count"`
	FirstSeen    time.Time         `json:"first_seen"`
	LastSeen     time.Time         `json:"last_seen"`
	SampleEvents []DiffSampleEvent `json:"sample_events"`
}

type DiffResolvedGroup struct {
	DedupKey             string            `json:"dedup_key"`
	Message              string            `json:"message"`
	Level                string            `json:"level"`
	SourceFile           string            `json:"source_file,omitempty"`
	SourceLine           int               `json:"source_line,omitempty"`
	SourceFunc           string            `json:"source_func,omitempty"`
	BaselineCount        int64             `json:"baseline_count"`
	BaselineLastSeen     time.Time         `json:"baseline_last_seen"`
	BaselineSampleFields map[string]string `json:"baseline_sample_fields"`
}

type DiffChangedGroup struct {
	DedupKey             string            `json:"dedup_key"`
	Message              string            `json:"message"`
	Level                string            `json:"level"`
	SourceFile           string            `json:"source_file,omitempty"`
	SourceLine           int               `json:"source_line,omitempty"`
	SourceFunc           string            `json:"source_func,omitempty"`
	BaselineCount        int64             `json:"baseline_count"`
	CurrentCount         int64             `json:"current_count"`
	DeltaPct             float64           `json:"delta_pct"`
	BaselineSampleFields map[string]string `json:"baseline_sample_fields"`
	CurrentSampleEvents  []DiffSampleEvent `json:"current_sample_events"`
}

type DiffRunsResult struct {
	Process      string              `json:"process"`
	Component    string              `json:"component"`
	CurrentRun   RunContext          `json:"current_run"`
	BaselineRun  RunContext          `json:"baseline_run"`
	NewGroups    []DiffNewGroup      `json:"new_groups"`
	Resolved     []DiffResolvedGroup `json:"resolved_groups"`
	Changed      []DiffChangedGroup  `json:"changed_groups"`
	UnchangedCnt int64               `json:"unchanged_count"`
}

type DiffWindowsRequest struct {
	ProcessName string
	RunID       string
	Component   string
	Window      time.Duration
	Anchor      time.Time
}

type TimeWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type DiffWindowsResult struct {
	Process        string              `json:"process"`
	Component      string              `json:"component"`
	RunID          string              `json:"run_id"`
	GitCommit      string              `json:"git_commit,omitempty"`
	CurrentWindow  TimeWindow          `json:"current_window"`
	BaselineWindow TimeWindow          `json:"baseline_window"`
	NewGroups      []DiffNewGroup      `json:"new_groups"`
	Resolved       []DiffResolvedGroup `json:"resolved_groups"`
	Changed        []DiffChangedGroup  `json:"changed_groups"`
	UnchangedCnt   int64               `json:"unchanged_count"`
}

type ProfileStatsRequest struct {
	ProcessName string
	RunID       string
	SourceFunc  string
	SortBy      string
	Since       time.Time
	Limit       int
}

type ProfileFunction struct {
	Name          string `json:"name"`
	Count         int64  `json:"count"`
	AvgNs         int64  `json:"avg_ns"`
	MinNs         int64  `json:"min_ns"`
	MaxNs         int64  `json:"max_ns"`
	TotalNs       int64  `json:"total_ns"`
	MemSamples    int64  `json:"mem_samples"`
	AvgAllocBytes int64  `json:"avg_alloc_bytes"`
	AvgAllocs     int64  `json:"avg_allocs"`
}

type ProfileStatsResult struct {
	Process   string            `json:"process"`
	RunID     string            `json:"run_id"`
	Functions []ProfileFunction `json:"functions"`
}

type ProfileDiffRequest struct {
	ProcessName   string
	CurrentRunID  string
	BaselineRunID string
	SourceFunc    string
	Limit         int
}

type ProfileDiffPoint struct {
	Count int64 `json:"count"`
	AvgNs int64 `json:"avg_ns"`
	MaxNs int64 `json:"max_ns"`
}

type ProfileDiffDelta struct {
	AvgNsPct float64 `json:"avg_ns_pct"`
	MaxNsPct float64 `json:"max_ns_pct"`
}

type ProfileDiffFunction struct {
	Name     string           `json:"name"`
	Current  ProfileDiffPoint `json:"current"`
	Baseline ProfileDiffPoint `json:"baseline"`
	Delta    ProfileDiffDelta `json:"delta"`
}

type ProfileDiffResult struct {
	Process     string                `json:"process"`
	CurrentRun  string                `json:"current_run"`
	BaselineRun string                `json:"baseline_run"`
	Functions   []ProfileDiffFunction `json:"functions"`
}

type StatusOverviewRequest struct {
	ProcessName string
	RunID       string
}

type StatusOverviewResult struct {
	ProcessName string    `json:"process"`
	RunID       string    `json:"run_id"`
	RunStatus   string    `json:"run_status"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	GitCommit   string    `json:"git_commit,omitempty"`
	GitBranch   string    `json:"git_branch,omitempty"`
	GitDirty    bool      `json:"git_dirty"`
	TotalEvents int64     `json:"total_events"`
	ErrorCount  int64     `json:"error_count"`
	WarnCount   int64     `json:"warn_count"`
	LastEventAt time.Time `json:"last_event_at"`
}
