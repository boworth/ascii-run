# DuckDB Index + Query-Time Optimization (v1)

This milestone adds practical query-time optimization while keeping the embedded DB simple.

## Implemented optimizations

1. **Targeted composite indexes** aligned with v1 query patterns:
   - run/process/time scans
   - component+level filtering
   - source file/function filtering
   - dedup key timeline scans
   - dedup recency scans (`last_seen`)

2. **Prepared statements in flush path** for dedup upserts:
   - reduces SQL parse/plan overhead inside batches.

3. **`ANALYZE` statistics refresh**:
   - run after migrations
   - run after new run initialization
   - improves planner decisions for query-heavy reads.

## Index set

- `idx_runs_process_started`
- `idx_events_run_process_time`
- `idx_events_run_process_component_level`
- `idx_events_run_process_source`
- `idx_events_run_process_dedup_time`
- `idx_dedup_run_process_last_seen`
- `idx_dedup_run_process_component_level`
- `idx_dedup_run_process_source`

## Why this is enough for v1

These indexes map directly to locked query patterns:
- status/recent windows
- recent issues by level
- source hotspots
- dedup drill-down over time

Full-text style search over `fields_json` remains a scan in v1 and can be optimized later based on real usage.

## Verification

- `internal/store/indexes_integration_test.go` asserts expected index names exist in DuckDB after migrations.
- Query contract tests in `internal/query/service_contract_test.go` validate query behavior over indexed paths.
