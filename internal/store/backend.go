package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/internal/constants"
	_ "github.com/marcboeker/go-duckdb"
)

const (
	duckdbDriverName  = "duckdb"
	defaultRetainRuns = 10
)

type DuckDBSink struct {
	db         *sql.DB
	retainRuns int

	beginRuns    atomic.Int64
	endRuns      atomic.Int64
	flushBatches atomic.Int64
	flushEvents  atomic.Int64
	flushDedup   atomic.Int64
	errors       atomic.Int64
}

// DB returns the underlying *sql.DB connection. Use to share the connection with query services.
func (s *DuckDBSink) DB() *sql.DB {
	return s.db
}

// SinkStats exposes write-path observability for the embedded store.
type SinkStats struct {
	BeginRuns    int64
	EndRuns      int64
	FlushBatches int64
	FlushEvents  int64
	FlushDedup   int64
	Errors       int64
}

type DuckDBConfig struct {
	Path       string
	RetainRuns int
}

type migration struct {
	id  string
	sql string
}

func (s *DuckDBSink) Stats() SinkStats {
	if s == nil {
		return SinkStats{}
	}
	return SinkStats{
		BeginRuns:    s.beginRuns.Load(),
		EndRuns:      s.endRuns.Load(),
		FlushBatches: s.flushBatches.Load(),
		FlushEvents:  s.flushEvents.Load(),
		FlushDedup:   s.flushDedup.Load(),
		Errors:       s.errors.Load(),
	}
}

func NewDuckDBSink(cfg DuckDBConfig) (*DuckDBSink, error) {
	if cfg.Path == "" {
		return nil, fmt.Errorf("duckdb path is required")
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Path), constants.DirPerm); err != nil {
		return nil, fmt.Errorf("create duckdb dir: %w", err)
	}

	db, err := sql.Open(duckdbDriverName, cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("open duckdb: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping duckdb: %w", err)
	}

	retainRuns := cfg.RetainRuns
	if retainRuns <= 0 {
		retainRuns = defaultRetainRuns
	}

	sink := &DuckDBSink{db: db, retainRuns: retainRuns}
	if err := sink.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}

	return sink, nil
}

func (s *DuckDBSink) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *DuckDBSink) BeginRun(ctx context.Context, run RunMeta) error {
	if run.RunID == "" || run.ProcessName == "" {
		return s.fail(fmt.Errorf("run metadata incomplete"))
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.fail(fmt.Errorf("begin run tx: %w", err))
	}
	defer tx.Rollback()

	if err := s.insertRun(ctx, tx, run); err != nil {
		return s.fail(err)
	}
	if err := s.pruneOldRuns(ctx, tx, run.ProcessName); err != nil {
		return s.fail(err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail(fmt.Errorf("commit begin run: %w", err))
	}

	s.beginRuns.Add(1)
	return nil
}

func (s *DuckDBSink) EndRun(ctx context.Context, run RunMeta) error {
	if run.RunID == "" {
		return nil
	}
	if run.EndedAt.IsZero() {
		run.EndedAt = time.Now()
	}

	_, err := s.db.ExecContext(ctx, `
		UPDATE runs
		SET ended_at = ?, status = ?
		WHERE run_id = ?
	`, run.EndedAt, statusOrDefault(run.Status, constants.RunStatusStopped), run.RunID)
	if err != nil {
		return s.fail(fmt.Errorf("update run %s: %w", run.RunID, err))
	}

	s.endRuns.Add(1)
	return nil
}

func (s *DuckDBSink) Flush(ctx context.Context, batch Batch) error {
	if len(batch.Events) == 0 && len(batch.DedupUpserts) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.fail(fmt.Errorf("flush tx: %w", err))
	}
	defer tx.Rollback()

	if err := s.insertEvents(ctx, tx, batch.Events); err != nil {
		return s.fail(err)
	}
	if err := s.upsertDedup(ctx, tx, batch.DedupUpserts); err != nil {
		return s.fail(err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail(fmt.Errorf("commit flush: %w", err))
	}

	s.flushBatches.Add(1)
	s.flushEvents.Add(int64(len(batch.Events)))
	s.flushDedup.Add(int64(len(batch.DedupUpserts)))
	return nil
}

func (s *DuckDBSink) insertRun(ctx context.Context, tx *sql.Tx, run RunMeta) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO runs (run_id, process_name, started_at, ended_at, status, git_commit, git_branch, git_dirty)
		VALUES (?, ?, ?, NULL, ?, ?, ?, ?)
	`, run.RunID, run.ProcessName, run.StartedAt, statusOrDefault(run.Status, constants.RunStatusRunning), run.GitCommit, run.GitBranch, run.GitDirty)
	if err != nil {
		return fmt.Errorf("insert run: %w", err)
	}
	return nil
}

func (s *DuckDBSink) pruneOldRuns(ctx context.Context, tx *sql.Tx, processName string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT run_id
		FROM runs
		WHERE process_name = ?
		ORDER BY started_at DESC
		OFFSET ?
	`, processName, s.retainRuns)
	if err != nil {
		return fmt.Errorf("query old runs: %w", err)
	}
	defer rows.Close()

	var staleRunIDs []string
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			return fmt.Errorf("scan old run id: %w", err)
		}
		staleRunIDs = append(staleRunIDs, runID)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate old runs: %w", err)
	}

	for _, staleRunID := range staleRunIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM log_events WHERE run_id = ? AND process_name = ?`, staleRunID, processName); err != nil {
			return fmt.Errorf("prune events for run %s: %w", staleRunID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM log_dedup WHERE run_id = ? AND process_name = ?`, staleRunID, processName); err != nil {
			return fmt.Errorf("prune dedup for run %s: %w", staleRunID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE run_id = ? AND process_name = ?`, staleRunID, processName); err != nil {
			return fmt.Errorf("prune run %s: %w", staleRunID, err)
		}
	}

	return nil
}

func (s *DuckDBSink) insertEvents(ctx context.Context, tx *sql.Tx, events []CanonicalEvent) error {
	if len(events) == 0 {
		return nil
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO log_events (
			event_id, run_id, process_name, process_pid, event_time, ingested_at,
			level, entry_type, component, message, source_file, source_line, source_func,
			fields_json, dedup_key
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare event insert: %w", err)
	}
	defer stmt.Close()

	for _, event := range events {
		if _, err := stmt.ExecContext(ctx,
			event.EventID,
			event.RunID,
			event.ProcessName,
			event.ProcessPID,
			event.EventTime,
			event.IngestedAt,
			event.Level,
			event.EntryType,
			event.Component,
			event.Message,
			event.SourceFile,
			event.SourceLine,
			event.SourceFunc,
			event.FieldsJSON,
			event.DedupKey,
		); err != nil {
			return fmt.Errorf("exec event insert: %w", err)
		}
	}

	return nil
}

func (s *DuckDBSink) upsertDedup(ctx context.Context, tx *sql.Tx, dedupRows []DedupAggregate) error {
	if len(dedupRows) == 0 {
		return nil
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO log_dedup (
			run_id, process_name, dedup_key, message, source_file, source_func,
			level, component, count, first_seen, last_seen, sample_fields_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, process_name, dedup_key) DO UPDATE SET
			count = log_dedup.count + excluded.count,
			first_seen = LEAST(log_dedup.first_seen, excluded.first_seen),
			last_seen = GREATEST(log_dedup.last_seen, excluded.last_seen),
			sample_fields_json = excluded.sample_fields_json
	`)
	if err != nil {
		return fmt.Errorf("prepare dedup upsert: %w", err)
	}
	defer stmt.Close()

	for _, dedup := range dedupRows {
		if _, err := stmt.ExecContext(ctx,
			dedup.RunID,
			dedup.ProcessName,
			dedup.DedupKey,
			dedup.Message,
			dedup.SourceFile,
			dedup.SourceFunc,
			dedup.Level,
			dedup.Component,
			dedup.Count,
			dedup.FirstSeen,
			dedup.LastSeen,
			dedup.SampleFieldsJSON,
		); err != nil {
			return fmt.Errorf("exec dedup upsert: %w", err)
		}
	}

	return nil
}

func (s *DuckDBSink) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			id TEXT PRIMARY KEY,
			applied_at TIMESTAMP NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, step := range duckDBMigrations() {
		applied, err := s.isMigrationApplied(ctx, step.id)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := s.applyMigration(ctx, step); err != nil {
			return err
		}
	}

	return s.analyze(ctx)
}

func (s *DuckDBSink) isMigrationApplied(ctx context.Context, id string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE id = ? LIMIT 1`, id).Scan(&exists)
	if err == nil {
		return true, nil
	}
	if err == sql.ErrNoRows {
		return false, nil
	}
	return false, fmt.Errorf("check migration %s: %w", id, err)
}

func (s *DuckDBSink) applyMigration(ctx context.Context, step migration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, step.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", step.id, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(id, applied_at) VALUES(?, ?)`, step.id, time.Now()); err != nil {
		return fmt.Errorf("record migration %s: %w", step.id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", step.id, err)
	}

	return nil
}

func duckDBMigrations() []migration {
	return []migration{
		{id: "0001_init", sql: `
			CREATE TABLE IF NOT EXISTS runs (
				run_id TEXT PRIMARY KEY,
				process_name TEXT NOT NULL,
				started_at TIMESTAMP NOT NULL,
				ended_at TIMESTAMP,
				status TEXT NOT NULL
			);

			CREATE TABLE IF NOT EXISTS log_events (
				event_id BIGINT,
				run_id TEXT NOT NULL,
				process_name TEXT NOT NULL,
				process_pid BIGINT,
				event_time TIMESTAMP NOT NULL,
				ingested_at TIMESTAMP NOT NULL,
				level TEXT NOT NULL,
				entry_type TEXT NOT NULL,
				component TEXT,
				message TEXT NOT NULL,
				source_file TEXT,
				source_line INTEGER,
				source_func TEXT,
				fields_json TEXT,
				dedup_key TEXT NOT NULL
			);

			CREATE TABLE IF NOT EXISTS log_dedup (
				run_id TEXT NOT NULL,
				process_name TEXT NOT NULL,
				dedup_key TEXT NOT NULL,
				message TEXT NOT NULL,
				source_file TEXT,
				source_func TEXT,
				level TEXT NOT NULL,
				component TEXT,
				count BIGINT NOT NULL,
				first_seen TIMESTAMP NOT NULL,
				last_seen TIMESTAMP NOT NULL,
				sample_fields_json TEXT,
				PRIMARY KEY (run_id, process_name, dedup_key)
			);
		`},
		{id: "0002_indexes", sql: `
			CREATE INDEX IF NOT EXISTS idx_runs_process_started
				ON runs(process_name, started_at);

			CREATE INDEX IF NOT EXISTS idx_events_run_process_time
				ON log_events(run_id, process_name, event_time);

			CREATE INDEX IF NOT EXISTS idx_events_run_process_component_level
				ON log_events(run_id, process_name, component, level);

			CREATE INDEX IF NOT EXISTS idx_events_run_process_source
				ON log_events(run_id, process_name, source_file, source_func);

			CREATE INDEX IF NOT EXISTS idx_events_run_process_dedup_time
				ON log_events(run_id, process_name, dedup_key, event_time);

			CREATE INDEX IF NOT EXISTS idx_dedup_run_process_component_level
				ON log_dedup(run_id, process_name, component, level);

			CREATE INDEX IF NOT EXISTS idx_dedup_run_process_source
				ON log_dedup(run_id, process_name, source_file, source_func);
		`},
		{id: "0003_drop_incompatible_last_seen_index", sql: `
			DROP INDEX IF EXISTS idx_dedup_run_process_last_seen;
		`},
		{id: "0004_runs_git_context", sql: `
			ALTER TABLE runs ADD COLUMN IF NOT EXISTS git_commit TEXT;
			ALTER TABLE runs ADD COLUMN IF NOT EXISTS git_branch TEXT;
			ALTER TABLE runs ADD COLUMN IF NOT EXISTS git_dirty BOOLEAN DEFAULT false;
		`},
	}
}

func (s *DuckDBSink) analyze(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `ANALYZE log_events;`); err != nil {
		return fmt.Errorf("analyze log_events: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `ANALYZE log_dedup;`); err != nil {
		return fmt.Errorf("analyze log_dedup: %w", err)
	}
	return nil
}

func (s *DuckDBSink) fail(err error) error {
	s.errors.Add(1)
	return err
}

func statusOrDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
