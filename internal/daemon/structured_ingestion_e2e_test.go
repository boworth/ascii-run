package daemon

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/store"
	pb "github.com/bo/ascii/proto/logpb"
	_ "github.com/marcboeker/go-duckdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestStructuredIngestionE2E_DaemonRouteToDuckDB(t *testing.T) {
	cfg := &config.Config{Processes: map[string]*config.ProcessConfig{
		"svc": {},
	}}
	d := New("/tmp/ascii.yaml", cfg)

	dbPath := t.TempDir() + "/agent_store.duckdb"
	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new duckdb sink: %v", err)
	}
	defer sink.Close()

	d.ingestor.SetSink(sink)
	d.ingestor.Start()
	defer d.ingestor.Stop()

	runID := "run-e2e-1"
	d.mu.Lock()
	d.runIDs["svc"] = runID
	d.mu.Unlock()

	if err := d.ingestor.BeginRun(store.RunMeta{
		RunID:       runID,
		ProcessName: "svc",
		StartedAt:   time.Now(),
		Status:      "running",
	}); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	ts := time.Now()
	d.RouteLog(0, "svc", &pb.LogEntry{
		Time:      timestamppb.New(ts),
		Level:     pb.Level_ERROR,
		Type:      pb.EntryType_STANDARD,
		Component: "svc/core",
		Message:   "db timeout",
		Fields: []*pb.Field{
			{Key: "attempt", Value: "1"},
			{Key: "peer", Value: "db-primary"},
		},
		Source: &pb.SourceLocation{File: "db.go", Line: 41, Func: "Query"},
	})

	// allow periodic flush
	time.Sleep(150 * time.Millisecond)

	d.ingestor.Stop() // force final flush

	if err := d.ingestor.EndRun(store.RunMeta{
		RunID:       runID,
		ProcessName: "svc",
		EndedAt:     time.Now(),
		Status:      "stopped",
	}); err != nil {
		t.Fatalf("end run: %v", err)
	}

	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ?`, runID, "svc").Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 canonical event, got %d", count)
	}

	var level, component, msg, sourceFile, dedupKey string
	if err := db.QueryRowContext(ctx, `
		SELECT level, component, message, source_file, dedup_key
		FROM log_events
		WHERE run_id = ? AND process_name = ?
	`, runID, "svc").Scan(&level, &component, &msg, &sourceFile, &dedupKey); err != nil {
		t.Fatalf("query canonical row: %v", err)
	}

	if level != "error" || component != "svc/core" || msg != "db timeout" || sourceFile != "db.go" || dedupKey != "db timeout|db.go" {
		t.Fatalf("unexpected canonical row: level=%q component=%q msg=%q source=%q dedup=%q", level, component, msg, sourceFile, dedupKey)
	}

	var dedupCount int64
	if err := db.QueryRowContext(ctx, `
		SELECT count FROM log_dedup
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
	`, runID, "svc", "db timeout|db.go").Scan(&dedupCount); err != nil {
		t.Fatalf("query dedup row: %v", err)
	}
	if dedupCount != 1 {
		t.Fatalf("expected dedup count 1, got %d", dedupCount)
	}
}
