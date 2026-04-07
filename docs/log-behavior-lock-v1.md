# Log Behavior Lock v1

Status: locked for current DB-first implementation.

## 1) Structured logger entries (`pkg/log` -> gRPC)

When harness is reachable:
- Structured entries are sent over gRPC to daemon.
- Daemon routes by process name, appends to process ring buffer, and enqueues for DB ingestion.
- Worker writes canonical events + dedup aggregates to embedded DuckDB.

When harness is unreachable:
- STANDARD structured entries are written to fallback file and also queued in client transport buffer for reconnect drain.
- On reconnect, buffered STANDARD entries are delivered over gRPC.

## 2) Entry type behavior

### STANDARD
- Online: ring buffer + DB ingestion path.
- Offline: fallback file write + client queue for later send.

### ASCII
- Online: sent as structured entry and rendered in TUI attach stream as ASCII block type.
- Offline: **not queued**, **not written to fallback** (dropped by design).

### DUMP
- Online: sent as structured backend entry (not for normal TUI flow).
- Offline: **not queued**, **not written to fallback** (dropped by design).

## 3) Raw stdout/stderr behavior

- Raw stdout/stderr from managed process are captured to `~/.ascii/logs/<process>.log`.
- Raw stdout/stderr are not ingested into DuckDB in v1.
- Query tools operate only on structured DB data.

## 4) Dedup behavior

- Strict dedup key: `message + "|" + source_file`.
- Aggregated in `log_dedup` with `count`, `first_seen`, `last_seen`.

## 5) Run lifecycle behavior

- v1 keeps only the most recent run in embedded DB.
- New run clears previous run data before inserting active run metadata.

## 6) Queue/backpressure behavior

- Logger transport has bounded queue (`maxBufferedEntries`), drops oldest when full.
- Worker ingest queue is bounded; dropped events increment worker drop counters.
- Counters are visible via `ascii metrics`.

## 7) Agent data source rule

- Agent CLI commands must read only through `internal/query` service backed by DuckDB.
- Agent CLI commands must not read ring buffer directly.
