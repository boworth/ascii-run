# Build prompt: Query & CLI layer

You are building the agent-facing query layer for ascii, a process manager and logging harness. The DB pipeline (ingestion, DuckDB storage, dedup aggregation) is already built and tested. Your job is to build the complete query service, CLI commands, and MCP server on top of it.

## Context you must read first

Read these files to understand the current state before planning anything:

### Design docs (read all of these)
- `docs/query-response-types-v1.md` — **the spec**. Every JSON response shape, every flag, every command. This is what you're implementing.
- `DECISIONS.md` — architecture decisions, especially section 7 (Agent Interface) and section 3 (Store & Processing)
- `STATUS.md` — what's built, what's next
- `TODO_DB_FIRST.md` — execution phases, you're implementing Phase 4

### Existing code (read to understand patterns and interfaces)
- `internal/store/model.go` — `RunMeta`, `CanonicalEvent`, `DedupAggregate`, `Batch` (the data model you're querying)
- `internal/store/duckdb_sink.go` — schema, migrations, `BeginRun` lifecycle (you'll modify this)
- `internal/query/service.go` — current query service interface (you'll replace this)
- `internal/query/duckdb_service.go` — current SQL implementations (you'll rewrite this)
- `internal/mcp/server.go` — current MCP server (you'll update this)
- `cmd/ascii/main.go` — CLI entry point (you'll add commands here)
- `internal/daemon/daemon.go` — where processes are launched, where git context needs to be captured
- `pkg/log/profile.go` — how profile data is generated (PROFILE entry type, fields structure)
- `proto/log.proto` — entry types: STANDARD, ASCII, DUMP, PROFILE, TRACE

### Tests (read for patterns)
- `internal/query/service_contract_test.go` — existing contract test patterns
- `internal/store/ingestion_duckdb_integration_test.go` — how DuckDB tests are set up

## What you're building

Three layers, bottom-up. Each layer must be complete and tested before moving to the next.

### Layer 1: Storage foundation

The current `BeginRun` deletes all data on every new run. This must change to support multi-run retention and diffing.

**Changes:**
- Add `GitCommit`, `GitBranch`, `GitDirty` fields to `RunMeta` in `internal/store/model.go`
- Write migration 0004 in `duckdb_sink.go`: add `git_commit TEXT`, `git_branch TEXT`, `git_dirty BOOLEAN DEFAULT false` columns to the `runs` table
- Rewrite `BeginRun` to insert the new run and prune runs beyond the retention limit (default 10) instead of truncating everything. Pruning means: delete the oldest run's rows from `log_events`, `log_dedup`, and `runs` when count exceeds limit. This must be transactional.
- Update `BeginRun` to write git fields into the runs table
- In `internal/daemon/daemon.go`, capture git context at process launch time: run `git rev-parse --short HEAD`, `git branch --show-current`, and check `git status --porcelain` for dirty state, in the process's configured `path` directory. Pass these through `RunMeta` to `BeginRun`. If git commands fail (not a git repo), leave fields empty — this is not an error.
- Write tests: multi-run retention (insert 12 runs, verify only 10 remain), git context round-trip (begin run with git fields, query runs table, verify they're stored)

### Layer 2: Query service interface

Replace the current 6 narrow query methods with a consolidated interface matching the spec in `query-response-types-v1.md`.

**New interface methods (see the spec doc for exact response shapes):**
- `LogsAggregated(req)` — dedup groups with counts, filtered by level/component/func/search/time/limit. Includes `ascii` entries as a separate field. Replaces `StatusOverview`, `RecentIssues`, `SourceHotspots`, `TimeWindowSummary`.
- `LogsInspect(req)` — drill into one dedup key, return aggregate + up to 20 raw events. Replaces `InspectDedupKey`.
- `LogsAround(req)` — context events from all components within +/-5s of the most recent event matching a dedup key. New.
- `DiffRuns(req)` — per-component diff between two runs. Returns new/resolved/changed groups with sample events. Includes git commit context. New.
- `DiffWindows(req)` — per-component diff between two time windows within one run. New.
- `ProfileStats(req)` — aggregate PROFILE entry type events by function name. New.
- `ProfileDiff(req)` — compare profile stats between two runs. New.
- `StatusOverview(req)` — kept but updated to include git context in response.

**Key design rules:**
- All source paths must be absolute (agents call from anywhere on the machine)
- All output is JSON, no human-formatted output, no `--json` flag
- `--diff` requires `--component` — diffs are always per-component
- `LogsInspect` has a hard cap of 20 events
- `LogsAggregated` default limit is 50 groups
- Level filtering uses severity ordering: debug < info < warn < error
- `KeywordSearch` LIKE wildcards must be escaped (this is already fixed in the current code)

**SQL considerations:**
- Diff queries join `log_dedup` for two different `run_id` values, matching on `dedup_key` + `component`, using FULL OUTER JOIN to find new/resolved/changed
- `LogsAround` needs a subquery to find the anchor event time, then a range scan on the time index
- Profile aggregation queries `log_events WHERE entry_type = 'profile'`, parses stats from `fields_json`
- ASCII entries are `entry_type = 'ascii'` in `log_dedup`, queried separately from normal log groups
- Existing indexes should cover most query patterns — check `docs/duckdb-index-query-optimization-v1.md`

**Tests:** Full contract tests for every method. Edge cases: empty results, nonexistent process, nonexistent dedup key, multi-run diff with no overlap, diff with identical runs.

### Layer 3: CLI + MCP

Wire the query service to the CLI and MCP server.

**CLI commands to add in `cmd/ascii/main.go`:**
- `ascii logs <name> [flags]` — calls `LogsAggregated` by default, or `LogsInspect`/`LogsAround`/`DiffRuns`/`DiffWindows` depending on flags
- `ascii profile <name> [flags]` — calls `ProfileStats` or `ProfileDiff`
- Update `ascii status` to return JSON (call through to daemon, format as JSON)
- Update `ascii metrics` to return JSON (already close, just ensure consistent format)

**Flag parsing for `ascii logs`:**
- `--level error,warn` — comma-separated levels
- `--component exchange,signals` — comma-separated components
- `--func HandleOrder` — source function filter
- `--search "timeout"` — keyword search
- `--last 5m` — Go duration string, converted to time window
- `--limit 50` — max groups
- `--inspect <dedup_key>` — switches to LogsInspect mode
- `--around <dedup_key>` — switches to LogsAround mode
- `--diff` — switches to DiffRuns mode (requires --component)
- `--diff-run <run_id>` — explicit baseline run
- `--diff-window 1h` — switches to DiffWindows mode (requires --component)

**CLI output rules:**
- Always JSON to stdout
- Errors as JSON to stderr: `{"error": "message", "command": "logs", "process": "name"}`
- Exit code 0 on success, 1 on error
- No pretty-printing

**MCP server updates in `internal/mcp/server.go`:**
- Replace the 6 current tools with tools matching the new service interface
- Tool names: `ascii_logs`, `ascii_logs_inspect`, `ascii_logs_around`, `ascii_diff_runs`, `ascii_diff_windows`, `ascii_profile`, `ascii_profile_diff`, `ascii_status`
- Each tool calls the corresponding service method
- Update `toolDefs()` with accurate input schemas

**Connection management:**
- CLI query commands open a read-only DuckDB connection (like `cmdMCP` does today via `daemon.AgentStorePath()`)
- This means queries work even when the daemon is running (DuckDB supports concurrent readers)

## What you are NOT building

- Debug/trace interaction (Delve integration, `ascii trace` commands) — separate spec later
- TUI changes — the TUI reads from the ring buffer, not the query layer
- Any changes to the logger client (`pkg/log`) or gRPC transport
- Any changes to the ingestion worker (`internal/store/worker.go`) beyond what's needed for multi-run retention

## Code style

- Short, focused commits
- No unnecessary refactoring beyond what's being changed
- Follow existing patterns in the codebase
- Tests use `t.TempDir()` for DuckDB paths, `t.Parallel()` where safe
- Error messages are lowercase, no trailing punctuation
