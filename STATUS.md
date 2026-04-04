# ascii — status

## what it is

A process manager and logging harness for dev workflows, designed for both humans (TUI) and AI agents (CLI). Run, monitor, and query your services from the terminal or through an agent.

## what's built

### daemon + process manager (Go)
- Background daemon that owns and supervises processes
- Auto-starts on first `ascii run`, communicates via unix socket
- Build-before-run (Makefile-based, language-agnostic)
- Process lifecycle: run, stop, restart with configurable timeouts (SIGTERM → SIGKILL)
- Ghost process detection — warns if a prior instance is still running
- Structured log ingestion path: logger client (`pkg/log`) → gRPC unix socket → daemon routing → per-process ring buffer
- Raw stdout/stderr fallback capture to `~/.ascii/logs/<process>.log` (file-only in v1, not DB-ingested)
- 1500-line per-process ring buffer + subscriber system for attach clients
- Logger reconnect queue behavior for STANDARD entries (offline buffer + reconnect drain)
- ASCII/DUMP offline behavior locked: dropped when disconnected

### CLI (Go)
- `ascii run <name> [profile] [-- args...]` — build + start in background
- `ascii stop <name>` — graceful shutdown
- `ascii restart <name>` — stop + build + start
- `ascii status` — show all processes and state
- `ascii metrics` — show ingestion/store counters (route, worker, duckdb)
- `ascii attach <name>` — open TUI to watch a running process
- `ascii add [path]` — validate and add a project (detects language, checks for Makefile)
- `ascii list` — show configured processes
- `ascii kill-ghost <name>` — find and kill orphaned processes

### config (ascii.yaml)
- Per-process: path, language, build/run commands, env vars
- Arg profiles: named arg bundles (e.g. `debug`, `prod`) resolved at runtime
- Default args applied when no profile specified
- Makefile convention: `$(ARGS)` expands to profile args via `make run ARGS="..."`
- Works from any directory — walks up to find ascii.yaml

### TUI frontend (Bun/TypeScript)
- Pure ANSI terminal rendering, no framework
- Column layout: timestamp | level | component | message
- Color: row-level backgrounds for ERROR (red) and WARN (yellow), auto-generated component colors
- Expand/collapse structured JSON detail via enter
- Search: `/` to enter, live filter, escape to clear
- Vim navigation: j/k, G/g, pgup/pgdn
- ASCII block type: centered box display for agent status reports
- Max 1500 rows, dirty-flag rendering
- Mock mode (`--mock`) for development
- Stream mode: reads JSON log events from fd3 (piped by `ascii attach`)

## what's next (DB-first)

### Completed foundation
- DB-first contract lock is in place (CLI queries must read via query layer only)
- Canonical log model + DuckDB schema docs are defined
- Ingestion worker writes canonical events + dedup aggregates
- Embedded DuckDB sink, migrations, and indexes are implemented
- Route/worker/store observability is implemented (`ascii metrics`)
- Integration tests cover ingestion correctness and offline/reconnect consistency
- DuckDB query service + v1 query contract tests are implemented (logs/inspect/around, run+window diffs, profile stats+diff, status)
- Run metadata includes git context capture (commit/branch/dirty) at process startup (best-effort; empty on non-git projects)
- Query CLI commands implemented: `ascii logs <name>`, `ascii profile <name>`
- `ascii status` and `ascii metrics` now emit JSON
- MCP tool surface migrated to v1 query interface
- Inline profiler (`log.Profile`) with zero-alloc hot path, rolling aggregation
- Delve trace integration (`ascii run --debug`, `ascii trace set/list/clear`)

### Next
1. Hardening pass (daemon resilience, packaging/assets, multi-language smoke)
2. CLI polish pass (validation and UX tightening for query flags)
3. Release/readiness pass
