package query

import (
	"testing"
	"time"
)

func TestQueryContract_DefaultRunResolutionAndErrors(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	_ = seedQueryTestData(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	// run_id omitted -> resolve latest run for process
	overview, err := svc.StatusOverview(StatusOverviewRequest{ProcessName: "svc"})
	if err != nil {
		t.Fatalf("status overview without run_id: %v", err)
	}
	if overview.RunID == "" {
		t.Fatalf("expected resolved run id")
	}

	// unknown process should fail resolution
	if _, err := svc.StatusOverview(StatusOverviewRequest{ProcessName: "missing"}); err == nil {
		t.Fatalf("expected error for missing process run")
	}
}

func TestQueryContract_DefaultFiltersAndLimits(t *testing.T) {
	dbPath := t.TempDir() + "/agent_store.duckdb"
	runID := seedQueryTestData(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	// RecentIssues defaults to level_min=warn when empty.
	issues, err := svc.RecentIssues(RecentIssuesRequest{ProcessName: "svc", RunID: runID})
	if err != nil {
		t.Fatalf("recent issues defaults: %v", err)
	}
	for _, it := range issues.Issues {
		if it.Level == "info" || it.Level == "debug" {
			t.Fatalf("expected warn/error only with default level filter, got level=%s", it.Level)
		}
	}

	// KeywordSearch limit must constrain result size.
	search, err := svc.KeywordSearch(KeywordSearchRequest{ProcessName: "svc", RunID: runID, Query: "db", Limit: 1})
	if err != nil {
		t.Fatalf("keyword search limit: %v", err)
	}
	if len(search.Events) != 1 {
		t.Fatalf("expected limited result size 1, got %d", len(search.Events))
	}

	// TimeWindowSummary defaults since when zero.
	tw, err := svc.TimeWindowSummary(TimeWindowSummaryRequest{ProcessName: "svc", RunID: runID, Since: time.Time{}})
	if err != nil {
		t.Fatalf("time window default since: %v", err)
	}
	if tw.Since.IsZero() {
		t.Fatalf("expected non-zero default since")
	}
}
