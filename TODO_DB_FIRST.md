# TODO — DB-first execution plan

Policy lock (completed): Agent queries read only from the formatted DuckDB query layer.

Execution alignment checkpoint completed: `docs/alignment-checkpoint-2026-04-03.md`.
Log behavior lock completed: `docs/log-behavior-lock-v1.md`.
DuckDB store design lock completed: `docs/duckdb-store-design-lock-v1.md`.
Worker pipeline lock completed: `docs/worker-pipeline-lock-v1.md`.
DuckDB index optimization lock completed: `docs/duckdb-index-query-optimization-v1.md`.
Query contract lock completed: `docs/query-contract-lock-v1.md`.
Daemon robustness hardening completed: `docs/daemon-robustness-hardening-v1.md`.

## Phase 0: contract + baseline
- [x] Baseline + DB-first contract lock
  - [x] Lock architecture rule in `DECISIONS.md`
  - [x] Update `STATUS.md` to reflect DB-first order

## Phase 1: data model first
- [x] Define canonical log model (ingestion contract)
- [x] Design DuckDB schema (v1)
- [x] Define query patterns before implementation
- [x] Define internal query service interface (single read path)

## Phase 2: storage pipeline
- [x] Build ingestion worker pipeline
- [x] Implement run lifecycle semantics (clear on new run)
- [x] Implement DuckDB writer + schema bootstrap/migrations
- [x] Implement indexes and query-time optimization
- [x] Add observability for ingestion/store
  - [x] Add daemon metrics integration test coverage

## Phase 3: verification
- [x] Integration tests: ingestion -> DuckDB correctness
  - [x] Daemon route -> worker -> DuckDB structured E2E test
- [x] Integration tests: reconnect/offline + DB consistency
  - [x] Logger gRPC offline/reconnect queue drain integration test
- [x] Query contract tests (pre-MCP)
- [x] Documentation pass (DB/query-first architecture)

## Phase 4: Agent-facing CLI (primary interface)
- [x] `ascii logs <name>` with --level, --component, --search, --last, --func (JSON output)
- [x] `ascii profile <name>` with --func, --sort (JSON output)
- [x] JSON output on `ascii status`, `ascii metrics`
- [x] MCP server wrapping the same query layer

## Phase 5: hardening + release
- [ ] Daemon robustness hardening
- [ ] CLI + packaging hardening
- [ ] Multi-language smoke validation
- [ ] Release/readiness pass
