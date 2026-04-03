# Query Contract Lock v1

Status: locked and test-backed.

## Contract surface

Implemented via `internal/query.Service`:
- `StatusOverview`
- `RecentIssues`
- `InspectDedupKey`
- `KeywordSearch`
- `SourceHotspots`
- `TimeWindowSummary`

## Behavioral guarantees (v1)

1. Deterministic ordering for top-level list outputs.
2. Stable typed response shapes (no ad-hoc maps returned from service methods).
3. Omitted `run_id` resolves latest run for process where applicable.
4. Default filters/limits are applied when request fields are empty:
   - recent issues defaults to `level_min=warn`, bounded limit
   - keyword search bounded limit
   - time-window summary default `since` window
5. Errors are returned for missing run/process resolution.

## Test coverage

- `internal/query/service_contract_test.go`
  - core query behavior and expected outputs for all contract methods.
- `internal/query/service_contract_edge_test.go`
  - default run resolution
  - missing process error behavior
  - default filters/limits behavior
