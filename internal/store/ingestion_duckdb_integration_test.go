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
