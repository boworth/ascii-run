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

const duckdbDriverName = "duckdb"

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

// SinkStats exposes write-path observability for the embedded store.
type SinkStats struct {
	BeginRuns    int64
	EndRuns      int64
	FlushBatches int64
	FlushEvents  int64
	FlushDedup   int64
	Errors       int64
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

type DuckDBConfig struct {
	Path       string
	RetainRuns int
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
		retainRuns = 10
	}

	s := &DuckDBSink{db: db, retainRuns: retainRuns}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *DuckDBSink) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *DuckDBSink) BeginRun(ctx context.Context, run RunMeta) error {
	if run.RunID == "" || run.ProcessName == "" {
		s.errors.Add(1)
		return fmt.Errorf("run metadata incomplete")
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.errors.Add(1)
		return fmt.Errorf("begin run tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO runs (run_id, process_name, started_at, ended_at, status, git_commit, git_branch, git_dirty)
		VALUES (?, ?, ?, NULL, ?, ?, ?, ?)
	`, run.RunID, run.ProcessName, run.StartedAt, statusOrDefault(run.Status, constants.RunStatusRunning), run.GitCommit, run.GitBranch, run.GitDirty); err != nil {
		s.errors.Add(1)
		return fmt.Errorf("insert run: %w", err)
	}

	oldRows, err := tx.QueryContext(ctx, `
		SELECT run_id
		FROM runs
		WHERE process_name = ?
		ORDER BY started_at DESC
		OFFSET ?
	`, run.ProcessName, s.retainRuns)
	if err != nil {
		s.errors.Add(1)
		return fmt.Errorf("query old runs: %w", err)
	}
	defer oldRows.Close()

	var pruneRunIDs []string
	for oldRows.Next() {
		var runID string
		if err := oldRows.Scan(&runID); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("scan old run id: %w", err)
		}
		pruneRunIDs = append(pruneRunIDs, runID)
	}
	if err := oldRows.Err(); err != nil {
		s.errors.Add(1)
		return fmt.Errorf("iterate old runs: %w", err)
	}

	for _, pruneRunID := range pruneRunIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM log_events WHERE run_id = ? AND process_name = ?`, pruneRunID, run.ProcessName); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("prune events for run %s: %w", pruneRunID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM log_dedup WHERE run_id = ? AND process_name = ?`, pruneRunID, run.ProcessName); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("prune dedup for run %s: %w", pruneRunID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE run_id = ? AND process_name = ?`, pruneRunID, run.ProcessName); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("prune run %s: %w", pruneRunID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		s.errors.Add(1)
		return fmt.Errorf("commit begin run: %w", err)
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
		s.errors.Add(1)
		return fmt.Errorf("update run %s: %w", run.RunID, err)
	}
	s.endRuns.Add(1)
	return nil
}

func (s *DuckDBSink) Flush(ctx context.Context, b Batch) error {
	if len(b.Events) == 0 && len(b.DedupUpserts) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.errors.Add(1)
		return fmt.Errorf("flush tx: %w", err)
	}
	defer tx.Rollback()

	if len(b.Events) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO log_events (
				event_id, run_id, process_name, process_pid, event_time, ingested_at,
				level, entry_type, component, message, source_file, source_line, source_func,
				fields_json, dedup_key
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			s.errors.Add(1)
			return fmt.Errorf("prepare event insert: %w", err)
		}
		for _, ev := range b.Events {
			if _, err := stmt.ExecContext(ctx,
				ev.EventID, ev.RunID, ev.ProcessName, ev.ProcessPID, ev.EventTime, ev.IngestedAt,
				ev.Level, ev.EntryType, ev.Component, ev.Message, ev.SourceFile, ev.SourceLine, ev.SourceFunc,
				ev.FieldsJSON, ev.DedupKey,
			); err != nil {
				_ = stmt.Close()
				s.errors.Add(1)
				return fmt.Errorf("exec event insert: %w", err)
			}
		}
		if err := stmt.Close(); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("close event stmt: %w", err)
		}
	}

	if len(b.DedupUpserts) > 0 {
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
			s.errors.Add(1)
			return fmt.Errorf("prepare dedup upsert: %w", err)
		}
		for _, d := range b.DedupUpserts {
			if _, err := stmt.ExecContext(ctx,
				d.RunID, d.ProcessName, d.DedupKey, d.Message, d.SourceFile, d.SourceFunc,
				d.Level, d.Component, d.Count, d.FirstSeen, d.LastSeen, d.SampleFieldsJSON,
			); err != nil {
				_ = stmt.Close()
				s.errors.Add(1)
				return fmt.Errorf("exec dedup upsert: %w", err)
			}
		}
		if err := stmt.Close(); err != nil {
			s.errors.Add(1)
			return fmt.Errorf("close dedup stmt: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		s.errors.Add(1)
		return fmt.Errorf("commit flush: %w", err)
	}
	s.flushBatches.Add(1)
	s.flushEvents.Add(int64(len(b.Events)))
	s.flushDedup.Add(int64(len(b.DedupUpserts)))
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

	migrations := []struct {
		id  string
		sql string
	}{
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

	for _, m := range migrations {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE id = ? LIMIT 1`, m.id).Scan(&exists); err == nil {
			continue
		} else if err != sql.ErrNoRows {
			return fmt.Errorf("check migration %s: %w", m.id, err)
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", m.id, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(id, applied_at) VALUES(?, ?)`, m.id, time.Now()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %s: %w", m.id, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", m.id, err)
		}
	}
	return s.analyze(ctx)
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

func statusOrDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
