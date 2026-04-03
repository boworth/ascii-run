# Query Patterns v1 (Defined before MCP)

Status: locked contract targets for internal query service.

All agent-facing reads must map to one of these patterns.

## Q1: Status Overview

Purpose: quick health snapshot per process/run.

Inputs:
- `process_name` (required)
- `run_id` (optional, defaults active)

Returns:
- run status
- total events
- error count
- warn count
- last event time
- top components by event volume (small N)

## Q2: Recent Errors/Warnings

Purpose: diagnose what is currently broken.

Inputs:
- `process_name` (required)
- `level_min` (`warn` default)
- `limit` (default 20)

Returns:
- recent matching dedup entries ordered by `last_seen desc`
- each row: key, message, source, component, level, count, first/last seen

## Q3: Inspect Dedup Key

Purpose: drill into one issue cluster.

Inputs:
- `process_name` (required)
- `dedup_key` (required)
- `limit_events` (default 50)

Returns:
- dedup aggregate row
- recent canonical events for same key (time ordered desc)

## Q4: Keyword Search

Purpose: flexible lookup across message/source/fields.

Inputs:
- `process_name` (required)
- `query` (required)
- `limit` (default 50)

Search scope:
- `message`
- `component`
- `source_file`
- `source_func`
- serialized `fields_json`

Returns:
- canonical events ordered by most recent

## Q5: Source Hotspots

Purpose: find noisy/broken files/functions quickly.

Inputs:
- `process_name` (required)
- `level_min` (optional)
- `limit` (default 20)

Returns:
- grouped counts by `(source_file, source_func)`
- optional level breakdown

## Q6: Time Window Summary

Purpose: summarize recent behavior.

Inputs:
- `process_name` (required)
- `since` (timestamp or relative window)

Returns:
- event counts by level
- top dedup keys since window start
- last seen timestamp

## Response contract principles

- Compact payloads (MCP token efficiency later).
- Stable keys and deterministic ordering.
- No pagination in v1 (bounded limits only).
- Query layer returns typed structs, not arbitrary SQL maps.
