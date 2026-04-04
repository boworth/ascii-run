package query

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bo/ascii/internal/store"
)

func TestQueryContract_DefaultRunResolutionAndMissingProcess(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	seed := seedQueryV1Data(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	agg, err := svc.LogsAggregated(LogsAggregatedRequest{ProcessName: "svc"})
	if err != nil {
		t.Fatalf("logs aggregated default run: %v", err)
	}
	if agg.RunID != seed.NewRunID {
		t.Fatalf("expected latest run id %q, got %q", seed.NewRunID, agg.RunID)
	}

	if _, err := svc.StatusOverview(StatusOverviewRequest{ProcessName: "missing"}); err == nil {
		t.Fatalf("expected missing process error")
	}
}

func TestQueryContract_InspectCapAndMissingKeys(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new sink: %v", err)
	}
	defer sink.Close()

	runID := "run-cap"
	now := time.Now()
	if err := sink.BeginRun(context.Background(), store.RunMeta{RunID: runID, ProcessName: "svc", StartedAt: now, Status: "running"}); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	var events []store.CanonicalEvent
	for i := 0; i < 25; i++ {
		ts := now.Add(time.Duration(i) * time.Millisecond)
		events = append(events, mkEvent(int64(i+1), runID, "svc", ts, "error", "standard", "db", "cap issue", "db.go", 10, "Cap", `{"i":"1"}`))
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: events, DedupUpserts: buildDedup(events)}); err != nil {
		t.Fatalf("flush: %v", err)
	}

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	ins, err := svc.LogsInspect(LogsInspectRequest{ProcessName: "svc", RunID: runID, DedupKey: "cap issue|db.go", Limit: 999})
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if len(ins.Events) != 20 {
		t.Fatalf("expected hard cap 20 events, got %d", len(ins.Events))
	}

	if _, err := svc.LogsInspect(LogsInspectRequest{ProcessName: "svc", RunID: runID, DedupKey: "missing|db.go"}); err == nil {
		t.Fatalf("expected missing dedup key error")
	}
	if _, err := svc.LogsAround(LogsAroundRequest{ProcessName: "svc", RunID: runID, DedupKey: "missing|db.go"}); err == nil {
		t.Fatalf("expected missing around key error")
	}
}

func TestQueryContract_DiffEdgeCases(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new sink: %v", err)
	}
	defer sink.Close()

	now := time.Now()

	if err := sink.BeginRun(context.Background(), store.RunMeta{RunID: "run-a", ProcessName: "svc", StartedAt: now.Add(-2 * time.Minute), Status: "stopped"}); err != nil {
		t.Fatalf("begin run-a: %v", err)
	}
	eventsA := []store.CanonicalEvent{
		mkEvent(1, "run-a", "svc", now.Add(-110*time.Second), "error", "standard", "db", "only a", "db.go", 1, "A", `{"a":"1"}`),
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: eventsA, DedupUpserts: buildDedup(eventsA)}); err != nil {
		t.Fatalf("flush run-a: %v", err)
	}

	if err := sink.BeginRun(context.Background(), store.RunMeta{RunID: "run-b", ProcessName: "svc", StartedAt: now.Add(-1 * time.Minute), Status: "running"}); err != nil {
		t.Fatalf("begin run-b: %v", err)
	}
	eventsB := []store.CanonicalEvent{
		mkEvent(2, "run-b", "svc", now.Add(-50*time.Second), "error", "standard", "db", "only b", "db.go", 2, "B", `{"b":"1"}`),
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: eventsB, DedupUpserts: buildDedup(eventsB)}); err != nil {
		t.Fatalf("flush run-b: %v", err)
	}

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	noOverlap, err := svc.DiffRuns(DiffRunsRequest{ProcessName: "svc", Component: "db", CurrentRunID: "run-b", BaselineRunID: "run-a"})
	if err != nil {
		t.Fatalf("diff runs no overlap: %v", err)
	}
	if len(noOverlap.NewGroups) == 0 || len(noOverlap.Resolved) == 0 {
		t.Fatalf("expected new and resolved groups for no-overlap diff")
	}

	identical, err := svc.DiffRuns(DiffRunsRequest{ProcessName: "svc", Component: "db", CurrentRunID: "run-b", BaselineRunID: "run-b"})
	if err != nil {
		t.Fatalf("diff runs identical: %v", err)
	}
	if len(identical.NewGroups) != 0 || len(identical.Resolved) != 0 || len(identical.Changed) != 0 {
		t.Fatalf("expected identical diff to have no changes, got %+v", identical)
	}

	if _, err := svc.DiffRuns(DiffRunsRequest{ProcessName: "svc", CurrentRunID: "run-b", BaselineRunID: "run-a"}); err == nil {
		t.Fatalf("expected component-required error")
	}
}
