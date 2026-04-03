package query

import "time"

// Service is the single read-path contract for agent and CLI query consumers.
// Implementations are backed by the embedded DuckDB store.
type Service interface {
	StatusOverview(req StatusOverviewRequest) (StatusOverviewResult, error)
	RecentIssues(req RecentIssuesRequest) (RecentIssuesResult, error)
	InspectDedupKey(req InspectDedupKeyRequest) (InspectDedupKeyResult, error)
	KeywordSearch(req KeywordSearchRequest) (KeywordSearchResult, error)
	SourceHotspots(req SourceHotspotsRequest) (SourceHotspotsResult, error)
	TimeWindowSummary(req TimeWindowSummaryRequest) (TimeWindowSummaryResult, error)
}

type StatusOverviewRequest struct {
	ProcessName string
	RunID       string // optional; empty means active run
}

type StatusOverviewResult struct {
	ProcessName   string
	RunID         string
	RunStatus     string
	TotalEvents   int64
	ErrorCount    int64
	WarnCount     int64
	LastEventAt   time.Time
	TopComponents []ComponentCount
	TopDedupKeys  []DedupCount
	GeneratedAt   time.Time
}

type RecentIssuesRequest struct {
	ProcessName string
	RunID       string
	LevelMin    string // default warn
	Limit       int
}

type RecentIssuesResult struct {
	ProcessName string
	RunID       string
	Issues      []DedupIssue
}

type InspectDedupKeyRequest struct {
	ProcessName string
	RunID       string
	DedupKey    string
	LimitEvents int
}

type InspectDedupKeyResult struct {
	ProcessName string
	RunID       string
	Aggregate   DedupIssue
	Events      []EventRow
}

type KeywordSearchRequest struct {
	ProcessName string
	RunID       string
	Query       string
	Limit       int
}

type KeywordSearchResult struct {
	ProcessName string
	RunID       string
	Events      []EventRow
}

type SourceHotspotsRequest struct {
	ProcessName string
	RunID       string
	LevelMin    string
	Limit       int
}

type SourceHotspotsResult struct {
	ProcessName string
	RunID       string
	Rows        []SourceCount
}

type TimeWindowSummaryRequest struct {
	ProcessName string
	RunID       string
	Since       time.Time
}

type TimeWindowSummaryResult struct {
	ProcessName string
	RunID       string
	Since       time.Time
	LevelCounts map[string]int64
	TopKeys     []DedupCount
	LastEventAt time.Time
}

type ComponentCount struct {
	Component string
	Count     int64
}

type DedupCount struct {
	DedupKey string
	Count    int64
}

type SourceCount struct {
	SourceFile string
	SourceFunc string
	Count      int64
}

type DedupIssue struct {
	DedupKey         string
	Message          string
	SourceFile       string
	SourceFunc       string
	Level            string
	Component        string
	Count            int64
	FirstSeen        time.Time
	LastSeen         time.Time
	SampleFieldsJSON string
}

type EventRow struct {
	EventID     int64
	EventTime   time.Time
	IngestedAt  time.Time
	Level       string
	EntryType   string
	Component   string
	Message     string
	SourceFile  string
	SourceLine  int
	SourceFunc  string
	FieldsJSON  string
	DedupKey    string
	ProcessName string
	ProcessPID  int64
	RunID       string
}
