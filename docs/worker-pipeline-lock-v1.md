# Worker Pipeline Lock v1

Status: locked and validated.

## Behavior

- Daemon enqueues structured routed entries into worker input queue.
- Worker normalizes each event to canonical row shape.
- Worker computes strict dedup key: `message|source_file`.
- Worker batches canonical events + dedup upserts.
- Flush cadence defaults to ~100ms.
- On worker stop, queue is drained and pending batch is flushed.

## Backpressure / failure behavior

- Input queue is bounded; when full, ingest drops and increments drop counter.
- Sink flush failures keep pending batch in memory for retry on next flush cycle.
- Worker records error count and last error string for observability.

## Verified by tests

- `internal/store/worker_pipeline_test.go`
  - stop-triggered drain and flush behavior
  - dedup count aggregation correctness in flushed batches
  - retry behavior after transient flush failure
