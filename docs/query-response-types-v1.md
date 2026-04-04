# Query Response Types v1

All query commands return JSON to stdout. No human-formatted output.
Errors go to stderr. Exit code 0 = success, 1 = error.
Debug/trace interaction types are separate and not yet specced.

Source paths are always absolute (agents call from anywhere on the machine).

---

## ascii logs \<name\>

Default: aggregated dedup groups with counts.

### LogsAggregated (default)

```json
{
  "process": "pricesvc",
  "run_id": "run-abc123",
  "summary": {
    "total_events": 14832,
    "errors": 3,
    "warns": 47,
    "infos": 14782,
    "duration_s": 3600,
    "first_event": "2026-04-03T09:00:00Z",
    "last_event": "2026-04-03T10:00:00Z"
  },
  "ascii": [
    {
      "dedup_key": "position summary|/home/bo/pricesvc/pkg/risk/reporter.go",
      "message": "| Pair     | Size | PnL     | Signal |\n|----------|------|---------|--------|\n| BTC-USD  | 0.5  | +$1,200 | long   |\n| ETH-USD  | 10   | -$340   | flat   |",
      "component": "risk",
      "count": 48,
      "last_seen": "2026-04-03T09:59:00Z"
    }
  ],
  "groups": [
    {
      "dedup_key": "exchange timeout: context deadline exceeded|/home/bo/pricesvc/pkg/exchange/binance.go",
      "message": "exchange timeout: context deadline exceeded",
      "level": "error",
      "component": "exchange",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "count": 3,
      "first_seen": "2026-04-03T09:12:03Z",
      "last_seen": "2026-04-03T09:58:41Z",
      "sample_fields": {
        "exchange": "binance",
        "pair": "BTC-USD",
        "timeout_ms": "5000"
      }
    }
  ]
}
```

Filters applied before aggregation:
- `--level error,warn` — severity filter
- `--component exchange,signals` — component filter
- `--func FetchOrderBook` — source function filter
- `--search "timeout"` — keyword across message/fields/source
- `--last 5m` — time window (5m, 1h, 1d)
- `--limit 50` — max groups returned (default 50)

### LogsInspect (--inspect \<dedup_key\>)

Drill into a specific dedup group. Returns the aggregate stats plus
the most recent raw events matching that key. Hard cap: 20 events.
`--limit` can reduce but not exceed 20.

```json
{
  "process": "pricesvc",
  "run_id": "run-abc123",
  "aggregate": {
    "dedup_key": "exchange timeout: context deadline exceeded|/home/bo/pricesvc/pkg/exchange/binance.go",
    "message": "exchange timeout: context deadline exceeded",
    "level": "error",
    "component": "exchange",
    "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
    "source_func": "FetchOrderBook",
    "count": 3,
    "first_seen": "2026-04-03T09:12:03Z",
    "last_seen": "2026-04-03T09:58:41Z"
  },
  "events": [
    {
      "event_time": "2026-04-03T09:58:41.003Z",
      "level": "error",
      "component": "exchange",
      "message": "exchange timeout: context deadline exceeded",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "fields": {"exchange": "binance", "pair": "BTC-USD", "timeout_ms": "5000"}
    },
    {
      "event_time": "2026-04-03T09:34:17.891Z",
      "level": "error",
      "component": "exchange",
      "message": "exchange timeout: context deadline exceeded",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "fields": {"exchange": "binance", "pair": "ETH-USD", "timeout_ms": "5000"}
    },
    {
      "event_time": "2026-04-03T09:12:03.442Z",
      "level": "error",
      "component": "exchange",
      "message": "exchange timeout: context deadline exceeded",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "fields": {"exchange": "binance", "pair": "SOL-USD", "timeout_ms": "5000"}
    }
  ]
}
```

The agent workflow: `ascii logs pricesvc` → sees 3 timeout errors grouped → `ascii logs pricesvc --inspect <key>` → sees each instance with its unique fields (different pairs triggered it). Now it knows exactly what to look at in the code.

### LogsAround (--around \<dedup_key\>)

Finds the most recent event matching the dedup key, then returns
all events from all components within ±window around that timestamp.

```json
{
  "process": "pricesvc",
  "run_id": "run-abc123",
  "anchor": {
    "dedup_key": "exchange timeout: context deadline exceeded|/home/bo/pricesvc/pkg/exchange/binance.go",
    "event_time": "2026-04-03T09:58:41.003Z",
    "message": "exchange timeout: context deadline exceeded",
    "level": "error",
    "component": "exchange",
    "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
    "source_line": 142,
    "source_func": "FetchOrderBook",
    "fields": {
      "exchange": "binance",
      "pair": "BTC-USD"
    }
  },
  "window_seconds": 5,
  "events": [
    {
      "event_time": "2026-04-03T09:58:38.100Z",
      "level": "warn",
      "component": "exchange",
      "message": "connection pool at 95%",
      "source_file": "/home/bo/pricesvc/pkg/exchange/pool.go",
      "source_line": 67,
      "source_func": "Acquire",
      "fields": {"active": "19", "max": "20"}
    },
    {
      "event_time": "2026-04-03T09:58:41.003Z",
      "level": "error",
      "component": "exchange",
      "message": "exchange timeout: context deadline exceeded",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "fields": {"exchange": "binance", "pair": "BTC-USD"}
    },
    {
      "event_time": "2026-04-03T09:58:41.250Z",
      "level": "warn",
      "component": "signals",
      "message": "stale price data, skipping tick",
      "source_file": "/home/bo/pricesvc/pkg/signals/momentum.go",
      "source_line": 44,
      "source_func": "OnTick",
      "fields": {"stale_ms": "1200"}
    },
    {
      "event_time": "2026-04-03T09:58:42.010Z",
      "level": "info",
      "component": "risk",
      "message": "position hold — no fresh signal",
      "source_file": "/home/bo/pricesvc/pkg/risk/manager.go",
      "source_line": 201,
      "source_func": "Evaluate",
      "fields": {}
    }
  ]
}
```

---

## ascii logs \<name\> --diff --component \<component\>

Diff is always per-component. The `--component` flag is required with `--diff`.
Compare one component's behavior across runs (or time windows).

Each run captures the git commit hash of the code that was running, so the
agent can trace log changes to code changes. This is the key power: the agent
sees "this error started appearing in commit abc123" and can go read the diff.

Default baseline: previous run. Override: `--diff-run <run_id>`.

### DiffRuns (--diff / --diff-run)

Each diff group includes sample events (up to 3) so the agent sees actual
field variation, not just counts.

```json
{
  "process": "pricesvc",
  "component": "exchange",
  "current_run": {
    "run_id": "run-abc123",
    "git_commit": "a1b2c3d",
    "git_branch": "main",
    "started_at": "2026-04-03T09:00:00Z"
  },
  "baseline_run": {
    "run_id": "run-xyz789",
    "git_commit": "e4f5a6b",
    "git_branch": "main",
    "started_at": "2026-04-02T14:00:00Z"
  },
  "new_groups": [
    {
      "dedup_key": "exchange timeout: context deadline exceeded|/home/bo/pricesvc/pkg/exchange/binance.go",
      "message": "exchange timeout: context deadline exceeded",
      "level": "error",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 142,
      "source_func": "FetchOrderBook",
      "count": 3,
      "first_seen": "2026-04-03T09:12:03Z",
      "last_seen": "2026-04-03T09:58:41Z",
      "sample_events": [
        {
          "event_time": "2026-04-03T09:58:41.003Z",
          "fields": {"exchange": "binance", "pair": "BTC-USD", "timeout_ms": "5000"}
        },
        {
          "event_time": "2026-04-03T09:34:17.891Z",
          "fields": {"exchange": "binance", "pair": "ETH-USD", "timeout_ms": "5000"}
        },
        {
          "event_time": "2026-04-03T09:12:03.442Z",
          "fields": {"exchange": "binance", "pair": "SOL-USD", "timeout_ms": "5000"}
        }
      ]
    }
  ],
  "resolved_groups": [
    {
      "dedup_key": "rate limit backoff|/home/bo/pricesvc/pkg/exchange/binance.go",
      "message": "rate limit backoff",
      "level": "warn",
      "source_file": "/home/bo/pricesvc/pkg/exchange/binance.go",
      "source_line": 98,
      "source_func": "Send",
      "baseline_count": 22,
      "baseline_last_seen": "2026-04-02T15:45:22Z",
      "baseline_sample_fields": {"backoff_ms": "500", "endpoint": "/api/v3/depth"}
    }
  ],
  "changed_groups": [
    {
      "dedup_key": "ws reconnect|/home/bo/pricesvc/pkg/exchange/ws.go",
      "message": "websocket reconnect",
      "level": "warn",
      "source_file": "/home/bo/pricesvc/pkg/exchange/ws.go",
      "source_line": 210,
      "source_func": "reconnectLoop",
      "baseline_count": 2,
      "current_count": 18,
      "delta_pct": 800.0,
      "baseline_sample_fields": {"reason": "ping timeout"},
      "current_sample_events": [
        {
          "event_time": "2026-04-03T09:59:01.200Z",
          "fields": {"reason": "read deadline exceeded", "duration_ms": "30000"}
        },
        {
          "event_time": "2026-04-03T09:55:12.800Z",
          "fields": {"reason": "read deadline exceeded", "duration_ms": "30000"}
        }
      ]
    }
  ],
  "unchanged_count": 5
}
```

The agent workflow with git context:
1. `ascii logs pricesvc --diff --component exchange` → sees new timeout errors
2. Notes `current_run.git_commit = a1b2c3d`, `baseline_run.git_commit = e4f5a6b`
3. Runs `git diff e4f5a6b..a1b2c3d -- pkg/exchange/` → sees what code changed
4. Finds the bug in the code change, fixes it

Without git context, the agent just knows "errors appeared" but can't trace
back to the code change that caused them.

### DiffWindow (--diff-window 1h)

Compare two adjacent time windows within the same run, same component.
`--diff-window 1h` = last 1h vs the 1h before that.
`--diff-window 1d` = last 24h vs the 24h before that.

Same group shape as DiffRuns (with sample events), but scoped by time
ranges within one run. Since it's the same run/commit, there's no git
context to compare — this is for catching behavioral drift over time
(e.g. error rate increasing within the same deployment).

```json
{
  "process": "pricesvc",
  "component": "exchange",
  "run_id": "run-abc123",
  "git_commit": "a1b2c3d",
  "current_window": {
    "from": "2026-04-03T09:00:00Z",
    "to": "2026-04-03T10:00:00Z"
  },
  "baseline_window": {
    "from": "2026-04-03T08:00:00Z",
    "to": "2026-04-03T09:00:00Z"
  },
  "new_groups": [],
  "resolved_groups": [],
  "changed_groups": [
    {
      "dedup_key": "ws reconnect|/home/bo/pricesvc/pkg/exchange/ws.go",
      "message": "websocket reconnect",
      "level": "warn",
      "source_file": "/home/bo/pricesvc/pkg/exchange/ws.go",
      "source_line": 210,
      "source_func": "reconnectLoop",
      "baseline_count": 2,
      "current_count": 18,
      "delta_pct": 800.0,
      "baseline_sample_fields": {"reason": "ping timeout"},
      "current_sample_events": [
        {
          "event_time": "2026-04-03T09:55:12.800Z",
          "fields": {"reason": "read deadline exceeded", "duration_ms": "30000"}
        }
      ]
    }
  ],
  "unchanged_count": 5
}
```

---

## ascii profile \<name\>

Query profiler data (PROFILE entry type events).
Aggregates across the rolling window stored in DuckDB.

### ProfileResult

```json
{
  "process": "pricesvc",
  "run_id": "run-abc123",
  "functions": [
    {
      "name": "FetchOrderBook",
      "count": 1200,
      "avg_ns": 4500000,
      "min_ns": 1200000,
      "max_ns": 52000000,
      "total_ns": 5400000000,
      "mem_samples": 12,
      "avg_alloc_bytes": 8192,
      "avg_allocs": 45
    },
    {
      "name": "ComputeMomentum",
      "count": 8400,
      "avg_ns": 180000,
      "min_ns": 95000,
      "max_ns": 3200000,
      "total_ns": 1512000000,
      "mem_samples": 84,
      "avg_alloc_bytes": 2048,
      "avg_allocs": 12
    }
  ]
}
```

Filters:
- `--func FetchOrderBook` — single function
- `--sort avg_ns` — sort by: avg_ns, max_ns, count, total_ns, avg_alloc_bytes (default: total_ns)
- `--last 5m` — time window
- `--limit 20` — max functions (default 20)

### ProfileDiff (--diff)

Same idea as logs diff — compare profile stats between runs.

```json
{
  "process": "pricesvc",
  "current_run": "run-abc123",
  "baseline_run": "run-xyz789",
  "functions": [
    {
      "name": "FetchOrderBook",
      "current": {
        "count": 1200,
        "avg_ns": 4500000,
        "max_ns": 52000000
      },
      "baseline": {
        "count": 1180,
        "avg_ns": 2100000,
        "max_ns": 8000000
      },
      "delta": {
        "avg_ns_pct": 114.3,
        "max_ns_pct": 550.0
      }
    }
  ]
}
```

---

## ascii status

### StatusResult

```json
{
  "processes": [
    {
      "name": "pricesvc",
      "state": "running",
      "pid": 48231,
      "lang": "go",
      "started_at": "2026-04-03T09:00:00Z",
      "uptime_s": 3600,
      "run_id": "run-abc123",
      "git_commit": "a1b2c3d",
      "git_branch": "main",
      "git_dirty": false,
      "debug_mode": false
    }
  ]
}
```

---

## ascii metrics

### MetricsResult

```json
{
  "processes": {
    "pricesvc": {
      "route": {
        "received": 15000,
        "dropped": 0
      },
      "worker": {
        "received": 15000,
        "dropped": 0,
        "flushed": 14832,
        "errors": 0,
        "queue_depth": 3
      },
      "store": {
        "begin_runs": 1,
        "end_runs": 0,
        "flush_batches": 148,
        "flush_events": 14832,
        "flush_dedup": 312,
        "errors": 0
      }
    }
  }
}
```

---

## ascii trace list \<name\>

### TraceListResult

```json
{
  "process": "pricesvc",
  "tracepoints": [
    {
      "id": 1,
      "func": "main.FetchOrderBook",
      "hit_count": 42
    }
  ]
}
```

---

## Error shape (all commands)

```json
{
  "error": "no run found for process \"pricesvc\"",
  "command": "logs",
  "process": "pricesvc"
}
```

---

## Notes

- All timestamps are RFC3339 with sub-second precision.
- All source paths are absolute from filesystem root.
- dedup_key format: `message|source_file` (pipe-separated).
- Profile data arrives as entry_type=PROFILE in log_events with stats in fields_json.
  The profile query aggregates across multiple flush windows for the same function name.
- Trace data arrives as entry_type=TRACE. Listed via `trace list`, not queried via `logs`.
- `--around` window defaults to ±5s. Future: make configurable.
- `--diff` with no argument uses the previous run. `--diff-run` takes an explicit run_id.
- `--diff` requires `--component`. No global diffs across all components.
- `--diff-window` takes a Go duration (1h, 1d, 5m). Compares [now-2d, now-1d] vs [now-1d, now].

## Storage implications (changes from v1)

### Multi-run retention
The current v1 implementation deletes all data on `BeginRun`. This must change
to support diffing. New policy:
- Retain last N runs per process (default: 10, configurable via `retain_runs`).
- On `BeginRun`, prune runs beyond the limit (oldest first).
- Dedup aggregates (`log_dedup`) are kept per-run — they're the diff source.
- Compression for older runs: keep dedup aggregates + sample events, prune
  bulk log_events after a configurable threshold (e.g., keep full events for
  last 3 runs, dedup-only for runs 4-10).

### Git context on runs
The `runs` table gets new columns:
- `git_commit TEXT` — short hash captured at `ascii run` time
- `git_branch TEXT` — branch name
- `git_dirty BOOLEAN` — whether working tree had uncommitted changes

Captured by the daemon at process launch time via `git rev-parse --short HEAD`
and `git branch --show-current` in the process's configured `path` directory.

### Schema migration
This requires migration 0004:
- `ALTER TABLE runs ADD COLUMN git_commit TEXT;`
- `ALTER TABLE runs ADD COLUMN git_branch TEXT;`
- `ALTER TABLE runs ADD COLUMN git_dirty BOOLEAN DEFAULT false;`
- Change `BeginRun` from truncate-all to insert + prune-oldest.
