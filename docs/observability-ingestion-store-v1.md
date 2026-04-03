# Observability for Ingestion + Store (v1)

This step adds built-in counters for the DB-first pipeline.

## Route-level counters (daemon)

- `route.received`: structured entries received by daemon route path
- `route.routed`: entries successfully mapped to a managed process
- `route.unknown`: entries dropped because process mapping failed

## Worker counters

- `worker.received`: entries accepted by worker ingest API
- `worker.dropped`: entries dropped due to full worker queue
- `worker.flushed`: canonical events successfully flushed
- `worker.errors`: worker/sink operation errors
- `worker.queue_depth`: current queue depth snapshot

## DuckDB sink counters

- `duckdb.begin_runs`: successful run-start lifecycle writes
- `duckdb.end_runs`: successful run-end lifecycle writes
- `duckdb.flush_batches`: successful batch commits
- `duckdb.flush_events`: canonical event rows written
- `duckdb.flush_dedup`: dedup upsert rows written
- `duckdb.errors`: sink-level write/migration/update errors

## CLI access

- `ascii metrics`

Returns a compact JSON payload containing route, worker, and duckdb stats.
