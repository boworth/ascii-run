# ASCII

A process manager and structured logging harness for dev workflows. Designed for both humans (TUI) and AI agents (CLI).

## What it does

- **Run** processes as background children of a daemon
- **Collect** structured logs via gRPC (not stdout scraping)
- **Query** aggregated/deduplicated logs from embedded DuckDB
- **Profile** function-level timing and allocation stats inline
- **Trace** functions via Delve integration (debug mode)

All query commands emit JSON — designed for programmatic consumption by AI agents.

## Quickstart

```bash
# Build
go build -o ascii ./cmd/ascii

# Add a project
ascii add /path/to/project

# Run a process
ascii run myservice

# Query logs
ascii logs myservice --level error --last 5m

# View live in TUI
ascii attach myservice
```

## Commands

| Command | Description |
|---------|-------------|
| `ascii run [--debug] <name> [profile] [-- args...]` | Build and start a process |
| `ascii stop <name>` | Graceful shutdown (SIGTERM → SIGKILL) |
| `ascii restart <name>` | Stop + build + start |
| `ascii status` | Show all process states (JSON) |
| `ascii metrics` | Show daemon ingestion/store metrics (JSON) |
| `ascii logs <name>` | Query logs with filters (JSON) |
| `ascii profile <name>` | Query profile stats/diff (JSON) |
| `ascii attach <name>` | Open TUI to watch a running process |
| `ascii add [path]` | Add a project to ascii.yaml |
| `ascii list` | List configured processes |
| `ascii kill-ghost <name>` | Kill an orphaned process from a prior run |
| `ascii trace set/list/clear <name>` | Manage Delve tracepoints (debug mode) |
| `ascii daemon` | Start the daemon (usually auto-started) |

## Log query flags

```
ascii logs <name> [--level error,warn] [--component auth,db]
                  [--search "timeout"] [--last 5m] [--limit 20]
                  [--func HandleOrder] [--inspect <dedup_key>]
                  [--around <dedup_key>] [--diff] [--diff-window 1h]
```

## Configuration

`ascii.yaml` lives at the project root:

```yaml
processes:
  myservice:
    path: ./cmd/myservice
    language: go
    run:
      command: make run
```

- Per-process: path, language, build/run commands, env vars
- Arg profiles: named arg bundles resolved at runtime
- Retention: last 10 runs per process (configurable)

## Architecture

```
Your Go Process  ──gRPC──▶  ASCII Daemon (Go)
                               │
                  ┌────────────┼────────────┐
                  ▼            ▼            ▼
            Ring Buffer   Ingestion     DuckDB
            (TUI/attach)  Worker        (agent store)
                               │
                               ▼
                         Query Service
                               │
                    ┌──────────┴──────────┐
                    ▼                     ▼
              CLI (--json)          Profiler
```

- Daemon is single writer, auto-starts on first `ascii run`
- CLI queries read directly from DuckDB via query service
- Ring buffer (1500 rows) is TUI-only, never queried by agents
- Structured logging client: `pkg/log` (Go, gRPC transport)

## Project layout

```
cmd/ascii/        CLI entry point
internal/daemon/  Process supervisor + log routing
internal/store/   DuckDB sink, ingestion worker
internal/query/   Query service interface + DuckDB implementation
pkg/log/          Structured logging client (import in your Go code)
proto/            gRPC protobuf definitions
frontend/         TUI (Bun/TypeScript, pure ANSI)
```
