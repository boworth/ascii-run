package store

import "context"

// Sink persists normalized batches. DuckDB implementation is added in a later step.
type Sink interface {
	Flush(ctx context.Context, b Batch) error
}

// NoopSink is used until the DuckDB writer is wired in.
type NoopSink struct{}

func (NoopSink) Flush(_ context.Context, _ Batch) error { return nil }
