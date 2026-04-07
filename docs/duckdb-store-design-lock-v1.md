# DuckDB Store Design Lock v1

Status: locked for current implementation.

This document is the final store-design checkpoint for step 21.

## Scope

- Embedded DuckDB file only (`~/.ascii/agent_store.duckdb`)
- Single writer: daemon ingestion worker
- Single retained run in v1 (clear on new run)
- Agent queries read only through query service (no direct SQL in tool handlers)

## Logical model

### `runs`
Purpose: lifecycle anchor for active/recent run.

Core fields:
- `run_id` (PK)
- `process_name`
- `started_at`
- `ended_at`
- `status`

### `log_events`
Purpose: immutable canonical event history for a run.

Core fields:
- identity: `event_id`, `run_id`, `process_name`, `process_pid`
- timing: `event_time`, `ingested_at`
- semantics: `level`, `entry_type`, `component`, `message`
- source: `source_file`, `source_line`, `source_func`
- payload: `fields_json`
- cluster key: `dedup_key`

### `log_dedup`
Purpose: compact issue clusters for fast diagnosis.

Key:
- `(run_id, process_name, dedup_key)`

Core fields:
- `message`, `source_file`, `source_func`, `level`, `component`
- `count`, `first_seen`, `last_seen`
- `sample_fields_json`

## Dedup semantics

- Strict key: `message + "|" + source_file`
- No fuzzy normalization in v1
- Tradeoff accepted for deterministic explainability

## Update semantics

- `log_events`: append-only
- `log_dedup`: upsert increments and timestamp min/max updates
  - mutable columns in upsert are intentionally limited to avoid DuckDB index/upsert constraints

## Query fit

The model is sufficient for v1 query set:
- status overview
- recent issues
- inspect dedup key
- keyword search
- source hotspots
- time-window summary

## Constraints discovered and locked

- Avoid indexes on `log_dedup` columns heavily updated during upsert (e.g. `last_seen`) due to DuckDB binder/update constraints in tested path.
- Keep `fields_json` flexible in v1; promote selected fields to columns only after observed query hotspots.

## Migration posture

- Migration framework is active (`schema_migrations`).
- v1 migrations are additive and traceable.
- Further schema evolution should be query-contract-driven.
