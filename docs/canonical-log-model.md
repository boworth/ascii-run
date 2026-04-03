# Canonical Log Model (Ingestion Contract)

Status: locked for DB-first implementation.

## Purpose

Define the normalized event shape written by the daemon worker into the embedded DuckDB store.
This is the single canonical model used by DB queries and future MCP tools.

## Source inputs

- Structured gRPC entries (`proto/log.proto` -> `pb.LogEntry`)
- Daemon routing context:
  - process name
  - process pid (if known)
  - run id (assigned by daemon)

## Scope (v1)

- **Included:** structured gRPC log entries only.
- **Excluded:** raw stdout/stderr fallback lines (remain file-only under `~/.ascii/logs/`).
- **Excluded:** direct ring-buffer reads for agent tooling.

## Canonical event fields

Each ingested structured log event is normalized to:

- `run_id` (TEXT): unique id for a daemon run scope.
- `process_name` (TEXT): configured process key from `ascii.yaml`.
- `process_pid` (INTEGER, nullable): pid when available.
- `event_time` (TIMESTAMP): from protobuf `time`; fallback to daemon receive time.
- `ingested_at` (TIMESTAMP): daemon receive time.
- `level` (TEXT): one of `debug|info|warn|error` (lowercase).
- `entry_type` (TEXT): `standard|ascii|dump|profile`.
- `component` (TEXT): logger component name.
- `message` (TEXT): entry message text.
- `source_file` (TEXT): source file (as sent by logger).
- `source_line` (INTEGER): source line.
- `source_func` (TEXT): source function.
- `fields_json` (JSON/TEXT): normalized key-value payload (string values in v1).
- `dedup_key` (TEXT): `message + "|" + source_file` (strict v1 rule).

## Normalization rules

1. Level mapping:
   - protobuf enum -> lowercase string.
2. Entry type mapping:
   - `STANDARD -> standard`, `ASCII -> ascii`, `DUMP -> dump`, `PROFILE -> profile`.
3. Timestamp handling:
   - if protobuf timestamp exists, use as `event_time`.
   - else use current daemon time.
4. Source handling:
   - if source missing, store empty string + line 0.
5. Fields handling:
   - convert repeated key/value into object map.
   - on duplicate keys in one event: last value wins (v1 deterministic behavior).
6. Dedup key:
   - exact string concatenation of message and source_file.
   - no fuzzy matching, no normalization of whitespace/case.

## Contract guarantees

- Events are immutable once persisted (v1).
- Dedup aggregation is performed in store tables; raw canonical rows remain queryable.
- Query layer is the only read path for agent consumers.

## Self-contained deployment constraints

- Embedded DB only (DuckDB file local to daemon host).
- No external DB service/process required.
- Daemon is the only writer.
- Future MCP tools read through daemon query layer only.
