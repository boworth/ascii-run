package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	_ "github.com/marcboeker/go-duckdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type toggleSink struct {
	inner   Sink
	offline atomic.Bool
}

func (s *toggleSink) BeginRun(ctx context.Context, run RunMeta) error {
	if s.offline.Load() {
		return fmt.Errorf("sink offline")
	}
	return s.inner.BeginRun(ctx, run)
}

func (s *toggleSink) EndRun(ctx context.Context, run RunMeta) error {
	if s.offline.Load() {
		return fmt.Errorf("sink offline")
	}
	return s.inner.EndRun(ctx, run)
}

func (s *toggleSink) Flush(ctx context.Context, b Batch) error {
	if s.offline.Load() {
		return fmt.Errorf("sink offline")
	}
	return s.inner.Flush(ctx, b)
}

func TestOfflineThenReconnect_DBConsistency(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	realSink, err := NewDuckDBSink(DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new duckdb sink: %v", err)
	}
	defer realSink.Close()

	ts := &toggleSink{inner: realSink}

	worker := NewWorker(Config{
		BatchInterval: 10 * time.Millisecond,
		QueueSize:     256,
		Sink:          ts,
	})
	worker.Start()
	defer worker.Stop()

	run := RunMeta{RunID: "run-reconnect", ProcessName: "svc", StartedAt: time.Now(), Status: "running"}
	if err := worker.BeginRun(run); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	// Simulate store being offline while events continue to arrive.
	ts.offline.Store(true)
	for i := 0; i < 20; i++ {
		now := time.Now().Add(time.Duration(i) * time.Millisecond)
		worker.Ingest(Input{
			RunID:       run.RunID,
			ProcessName: run.ProcessName,
			ProcessPID:  2222,
			ReceivedAt:  now,
			Entry: &pb.LogEntry{
				Time:      timestamppb.New(now),
				Level:     pb.Level_WARN,
				Type:      pb.EntryType_STANDARD,
				Component: "svc/reconnect",
				Message:   "temporary-store-outage",
				Fields:    []*pb.Field{{Key: "seq", Value: fmt.Sprintf("%d", i)}},
				Source:    &pb.SourceLocation{File: "reconnect.go", Line: 55, Func: "loop"},
			},
		})
	}

	// Give the worker time to attempt at least one failing flush.
	time.Sleep(60 * time.Millisecond)

	// Reconnect store and wait for eventual consistency.
	ts.offline.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	for {
		stats := worker.Stats()
		if stats.Flushed >= 20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for flush after reconnect: %+v", stats)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := worker.EndRun(RunMeta{RunID: run.RunID, ProcessName: run.ProcessName, EndedAt: time.Now(), Status: "stopped"}); err != nil {
		t.Fatalf("end run: %v", err)
	}

	worker.Stop()

	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	var eventCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ?`, run.RunID, run.ProcessName).Scan(&eventCount); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if eventCount != 20 {
		t.Fatalf("expected 20 events after reconnect, got %d", eventCount)
	}

	var dedupCount int64
	if err := db.QueryRow(`SELECT count FROM log_dedup WHERE run_id = ? AND process_name = ? AND dedup_key = ?`, run.RunID, run.ProcessName, "temporary-store-outage|reconnect.go").Scan(&dedupCount); err != nil {
		t.Fatalf("dedup row: %v", err)
	}
	if dedupCount != 20 {
		t.Fatalf("expected dedup count 20, got %d", dedupCount)
	}

	stats := worker.Stats()
	if stats.Errors == 0 {
		t.Fatalf("expected at least one flush error during offline period")
	}
}
