# DuckDB Writer + Bootstrap Notes

This step intentionally delivers the **framework** for embedded DuckDB persistence,
while keeping migrations minimal and aligned with the currently locked canonical model.

## What is implemented

- Embedded DuckDB sink (`internal/store/duckdb_sink.go`)
- Startup bootstrap and migration table (`schema_migrations`)
- Initial migration (`0001_init`) for:
  - `runs`
  - `log_events`
  - `log_dedup`
- Worker sink wiring in daemon startup
- Single-run lifecycle behavior in `BeginRun` (clear old data, insert active run)

## Why this is "framework-first"

- Migration mechanism is in place and versioned.
- Schema can now evolve via explicit migration IDs.
- Query contracts and indexing strategy are still the source of truth for future schema tuning.

## Self-contained constraints honored

- Local file DB at `~/.ascii/agent_store.duckdb`
- No external server/service
- Daemon is single writer
- Agent queries read through query layer only

## Next schema-thinking checkpoints before heavy migrations

1. Validate query patterns against realistic log volume.
2. Confirm dedup-key behavior with dynamic message workloads.
3. Decide if/when to split JSON fields into selected promoted columns.
4. Add indexes based on observed query plans (next step in plan).
