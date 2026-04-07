# Ingestion Worker Design Notes (DB-first)

This document captures the high-impact decisions for how structured logs are transformed into agent-usable data.

## Why this stage matters

The ingestion worker is the semantic boundary between raw log events and query-ready intelligence.
Mistakes here create noisy/expensive agent responses later, so we lock normalization + dedup rules early.

## Pipeline shape (v1)

1. Daemon receives structured `pb.LogEntry`.
2. Daemon routes to process ring buffer (TUI path).
3. Daemon also enqueues same entry into ingestion worker.
4. Worker normalizes event into canonical row.
5. Worker computes strict dedup key (`message|source_file`).
6. Worker accumulates batch (events + dedup upserts).
7. Sink flushes to embedded DB (DuckDB sink added in next step).

## Context optimization strategy for agent use

- Keep canonical rows immutable and complete.
- Build dedup aggregates that preserve:
  - count
  - first_seen / last_seen
  - representative metadata (component/level/source/sample fields)
- Ensure drill-down can recover recent raw events for the same dedup cluster.

This gives a compact top-level diagnostic view while preserving context for deeper investigation.

## "Vectorization" approach in this project

For v1, "vectorization" means turning irregular event streams into:
- fixed-schema canonical rows (`log_events`)
- compact aggregation vectors (`log_dedup`) indexed by source/component/level/time

Embedding vectors/embeddings is intentionally deferred. The current query patterns are solved by deterministic structured indexing.

## Dedup trade-offs (v1)

Key: `message + source_file` (strict, deterministic).

Pros:
- Predictable and explainable.
- Fast to compute.
- Aligns with existing decisions.

Known limitations:
- Dynamic message text can fragment clusters.
- Same message in same file but different function can collide.

Mitigation path (future): optional key extensions with `source_func` or message templates.

## Metadata retention policy

Always keep:
- process/run identity
- level and entry_type
- source file/line/function
- component
- fields payload as JSON
- event and ingest timestamps

No metadata is dropped in canonical rows; aggregation is additive.

## Reliability/backpressure policy (v1)

- In-memory bounded queue for ingestion worker.
- On queue full: drop newest enqueue and increment drop counter.
- Flush interval defaults to ~100ms.
- Sink failures are counted; retry strategy comes with DB writer hardening.

## Self-contained deployment guardrails

- Daemon is single writer.
- Embedded DB file local to `~/.ascii/`.
- No external infra/services.
- Query layer is the only read API for agent tooling.
