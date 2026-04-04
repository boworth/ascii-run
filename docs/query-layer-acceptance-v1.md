# Query Layer v1 — Locked Deltas & Acceptance Criteria

Date: 2026-04-04
Scope: Phase 4 implementation (query service + CLI + MCP), following `docs/query-response-types-v1.md`.

## Source of truth (locked)

Primary spec (authoritative):
- `docs/query-response-types-v1.md`
- `docs/agent-build-prompt-query-layer.md`

Supporting context:
- `DECISIONS.md`
- `STATUS.md`
- `TODO_DB_FIRST.md`

When conflicts exist, this lock file resolves them for implementation.

---

## Locked deltas (resolved conflicts)

1. **Retention default**
   - Locked value: **10 runs retained per process** by default.
   - Rationale: aligns with `query-response-types-v1.md` and diffing requirements.
   - Impact: supersedes older text in `DECISIONS.md` that references 5.

2. **JSON output behavior (agent-facing commands)**
   - `ascii logs`, `ascii profile`, `ascii status`, `ascii metrics` return JSON by default.
   - No `--json` requirement for these commands in v1 query layer.
   - Errors for these commands use JSON envelope on stderr:
     - `{"error":"...","command":"...","process":"..."}`

3. **Diff semantics**
   - `--diff` requires `--component`.
   - No global all-component diff mode in v1.
   - `--diff-window <duration>` is per-component and within one run.

4. **Inspect semantics**
   - `LogsInspect` hard cap is **20 events**.
   - `--limit` may reduce result size, never exceed 20.

5. **Aggregated logs default limit**
   - `LogsAggregated` default group limit is **50**.

6. **Around semantics**
   - `LogsAround` anchors on the most recent matching event and returns ±5s context by default.

7. **Path semantics**
   - Response `source_file` paths must be absolute in output.

8. **MCP tool surface**
   - Replace old MCP tools with:
     - `ascii_logs`
     - `ascii_logs_inspect`
     - `ascii_logs_around`
     - `ascii_diff_runs`
     - `ascii_diff_windows`
     - `ascii_profile`
     - `ascii_profile_diff`
     - `ascii_status`

---

## Acceptance criteria by layer

## Layer 1 — Storage foundation

### L1.A Data model + schema
- `RunMeta` includes: `GitCommit`, `GitBranch`, `GitDirty`.
- DuckDB migration `0004` adds `runs.git_commit`, `runs.git_branch`, `runs.git_dirty BOOLEAN DEFAULT false`.

### L1.B Run lifecycle
- `BeginRun` no longer truncates all data.
- `BeginRun` inserts current run, then prunes oldest runs for the process beyond retention limit (10 default).
- Pruning is transactional and deletes from `log_events`, `log_dedup`, then `runs` for pruned `run_id` values.

### L1.C Git context capture
- Daemon captures git metadata in process path at launch:
  - `git rev-parse --short HEAD`
  - `git branch --show-current`
  - dirty from `git status --porcelain`
- Git command failure is non-fatal (fields remain empty/default).

### L1.D Tests
- Retention test: create 12 runs, verify only 10 remain (oldest removed).
- Git round-trip test: begin run with git fields, verify persistence in `runs`.

---

## Layer 2 — Query service interface + implementation

### L2.A Interface replacement
- Old methods removed/replaced by:
  - `LogsAggregated`
  - `LogsInspect`
  - `LogsAround`
  - `DiffRuns`
  - `DiffWindows`
  - `ProfileStats`
  - `ProfileDiff`
  - `StatusOverview`

### L2.B Query behavior
- Level filtering respects severity ordering: debug < info < warn < error.
- Keyword search escapes `%`, `_`, and `\` for LIKE.
- ASCII entries handled separately in `LogsAggregated` response (`ascii` field).
- `LogsInspect` limit enforced with cap 20.
- Diff methods include git run context where specified.

### L2.C Tests
- Contract tests for all methods.
- Edge tests include:
  - empty results
  - missing process
  - missing dedup key
  - no-overlap run diff
  - identical-run diff

---

## Layer 3 — CLI + MCP

### L3.A CLI
- Add `ascii logs <name>` routing to aggregate/inspect/around/diff-runs/diff-windows modes.
- Add `ascii profile <name>` routing to stats/diff.
- `ascii status` and `ascii metrics` emit JSON.
- Query commands open DuckDB read connection directly (read-only usage pattern) via agent store path.

### L3.B CLI output contract
- Success JSON -> stdout.
- Error JSON envelope -> stderr.
- Exit code: 0 success, 1 error.
- No pretty-printing for query responses.

### L3.C MCP
- Tool list and schemas match locked tool names.
- MCP handlers call query service methods directly.

---

## Step-1 done definition

Step 1 is complete when:
- This lock doc exists and is committed.
- The implementation team uses this file as the acceptance checklist for Steps 2–11.
