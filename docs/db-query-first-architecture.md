# DB/Query-first Architecture (Current)

This project is now explicitly DB-first for agent tooling.

## Hard rules

1. Agent CLI reads only through the internal query service (`internal/query`).
2. CLI commands do not read the ring buffer.
3. CLI handlers do not execute ad-hoc SQL directly.
4. DuckDB is embedded/local (`~/.ascii/agent_store.duckdb`), daemon-owned, single-writer.

## Data flow

1. App uses `pkg/log` and sends structured entries over gRPC.
2. Daemon routes entry to:
   - process ring buffer (TUI/attach path)
   - ingestion worker (DB path)
3. Ingestion worker normalizes entries to canonical events and dedup aggregates.
4. Worker flushes batched writes (~100ms) to DuckDB sink.
5. Query service reads from DuckDB and returns typed results for tools.

## Storage model (v1)

- `runs`: active run metadata
- `log_events`: immutable canonical rows
- `log_dedup`: deduplicated aggregates by `(run_id, process_name, dedup_key)`

Dedup key: `message + "|" + source_file`.

## Run lifecycle

- New run => clear previous run data (v1 policy)
- BeginRun writes run metadata
- EndRun marks ended status/timestamp

## Observability

`ascii metrics` exposes:
- route counters (received/routed/unknown)
- worker counters (received/dropped/flushed/errors/queue_depth)
- duckdb sink counters (begin/end runs, batches/events/dedup writes, errors)

## Test coverage in place

- ingestion -> DuckDB correctness integration test
- offline/reconnect DB consistency integration test
- query contract tests for status/issues/inspect/search/hotspots/window summary

## Next gate

Only after this layer is stable do we proceed to CLI query implementation.
