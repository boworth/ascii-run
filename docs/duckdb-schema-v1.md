# DuckDB Schema v1 (Embedded, Self-contained)

Status: design approved for implementation.

## Goals

- Keep install self-contained: single embedded DuckDB file under `~/.ascii/`.
- Optimize for daemon-local writes and read-heavy agent queries.
- Support strict dedup semantics: `message + source_file`.

## Database location

- Path: `~/.ascii/agent_store.duckdb`
- Owned by daemon process.
- No external server dependency.

## Tables

### 1) runs

Tracks active run context and lifecycle.

```sql
CREATE TABLE IF NOT EXISTS runs (
  run_id TEXT PRIMARY KEY,
  process_name TEXT NOT NULL,
  started_at TIMESTAMP NOT NULL,
  ended_at TIMESTAMP,
  status TEXT NOT NULL -- running|stopped|crashed
);
```

### 2) log_events

Canonical normalized event rows (immutable append).

```sql
CREATE TABLE IF NOT EXISTS log_events (
  event_id BIGINT,
  run_id TEXT NOT NULL,
  process_name TEXT NOT NULL,
  process_pid BIGINT,
  event_time TIMESTAMP NOT NULL,
  ingested_at TIMESTAMP NOT NULL,
  level TEXT NOT NULL,
  entry_type TEXT NOT NULL,
  component TEXT,
  message TEXT NOT NULL,
  source_file TEXT,
  source_line INTEGER,
  source_func TEXT,
  fields_json JSON,
  dedup_key TEXT NOT NULL
);
```

Notes:
- `event_id` assigned by ingestion worker (monotonic per daemon process).
- `fields_json` stored as JSON for flexible search/filter.

### 3) log_dedup

Aggregated view table for agent-friendly summaries.

```sql
CREATE TABLE IF NOT EXISTS log_dedup (
  run_id TEXT NOT NULL,
  process_name TEXT NOT NULL,
  dedup_key TEXT NOT NULL,
  message TEXT NOT NULL,
  source_file TEXT,
  source_func TEXT,
  level TEXT NOT NULL,
  component TEXT,
  count BIGINT NOT NULL,
  first_seen TIMESTAMP NOT NULL,
  last_seen TIMESTAMP NOT NULL,
  sample_fields_json JSON,
  PRIMARY KEY (run_id, process_name, dedup_key)
);
```

## Lifecycle policy (v1)

- **Single-run retained**: clear prior run data when new run starts.
- Simplest implementation:
  - begin new run
  - delete from `runs`, `log_events`, `log_dedup`
  - insert new run row

## Write pattern

- Worker batches every ~100ms.
- Per event:
  - append row to `log_events`
  - upsert into `log_dedup`:
    - `count += 1`
    - `last_seen = event_time`
    - keep `first_seen` minimum

## Indexes (v1)

Implemented index strategy is query-driven and avoids indexes that conflict with
frequently updated `ON CONFLICT DO UPDATE` columns in `log_dedup`.

```sql
CREATE INDEX IF NOT EXISTS idx_runs_process_started
  ON runs(process_name, started_at);

CREATE INDEX IF NOT EXISTS idx_events_run_process_time
  ON log_events(run_id, process_name, event_time);

CREATE INDEX IF NOT EXISTS idx_events_run_process_component_level
  ON log_events(run_id, process_name, component, level);

CREATE INDEX IF NOT EXISTS idx_events_run_process_source
  ON log_events(run_id, process_name, source_file, source_func);

CREATE INDEX IF NOT EXISTS idx_events_run_process_dedup_time
  ON log_events(run_id, process_name, dedup_key, event_time);

CREATE INDEX IF NOT EXISTS idx_dedup_run_process_component_level
  ON log_dedup(run_id, process_name, component, level);

CREATE INDEX IF NOT EXISTS idx_dedup_run_process_source
  ON log_dedup(run_id, process_name, source_file, source_func);
```

Note: `idx_dedup_run_process_last_seen` was intentionally removed because updates
on indexed columns inside DuckDB upsert path caused binder errors in integration tests.

## Non-goals (v1)

- Cross-host coordination.
- Multi-writer DB access.
- Historical multi-run retention.
- Raw stdout/stderr persistence in DB.
