package store

import "time"

// CanonicalEvent is the normalized structured log row shape produced by the
// ingestion worker, independent of storage backend.
type CanonicalEvent struct {
	EventID     int64
	RunID       string
	ProcessName string
	ProcessPID  int64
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
}

// DedupAggregate is the rollup form keyed by (run_id, process_name, dedup_key).
type DedupAggregate struct {
	RunID            string
	ProcessName      string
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

// Batch is a flush unit emitted by the worker.
type Batch struct {
	Events       []CanonicalEvent
	DedupUpserts []DedupAggregate
}

// RunMeta describes lifecycle boundaries for a process run.
type RunMeta struct {
	RunID       string
	ProcessName string
	StartedAt   time.Time
	EndedAt     time.Time
	Status      string // running|stopped|crashed
	GitCommit   string
	GitBranch   string
	GitDirty    bool
}
