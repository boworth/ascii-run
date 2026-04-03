# ascii — status

## what it is

A process manager and logging harness for dev workflows, designed for both humans (TUI) and AI agents (MCP). Run, monitor, and query your services from the terminal or through an agent.

## what's built

### daemon + process manager (Go)
- Background daemon that owns and supervises processes
- Auto-starts on first `ascii run`, communicates via unix socket
- Build-before-run (Makefile-based, language-agnostic)
- Process lifecycle: run, stop, restart with configurable timeouts (SIGTERM → SIGKILL)
- Ghost process detection — warns if a prior instance is still running
- Structured log ingestion path: logger client (`pkg/log`) → gRPC unix socket → daemon routing → per-process ring buffer
- Raw stdout/stderr fallback capture to `~/.ascii/logs/<process>.log`
- 1500-line per-process ring buffer + subscriber system for attach clients

### CLI (Go)
- `ascii run <name> [profile] [-- args...]` — build + start in background
- `ascii stop <name>` — graceful shutdown
- `ascii restart <name>` — stop + build + start
- `ascii status` — show all processes and state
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

### 1. Baseline + DB-first contract lock (in progress)
- MCP must read only from the formatted DuckDB query layer
- Ring buffer is for TUI/attach only
- Query semantics must be defined and tested before MCP implementation

### 2. Canonical model + DuckDB schema
- Define normalized ingestion contract from protobuf entries
- Define v1 DuckDB schema (run metadata + deduped entries + timestamps/counts)
- Lock dedup rule: exact `message + source_file`

### 3. Query patterns before MCP
- Define and test query contracts first (status overview, errors, inspect key, search)
- Implement internal query service interface used by future MCP handlers

### 4. Worker + DuckDB pipeline
- Add worker that consumes structured entries and writes batched updates (~100ms)
- Add indexes for component, level, source_file, source_func
- Clear/rotate store on new run (current policy)

### 5. Then MCP
- Implement stdio MCP tools strictly through the query service
- No direct ring buffer reads in MCP
