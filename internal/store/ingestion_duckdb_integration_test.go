package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	_ "github.com/marcboeker/go-duckdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestIngestionToDuckDBCorrectness(t *testing.T) {
	t.Parallel()

	dbPath := t.TempDir() + "/agent_store.duckdb"
	sink, err := NewDuckDBSink(DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new duckdb sink: %v", err)
	}
	defer sink.Close()

	worker := NewWorker(Config{
		BatchInterval: 10 * time.Millisecond,
		QueueSize:     64,
		Sink:          sink,
	})
	worker.Start()
	defer worker.Stop()

	run := RunMeta{RunID: "run-1", ProcessName: "svc", StartedAt: time.Now(), Status: "running"}
	if err := worker.BeginRun(run); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	t1 := time.Now().Add(-3 * time.Second)
	t2 := time.Now().Add(-2 * time.Second)
	t3 := time.Now().Add(-1 * time.Second)

	worker.Ingest(Input{
		RunID:       run.RunID,
		ProcessName: run.ProcessName,
		ProcessPID:  1234,
		ReceivedAt:  t1,
		Entry: &pb.LogEntry{
			Time:      timestamppb.New(t1),
			Level:     pb.Level_INFO,
			Type:      pb.EntryType_STANDARD,
			Component: "svc/main",
			Message:   "db connected",
			Fields:    []*pb.Field{{Key: "db", Value: "primary"}},
			Source:    &pb.SourceLocation{File: "main.go", Line: 10, Func: "initDB"},
		},
	})

	worker.Ingest(Input{
		RunID:       run.RunID,
		ProcessName: run.ProcessName,
		ProcessPID:  1234,
		ReceivedAt:  t2,
		Entry: &pb.LogEntry{
			Time:      timestamppb.New(t2),
			Level:     pb.Level_ERROR,
			Type:      pb.EntryType_STANDARD,
			Component: "svc/worker",
			Message:   "boom",
			Fields:    []*pb.Field{{Key: "code", Value: "500"}},
			Source:    &pb.SourceLocation{File: "worker.go", Line: 42, Func: "Run"},
		},
	})

	worker.Ingest(Input{
		RunID:       run.RunID,
		ProcessName: run.ProcessName,
		ProcessPID:  1234,
		ReceivedAt:  t3,
		Entry: &pb.LogEntry{
			Time:      timestamppb.New(t3),
			Level:     pb.Level_ERROR,
			Type:      pb.EntryType_STANDARD,
			Component: "svc/worker",
			Message:   "boom",
			Fields:    []*pb.Field{{Key: "code", Value: "501"}},
			Source:    &pb.SourceLocation{File: "worker.go", Line: 42, Func: "Run"},
		},
	})

	worker.Stop() // flush pending
	stats := worker.Stats()
	if stats.Errors > 0 {
		t.Fatalf("worker flush errors: %+v", stats)
	}

	if err := worker.EndRun(RunMeta{RunID: run.RunID, ProcessName: run.ProcessName, EndedAt: time.Now(), Status: "stopped"}); err != nil {
		t.Fatalf("end run: %v", err)
	}

	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	var events int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM log_events`).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 3 {
		t.Fatalf("expected 3 events, got %d", events)
	}

	var dedupRows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM log_dedup`).Scan(&dedupRows); err != nil {
		t.Fatalf("count dedup: %v", err)
	}
	if dedupRows != 2 {
		t.Fatalf("expected 2 dedup rows, got %d", dedupRows)
	}

	var count int64
	var level, component, sourceFile string
	var firstSeen, lastSeen time.Time
	if err := db.QueryRowContext(ctx, `
		SELECT count, level, component, source_file, first_seen, last_seen
		FROM log_dedup
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
	`, run.RunID, run.ProcessName, "boom|worker.go").Scan(&count, &level, &component, &sourceFile, &firstSeen, &lastSeen); err != nil {
		t.Fatalf("query dedup row: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected dedup count 2, got %d", count)
	}
	if level != "error" {
		t.Fatalf("expected dedup level error, got %q", level)
	}
	if component != "svc/worker" {
		t.Fatalf("expected component svc/worker, got %q", component)
	}
	if sourceFile != "worker.go" {
		t.Fatalf("expected source_file worker.go, got %q", sourceFile)
	}
	if firstSeen.After(lastSeen) {
		t.Fatalf("expected first_seen <= last_seen, got %v > %v", firstSeen, lastSeen)
	}

	var status string
	var endedAt sql.NullTime
	if err := db.QueryRowContext(ctx, `SELECT status, ended_at FROM runs WHERE run_id = ?`, run.RunID).Scan(&status, &endedAt); err != nil {
		t.Fatalf("query run row: %v", err)
	}
	if status != "stopped" {
		t.Fatalf("expected run status stopped, got %q", status)
	}
	if !endedAt.Valid {
		t.Fatalf("expected ended_at to be set")
	}
}

func TestBeginRunTruncatesPreviousRun(t *testing.T) {
	t.Parallel()

	dbPath := t.TempDir() + "/truncate_test.duckdb"
	sink, err := NewDuckDBSink(DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new duckdb sink: %v", err)
	}
	defer sink.Close()

	ctx := context.Background()
	now := time.Now()

	// Start run-1 and flush some events.
	if err := sink.BeginRun(ctx, RunMeta{RunID: "run-1", ProcessName: "svc", StartedAt: now}); err != nil {
		t.Fatalf("begin run-1: %v", err)
	}

	if err := sink.Flush(ctx, Batch{
		Events: []CanonicalEvent{
			{
				EventID:     1,
				RunID:       "run-1",
				ProcessName: "svc",
				ProcessPID:  100,
				EventTime:   now,
				IngestedAt:  now,
				Level:       "info",
				EntryType:   "standard",
				Component:   "svc/main",
				Message:     "hello from run-1",
				SourceFile:  "main.go",
				SourceLine:  10,
				SourceFunc:  "main",
				DedupKey:    "hello|main.go",
			},
			{
				EventID:     2,
				RunID:       "run-1",
				ProcessName: "svc",
				ProcessPID:  100,
				EventTime:   now,
				IngestedAt:  now,
				Level:       "info",
				EntryType:   "standard",
				Component:   "svc/main",
				Message:     "world from run-1",
				SourceFile:  "main.go",
				SourceLine:  20,
				SourceFunc:  "main",
				DedupKey:    "world|main.go",
			},
		},
	}); err != nil {
		t.Fatalf("flush run-1 events: %v", err)
	}

	// Verify run-1 events exist.
	var run1Events int
	if err := sink.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM log_events WHERE run_id = 'run-1'`).Scan(&run1Events); err != nil {
		t.Fatalf("count run-1 events: %v", err)
	}
	if run1Events != 2 {
		t.Fatalf("expected 2 run-1 events, got %d", run1Events)
	}

	// Start run-2 — this should truncate all run-1 data.
	if err := sink.BeginRun(ctx, RunMeta{RunID: "run-2", ProcessName: "svc", StartedAt: now.Add(time.Second)}); err != nil {
		t.Fatalf("begin run-2: %v", err)
	}

	// Verify run-1 data is gone.
	var remaining int
	if err := sink.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM log_events WHERE run_id = 'run-1'`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining run-1 events: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 run-1 events after new run, got %d", remaining)
	}

	// Verify run-2 metadata exists in runs table.
	var runID, status string
	if err := sink.db.QueryRowContext(ctx, `SELECT run_id, status FROM runs WHERE run_id = 'run-2'`).Scan(&runID, &status); err != nil {
		t.Fatalf("query run-2 metadata: %v", err)
	}
	if runID != "run-2" {
		t.Fatalf("expected run_id run-2, got %q", runID)
	}
	if status != "running" {
		t.Fatalf("expected status running, got %q", status)
	}

	// Verify run-1 is no longer in the runs table.
	var oldRuns int
	if err := sink.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE run_id = 'run-1'`).Scan(&oldRuns); err != nil {
		t.Fatalf("count old runs: %v", err)
	}
	if oldRuns != 0 {
		t.Fatalf("expected 0 run-1 entries in runs, got %d", oldRuns)
	}
}
