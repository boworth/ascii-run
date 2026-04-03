# ascii — decisions

## components

## DB-first contract lock (2026-04-03)

**DECIDED (hard rule):**
- MCP tools must read **only** from the formatted DuckDB-backed query layer.
- MCP tools must **not** read from the in-memory ring buffer directly.
- MCP tools must **not** query DuckDB directly from tool handlers; they call a single internal query service interface.
- Ring buffer remains a TUI/attach UX buffer, not an agent data source.

This contract is locked before MCP implementation so all query semantics are defined and tested at the DB layer first.

### 1. Logger API
What the developer imports and calls in their code.

- Levels: INFO, WARN, ERROR, DEBUG, and ASCII (special centered block display for agent status/reports)
- Focus on structured logging — key-value fields on every entry
- Persistent state fields via a special function that updates in place instead of new message
- Source location (file/line/func) captured automatically, available to backend
- Custom API, fallback to slog+stdout when harness isn't running
- Default config works out of the box, optional config file overrides

### 1b. Inline Profiler (extension of Logger API)

**DECIDED:**
- `log.Profile("funcName")` returns a handle; `.Done()` on defer captures timing + mem delta.
- Uses `defer` pattern: `defer log.Profile("PriceSignal").Done()`
- Captures per call: wall time (clock_gettime), heap alloc delta (ReadMemStats before/after).
- Shipped over existing gRPC as DUMP-type entries (backend only, never hits TUI).
- Daemon aggregates per function name over a rolling window: p50, p99, max, min, avg, call count, allocs.
- MCP queries this data — "which functions are slowest", "p99 on X", "what's allocating".
- No benchmarking (re-execution). This is real production measurement of real calls.
- Overhead budget: ~20-50ns per decorated call (two clock reads + memstats snapshot).

**Design constraints:**
- Decorator is opt-in per call site. No automatic instrumentation.
- Results are purely for MCP/agent consumption. Never rendered in TUI.
- Rolling window size TBD — needs to be long enough for meaningful percentiles but bounded in memory.

**OPEN:**
- Exact rolling window duration / max samples
- Whether to support nested profiles (profile within a profile)
- Memory measurement granularity — full ReadMemStats is ~1µs, may want lighter approach

### 9. Delve Trace Integration (debugger)

**DECIDED:**
- `ascii run --debug <name>` launches the process under Delve (`dlv exec --headless`).
- Daemon connects to Delve's JSON-RPC API over a unix socket (`~/.ascii/delve-<name>.sock`).
- `ascii trace set/list/clear` manages tracepoints on functions — captures args and return values without stopping execution.
- Trace events flow into the existing log pipeline as `TRACE` entry type (visible in TUI, stored in DuckDB).
- No Delve Go dependency — raw JSON-RPC over socket. Keeps ascii binary lean.
- Debug mode requires a direct binary path in `run` config, not `make run`.
- Scope: trace only. No breakpoints, stepping, or other debugger features yet.
- Go-only. Other languages will use their own debuggers behind the same interface later.

**OPEN:**
- Per-language debugger adapters (debugpy for Python, V8 inspector for TS)
- Whether to support conditional tracepoints
- MCP tool design for trace queries

### 2. Transport
How log entries get from the user's process to the harness.

**DECIDED:**
- Process is completely separate from the harness — sys level background process, no terminal dependency
- Logger client in user's Go code makes gRPC calls to the running harness server
  (individual calls per log entry — e.g. `Log(level, message, fields)`)
- gRPC chosen for multi-language support later
- STANDARD entries are queued during disconnect and drained on reconnect (bounded queue)
- ASCII and DUMP entries are dropped while disconnected (not queued)
- Raw stdout/stderr stay file-only in v1 and are not written into DuckDB

### 3. Store & Processing
Where logs live and how they're queryable.

**DECIDED:**
- The raw log stream from the process is consumed by a **worker/processor**.
- The worker forks the stream into two separate outputs:
  1. **Frontend buffer** — in-memory ring buffer for the TUI. Max 1500 rows per process.
     Human-readable format, optimized for display. **Not a source for MCP queries.**
  2. **Agent store** — a curated, deduplicated, structured DB optimized for MCP queries.
     This is a processed/interpreted version of the logs, not a raw dump.
- The worker handles: dedup, keyword extraction, source context attachment, grouping,
  and deciding what granularity to store at for the agent.
- Cold storage: DuckDB (embedded, via go-duckdb). Self-contained, no external deps.
- Lifecycle: only stores the most recent run. Flush/clear on new run unless configured otherwise.
- Flush interval to DuckDB: ~100ms batches.
- Multi-key indexing: queryable by component, level, file, function — any combination.
- Dedup is strict: only exact same message + source path = same entry. Count + first/last seen as metadata.
- Agent store keeps full deduped logs for the entire run.
- Search tool: flexible keyword/term search across all fields.
- A single internal query layer is the only read path for agent tooling.

**OPEN (remaining):**
- Possible future dedup-key refinements (e.g. include source_func for high-collision workloads)
- Whether to add promoted columns for selected JSON fields based on real query hot paths

### 4. Runner / Daemon
The core process manager. This is the most important component — needs to be rock solid.

**DECIDED:**
- ascii daemon owns and spawns all managed processes. It IS the supervisor.
- `ascii.yaml` lives at a project root. `ascii` command works from anywhere if `.ascii.yaml` is at or above cwd.
- `ascii add <path>` — validates ascii can service a project at that path, adds it to config.
  Validates: can find a Makefile/go.mod/etc, can determine build+run commands.
- On `ascii run <name>`:
  1. FIRST: scan for any existing instance of this process (by binary name, port, etc).
     If found, WARN the user and ask permission to kill it before starting fresh.
     This prevents ghost processes from prior runs/crashes.
  2. Build the project (for Go: `make build` or `go build`)
  3. Spawn the binary as a child of the daemon
  4. Begin collecting logs via gRPC
- `ascii stop <name>` — SIGTERM, wait up to 120s (configurable), then SIGKILL.
- `ascii restart <name>` — stop + run.
- `ascii status` — show all processes and whether they're running/stopped/crashed.
- `ascii attach <name>` — open TUI to watch a running process.
- Restart-on-crash is OFF by default, opt-in per process in config.
  When enabled: configurable backoff, max retries.
- Clean exit (exit 0) = stay dead unless restart policy says otherwise.
- Language support priority: Go first (Makefile + go build), then Python, then TS/JS (bun), then C++ later.

**Daemon details:**
- Daemon starts automatically on first `ascii run` if not already running.
- State stored in `~/.ascii/` — daemon PID, process metadata, socket path.
- CLI talks to daemon via unix socket.
- If daemon dies, child processes become orphans (unavoidable). On daemon restart,
  it should detect orphans and re-adopt or warn about them (same ghost-process detection).

**OPEN:**
- Exact `ascii.yaml` schema
- How does `ascii add` validation work for each language?
- Daemon auto-start mechanics — systemd unit? Just fork on first command?
- Health check beyond "is the PID alive"?

### 5. Frontend (TUI)
The human-facing live view.

**DECIDED:**
- Bun + ANSI TUI — pure terminal, no browser, no framework. Just escape codes.
- One TUI instance per process — run each in its own terminal pane (tiling WM friendly).
- `ascii attach <name>` connects to a running process and streams logs.
- Column layout: timestamp | level | component | message
- Level coloring: background tint on entire row for ERROR (red) and WARN (yellow), 
  colored bg on level column for all levels. Auto-generated component colors via golden angle HSL.
- Expand/collapse structured detail (JSON pretty-print) via enter key.
- Search: `/` to enter, live filter, escape to clear.
- Vim navigation: j/k up/down, G bottom, g top, pgup/pgdn.
- ASCII level: special centered box display for agent status reports/art.
- Max 1500 rows in buffer, oldest trimmed.
- Dirty-flag rendering — only redraws when state changes.

### 6. Language

**DECIDED:**
- Harness (process management, log collection, ring buffer, DuckDB, gRPC server, MCP server): Go
- Frontend TUI: Bun/TypeScript (tui.ts)
- First supported target language for logging: Go (multi-language via gRPC later)

### 7. MCP Server
The agent-facing query interface.

**DECIDED:**
- First target: Claude Code integration (stdio transport)
- Agent has full process control (start, stop, restart) — Claude Code requires user permission
  for every tool call anyway, so the human always approves before anything happens
- Two-level tool design:
  1. Top-level view — short keys, component status, error counts. Minimal tokens.
  2. Drill-down — agent picks a key, gets full structured context (source location, fields, etc.)
- No pagination — the tool design ensures responses are already scoped tight enough
- MCP server is a component of the Go harness, queries the same agent store the worker writes to
- MCP handler code is forbidden from reading ring buffers directly; all reads go through the query service

**OPEN:**
- Exact tool definitions and response formats
- What does the top-level view actually return — components? error classes? both?
- How does the agent specify what it wants to drill into — IDs? component names? keywords?
- stdio transport mechanics for Claude Code integration specifically

### 8. CLI
How the user interacts with ascii from the terminal.

**DECIDED:**
- `ascii run <target>` — build and start process in background, begin collecting logs
- `ascii attach <name>` — open TUI to watch a running process (detach freely, process keeps running)
- `ascii stop <name>` — graceful shutdown
- `ascii restart <name>` — stop + run
- `ascii status` — list running processes and their state
- `ascii list` — show all configured processes
- Config via `.ascii.yaml` at project root — paths, build commands, restart policies, etc.
- Works from any directory as long as `.ascii.yaml` is at or above cwd.

## Architecture

```
┌─────────────┐     gRPC      ┌──────────────────────────────┐
│  Your Go     │──────────────▶│  ascii harness (Go daemon)   │
│  Process     │  log entries  │                              │
│  (background)│               │  ┌─────────┐  ┌──────────┐  │
└─────────────┘               │  │ worker/  │  │ DuckDB   │  │
                              │  │ processor│─▶│ (agent   │  │
┌─────────────┐  attach       │  └────┬─────┘  │  store)  │  │
│  TUI        │◀──────────────│       │        └──────────┘  │
│  (bun tui.ts)│  ring buffer │       │                      │
└─────────────┘               │  ┌────▼─────┐  ┌──────────┐  │
                              │  │ ring     │  │ MCP      │  │
┌─────────────┐  MCP stdio    │  │ buffer   │  │ server   │  │
│  AI Agent   │◀──────────────│  │ (1500row)│  │ (stdio)  │  │
│  (Claude)   │               │  └──────────┘  └──────────┘  │
└─────────────┘               └──────────────────────────────┘
```
