package store

import "context"

// Sink persists normalized batches. DuckDB implementation is added in a later step.
type Sink interface {
	BeginRun(ctx context.Context, run RunMeta) error
	EndRun(ctx context.Context, run RunMeta) error
	Flush(ctx context.Context, b Batch) error
}

// NoopSink is used until the DuckDB writer is wired in.
type NoopSink struct{}

func (NoopSink) BeginRun(_ context.Context, _ RunMeta) error { return nil }
func (NoopSink) EndRun(_ context.Context, _ RunMeta) error   { return nil }
func (NoopSink) Flush(_ context.Context, _ Batch) error      { return nil }
