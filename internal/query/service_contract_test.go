package query

import (
	"context"
	"testing"
	"time"

	"github.com/bo/ascii/internal/store"
)

func seedQueryTestData(t *testing.T, dbPath string) string {
	t.Helper()
	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new sink: %v", err)
	}
	defer sink.Close()

	runID := "run-q1"
	if err := sink.BeginRun(context.Background(), store.RunMeta{RunID: runID, ProcessName: "svc", StartedAt: time.Now(), Status: "running"}); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	t0 := time.Now().Add(-10 * time.Second)
	events := []store.CanonicalEvent{
		{EventID: 1, RunID: runID, ProcessName: "svc", ProcessPID: 123, EventTime: t0.Add(1 * time.Second), IngestedAt: t0.Add(1 * time.Second), Level: "info", EntryType: "standard", Component: "core", Message: "boot ok", SourceFile: "main.go", SourceLine: 10, SourceFunc: "boot", FieldsJSON: `{"phase":"init"}`, DedupKey: "boot ok|main.go"},
		{EventID: 2, RunID: runID, ProcessName: "svc", ProcessPID: 123, EventTime: t0.Add(2 * time.Second), IngestedAt: t0.Add(2 * time.Second), Level: "warn", EntryType: "standard", Component: "db", Message: "slow query", SourceFile: "db.go", SourceLine: 21, SourceFunc: "Query", FieldsJSON: `{"ms":"420"}`, DedupKey: "slow query|db.go"},
		{EventID: 3, RunID: runID, ProcessName: "svc", ProcessPID: 123, EventTime: t0.Add(3 * time.Second), IngestedAt: t0.Add(3 * time.Second), Level: "error", EntryType: "standard", Component: "db", Message: "db timeout", SourceFile: "db.go", SourceLine: 22, SourceFunc: "Query", FieldsJSON: `{"attempt":"1"}`, DedupKey: "db timeout|db.go"},
		{EventID: 4, RunID: runID, ProcessName: "svc", ProcessPID: 123, EventTime: t0.Add(4 * time.Second), IngestedAt: t0.Add(4 * time.Second), Level: "error", EntryType: "standard", Component: "db", Message: "db timeout", SourceFile: "db.go", SourceLine: 22, SourceFunc: "Query", FieldsJSON: `{"attempt":"2"}`, DedupKey: "db timeout|db.go"},
		{EventID: 5, RunID: runID, ProcessName: "svc", ProcessPID: 123, EventTime: t0.Add(5 * time.Second), IngestedAt: t0.Add(5 * time.Second), Level: "warn", EntryType: "standard", Component: "cache", Message: "cache miss", SourceFile: "cache.go", SourceLine: 11, SourceFunc: "Get", FieldsJSON: `{"key":"u:1"}`, DedupKey: "cache miss|cache.go"},
	}
	dedup := []store.DedupAggregate{
		{RunID: runID, ProcessName: "svc", DedupKey: "boot ok|main.go", Message: "boot ok", SourceFile: "main.go", SourceFunc: "boot", Level: "info", Component: "core", Count: 1, FirstSeen: events[0].EventTime, LastSeen: events[0].EventTime, SampleFieldsJSON: events[0].FieldsJSON},
		{RunID: runID, ProcessName: "svc", DedupKey: "slow query|db.go", Message: "slow query", SourceFile: "db.go", SourceFunc: "Query", Level: "warn", Component: "db", Count: 1, FirstSeen: events[1].EventTime, LastSeen: events[1].EventTime, SampleFieldsJSON: events[1].FieldsJSON},
		{RunID: runID, ProcessName: "svc", DedupKey: "db timeout|db.go", Message: "db timeout", SourceFile: "db.go", SourceFunc: "Query", Level: "error", Component: "db", Count: 2, FirstSeen: events[2].EventTime, LastSeen: events[3].EventTime, SampleFieldsJSON: events[3].FieldsJSON},
		{RunID: runID, ProcessName: "svc", DedupKey: "cache miss|cache.go", Message: "cache miss", SourceFile: "cache.go", SourceFunc: "Get", Level: "warn", Component: "cache", Count: 1, FirstSeen: events[4].EventTime, LastSeen: events[4].EventTime, SampleFieldsJSON: events[4].FieldsJSON},
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: events, DedupUpserts: dedup}); err != nil {
		t.Fatalf("flush seed: %v", err)
	}
	return runID
}

func TestQueryContract_StatusOverview(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	runID := seedQueryTestData(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	res, err := svc.StatusOverview(StatusOverviewRequest{ProcessName: "svc", RunID: runID})
	if err != nil {
		t.Fatalf("status overview: %v", err)
	}
	if res.TotalEvents != 5 || res.ErrorCount != 2 || res.WarnCount != 2 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if len(res.TopComponents) == 0 || res.TopComponents[0].Component != "db" {
		t.Fatalf("expected db top component, got %+v", res.TopComponents)
	}
	if len(res.TopDedupKeys) == 0 || res.TopDedupKeys[0].DedupKey != "db timeout|db.go" {
		t.Fatalf("expected top dedup key db timeout|db.go, got %+v", res.TopDedupKeys)
	}
}

func TestQueryContract_RecentInspectAndSearch(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	runID := seedQueryTestData(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	issues, err := svc.RecentIssues(RecentIssuesRequest{ProcessName: "svc", RunID: runID, LevelMin: "warn", Limit: 10})
	if err != nil {
		t.Fatalf("recent issues: %v", err)
	}
	if len(issues.Issues) < 3 {
		t.Fatalf("expected >=3 issues, got %d", len(issues.Issues))
	}
	if issues.Issues[0].DedupKey != "cache miss|cache.go" {
		t.Fatalf("expected newest issue first, got %s", issues.Issues[0].DedupKey)
	}

	ins, err := svc.InspectDedupKey(InspectDedupKeyRequest{ProcessName: "svc", RunID: runID, DedupKey: "db timeout|db.go", LimitEvents: 10})
	if err != nil {
		t.Fatalf("inspect key: %v", err)
	}
	if ins.Aggregate.Count != 2 || len(ins.Events) != 2 {
		t.Fatalf("unexpected inspect result: %+v", ins)
	}

	search, err := svc.KeywordSearch(KeywordSearchRequest{ProcessName: "svc", RunID: runID, Query: "timeout", Limit: 10})
	if err != nil {
		t.Fatalf("keyword search: %v", err)
	}
	if len(search.Events) != 2 {
		t.Fatalf("expected 2 timeout events, got %d", len(search.Events))
	}
}

func TestQueryContract_SourceAndWindowSummary(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	runID := seedQueryTestData(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	hs, err := svc.SourceHotspots(SourceHotspotsRequest{ProcessName: "svc", RunID: runID, LevelMin: "warn", Limit: 5})
	if err != nil {
		t.Fatalf("source hotspots: %v", err)
	}
	if len(hs.Rows) == 0 || hs.Rows[0].SourceFile != "db.go" {
		t.Fatalf("expected db.go hotspot first, got %+v", hs.Rows)
	}

	since := time.Now().Add(-30 * time.Second)
	tw, err := svc.TimeWindowSummary(TimeWindowSummaryRequest{ProcessName: "svc", RunID: runID, Since: since})
	if err != nil {
		t.Fatalf("time window summary: %v", err)
	}
	if tw.LevelCounts["error"] != 2 || tw.LevelCounts["warn"] != 2 || tw.LevelCounts["info"] != 1 {
		t.Fatalf("unexpected level counts: %+v", tw.LevelCounts)
	}
	if len(tw.TopKeys) == 0 || tw.TopKeys[0].DedupKey != "db timeout|db.go" {
		t.Fatalf("unexpected top keys: %+v", tw.TopKeys)
	}
}
