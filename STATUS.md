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
- Log capture from stdout/stderr into a 1500-line ring buffer
- Subscriber system for multiple simultaneous attach clients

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

## what's next

### 1. Go logger client library
The custom `log` package that developers import. Needs to:
- Capture structured fields, source location (file/line/func) automatically
- Support deep nesting and grouping
- Support the ASCII display type for agent status blocks
- Send structured entries to the harness via gRPC (not just stdout)
- Fall back to slog/stdout when harness isn't running

### 2. gRPC transport
- Proto definitions for log entries (level, message, fields, source, component)
- Server in the harness that receives structured logs
- Client in the logger library
- Replaces raw stdout capture with rich structured data

### 3. DuckDB agent store
- Worker/processor that takes structured log entries and writes to DuckDB
- Dedup (exact message + source path), occurrence counting
- Multi-key indexing: component, level, file, function
- 100ms batch flush interval
- Queryable by the MCP server

### 4. MCP server (Claude Code integration)
- stdio transport for Claude Code
- Tools: status overview, error search, log inspect (progressive disclosure)
- Agent can start/stop/restart processes (with user permission)
- Responses optimized for minimal token usage

### 5. polish
- `go install` support for PATH installation
- Daemon resilience (recover from crashes, re-adopt orphans)
- Config validation improvements
- Multi-language testing (Python, TS, C++)
