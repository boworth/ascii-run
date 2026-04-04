package query

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/bo/ascii/internal/store"
)

type seededRuns struct {
	OldRunID string
	NewRunID string
	Anchor   time.Time
}

func seedQueryV1Data(t *testing.T, dbPath string) seededRuns {
	t.Helper()

	sink, err := store.NewDuckDBSink(store.DuckDBConfig{Path: dbPath})
	if err != nil {
		t.Fatalf("new sink: %v", err)
	}
	defer sink.Close()

	base := time.Now().Add(-30 * time.Minute)
	oldRunID := "run-old"
	newRunID := "run-new"
	anchor := base.Add(25 * time.Minute)

	if err := sink.BeginRun(context.Background(), store.RunMeta{
		RunID:       oldRunID,
		ProcessName: "svc",
		StartedAt:   base,
		Status:      "stopped",
		GitCommit:   "old1234",
		GitBranch:   "main",
		GitDirty:    false,
	}); err != nil {
		t.Fatalf("begin old run: %v", err)
	}

	oldEvents := []store.CanonicalEvent{
		mkEvent(1, oldRunID, "svc", base.Add(1*time.Minute), "warn", "standard", "db", "shared issue", "db.go", 10, "Query", `{"v":"1"}`),
		mkEvent(2, oldRunID, "svc", base.Add(2*time.Minute), "error", "standard", "db", "resolved issue", "db.go", 11, "Query", `{"v":"old"}`),
		mkEvent(3, oldRunID, "svc", base.Add(3*time.Minute), "info", "standard", "db", "stable issue", "db.go", 12, "Query", `{"same":"1"}`),
		mkEvent(4, oldRunID, "svc", base.Add(4*time.Minute), "debug", "profile", "prof", "FetchOrderBook", "profile.go", 1, "Profile", `{"count":"10","total_ns":"1000","min_ns":"80","max_ns":"200","mem_samples":"2","avg_alloc_bytes":"64","avg_allocs":"3"}`),
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: oldEvents, DedupUpserts: buildDedup(oldEvents)}); err != nil {
		t.Fatalf("flush old events: %v", err)
	}

	if err := sink.BeginRun(context.Background(), store.RunMeta{
		RunID:       newRunID,
		ProcessName: "svc",
		StartedAt:   base.Add(10 * time.Minute),
		Status:      "running",
		GitCommit:   "new5678",
		GitBranch:   "main",
		GitDirty:    true,
	}); err != nil {
		t.Fatalf("begin new run: %v", err)
	}

	eid := int64(100)
	newEvents := []store.CanonicalEvent{
		mkEvent(eid+1, newRunID, "svc", base.Add(11*time.Minute), "warn", "standard", "db", "shared issue", "db.go", 10, "Query", `{"v":"2"}`),
		mkEvent(eid+2, newRunID, "svc", base.Add(12*time.Minute), "warn", "standard", "db", "shared issue", "db.go", 10, "Query", `{"v":"3"}`),
		mkEvent(eid+3, newRunID, "svc", base.Add(13*time.Minute), "warn", "standard", "db", "shared issue", "db.go", 10, "Query", `{"v":"4"}`),
		mkEvent(eid+4, newRunID, "svc", base.Add(14*time.Minute), "error", "standard", "db", "new issue", "db.go", 20, "Insert", `{"n":"1"}`),
		mkEvent(eid+5, newRunID, "svc", base.Add(15*time.Minute), "error", "standard", "db", "new issue", "db.go", 20, "Insert", `{"n":"2"}`),
		mkEvent(eid+6, newRunID, "svc", base.Add(16*time.Minute), "info", "standard", "db", "stable issue", "db.go", 12, "Query", `{"same":"1"}`),
		mkEvent(eid+7, newRunID, "svc", base.Add(17*time.Minute), "info", "ascii", "risk", "position summary", "risk.go", 5, "Render", `{"table":"a"}`),
		mkEvent(eid+8, newRunID, "svc", base.Add(18*time.Minute), "info", "ascii", "risk", "position summary", "risk.go", 5, "Render", `{"table":"b"}`),
		mkEvent(eid+9, newRunID, "svc", base.Add(19*time.Minute), "error", "standard", "db", "100%_failure", "db.go", 44, "Escaped", `{"needle":"%_"}`),
		mkEvent(eid+10, newRunID, "svc", anchor.Add(-8*time.Minute), "warn", "standard", "db", "window drift", "db.go", 55, "Window", `{"phase":"baseline"}`),
		mkEvent(eid+11, newRunID, "svc", anchor.Add(-4*time.Minute), "warn", "standard", "db", "window drift", "db.go", 55, "Window", `{"phase":"current"}`),
		mkEvent(eid+12, newRunID, "svc", anchor.Add(-3*time.Minute), "warn", "standard", "db", "window drift", "db.go", 55, "Window", `{"phase":"current"}`),
		mkEvent(eid+13, newRunID, "svc", anchor.Add(-2*time.Minute), "warn", "standard", "db", "window drift", "db.go", 55, "Window", `{"phase":"current"}`),
		mkEvent(eid+14, newRunID, "svc", anchor.Add(-7*time.Minute), "info", "standard", "db", "window stable", "db.go", 56, "Window", `{"same":"1"}`),
		mkEvent(eid+15, newRunID, "svc", anchor.Add(-1*time.Minute), "info", "standard", "db", "window stable", "db.go", 56, "Window", `{"same":"1"}`),
		mkEvent(eid+16, newRunID, "svc", base.Add(21*time.Minute), "debug", "profile", "prof", "FetchOrderBook", "profile.go", 1, "Profile", `{"count":"10","total_ns":"3000","min_ns":"120","max_ns":"500","mem_samples":"2","avg_alloc_bytes":"128","avg_allocs":"5"}`),
		mkEvent(eid+17, newRunID, "svc", base.Add(22*time.Minute), "debug", "profile", "prof", "ComputeMomentum", "profile.go", 2, "Profile", `{"count":"20","total_ns":"2000","min_ns":"20","max_ns":"180","mem_samples":"4","avg_alloc_bytes":"32","avg_allocs":"2"}`),
	}
	if err := sink.Flush(context.Background(), store.Batch{Events: newEvents, DedupUpserts: buildDedup(newEvents)}); err != nil {
		t.Fatalf("flush new events: %v", err)
	}

	return seededRuns{OldRunID: oldRunID, NewRunID: newRunID, Anchor: anchor}
}

func mkEvent(id int64, runID, process string, ts time.Time, level, entryType, component, msg, file string, line int, fn, fields string) store.CanonicalEvent {
	return store.CanonicalEvent{
		EventID:     id,
		RunID:       runID,
		ProcessName: process,
		ProcessPID:  123,
		EventTime:   ts,
		IngestedAt:  ts,
		Level:       level,
		EntryType:   entryType,
		Component:   component,
		Message:     msg,
		SourceFile:  file,
		SourceLine:  line,
		SourceFunc:  fn,
		FieldsJSON:  fields,
		DedupKey:    fmt.Sprintf("%s|%s", msg, file),
	}
}

func buildDedup(events []store.CanonicalEvent) []store.DedupAggregate {
	type agg struct {
		row store.DedupAggregate
	}
	m := map[string]*agg{}
	for _, ev := range events {
		key := ev.RunID + "|" + ev.ProcessName + "|" + ev.DedupKey
		a := m[key]
		if a == nil {
			m[key] = &agg{row: store.DedupAggregate{
				RunID:            ev.RunID,
				ProcessName:      ev.ProcessName,
				DedupKey:         ev.DedupKey,
				Message:          ev.Message,
				SourceFile:       ev.SourceFile,
				SourceFunc:       ev.SourceFunc,
				Level:            ev.Level,
				Component:        ev.Component,
				Count:            1,
				FirstSeen:        ev.EventTime,
				LastSeen:         ev.EventTime,
				SampleFieldsJSON: ev.FieldsJSON,
			}}
			continue
		}
		a.row.Count++
		if ev.EventTime.Before(a.row.FirstSeen) {
			a.row.FirstSeen = ev.EventTime
		}
		if ev.EventTime.After(a.row.LastSeen) {
			a.row.LastSeen = ev.EventTime
			a.row.SampleFieldsJSON = ev.FieldsJSON
		}
	}
	out := make([]store.DedupAggregate, 0, len(m))
	for _, a := range m {
		out = append(out, a.row)
	}
	return out
}

func TestQueryContract_LogsAggregatedInspectAround(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	seed := seedQueryV1Data(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	agg, err := svc.LogsAggregated(LogsAggregatedRequest{ProcessName: "svc", RunID: seed.NewRunID, Limit: 50})
	if err != nil {
		t.Fatalf("logs aggregated: %v", err)
	}
	if agg.Summary.TotalEvents == 0 {
		t.Fatalf("expected aggregated events")
	}
	if len(agg.ASCII) == 0 || agg.ASCII[0].Count < 2 {
		t.Fatalf("expected ascii aggregate rows, got %+v", agg.ASCII)
	}

	ins, err := svc.LogsInspect(LogsInspectRequest{ProcessName: "svc", RunID: seed.NewRunID, DedupKey: "new issue|db.go", Limit: 10})
	if err != nil {
		t.Fatalf("logs inspect: %v", err)
	}
	if ins.Aggregate.Count != 2 || len(ins.Events) != 2 {
		t.Fatalf("unexpected inspect result: %+v", ins)
	}
	if ins.Aggregate.SourceFile == "" || ins.Aggregate.SourceFile[0] != '/' {
		t.Fatalf("expected absolute source file path in inspect aggregate, got %q", ins.Aggregate.SourceFile)
	}

	around, err := svc.LogsAround(LogsAroundRequest{ProcessName: "svc", RunID: seed.NewRunID, DedupKey: "new issue|db.go", WindowSeconds: 5})
	if err != nil {
		t.Fatalf("logs around: %v", err)
	}
	if around.Anchor.DedupKey != "new issue|db.go" || len(around.Events) == 0 {
		t.Fatalf("unexpected around result: %+v", around)
	}

	filtered, err := svc.LogsAggregated(LogsAggregatedRequest{ProcessName: "svc", RunID: seed.NewRunID, Levels: []string{"error"}, Search: "%_", Limit: 50})
	if err != nil {
		t.Fatalf("logs aggregated filtered: %v", err)
	}
	found := false
	for _, g := range filtered.Groups {
		if g.DedupKey == "100%_failure|db.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected escaped wildcard search to match literal key")
	}
}

func TestQueryContract_DiffRunsAndWindows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	seed := seedQueryV1Data(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	diffRuns, err := svc.DiffRuns(DiffRunsRequest{ProcessName: "svc", Component: "db", CurrentRunID: seed.NewRunID, BaselineRunID: seed.OldRunID})
	if err != nil {
		t.Fatalf("diff runs: %v", err)
	}
	if len(diffRuns.NewGroups) == 0 || len(diffRuns.Resolved) == 0 || len(diffRuns.Changed) == 0 {
		t.Fatalf("expected new/resolved/changed groups, got %+v", diffRuns)
	}
	if diffRuns.CurrentRun.GitCommit == "" || diffRuns.BaselineRun.GitCommit == "" {
		t.Fatalf("expected git context in diff runs")
	}

	diffWin, err := svc.DiffWindows(DiffWindowsRequest{ProcessName: "svc", RunID: seed.NewRunID, Component: "db", Window: 5 * time.Minute, Anchor: seed.Anchor})
	if err != nil {
		t.Fatalf("diff windows: %v", err)
	}
	if len(diffWin.Changed) == 0 {
		t.Fatalf("expected changed groups in diff windows")
	}
}

func TestQueryContract_ProfileAndStatus(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent_store.duckdb")
	seed := seedQueryV1Data(t, dbPath)

	svc, err := NewDuckDBService(dbPath)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	defer svc.Close()

	stats, err := svc.ProfileStats(ProfileStatsRequest{ProcessName: "svc", RunID: seed.NewRunID, SortBy: "total_ns", Limit: 20})
	if err != nil {
		t.Fatalf("profile stats: %v", err)
	}
	if len(stats.Functions) < 2 {
		t.Fatalf("expected profile functions, got %+v", stats.Functions)
	}

	diff, err := svc.ProfileDiff(ProfileDiffRequest{ProcessName: "svc", CurrentRunID: seed.NewRunID, BaselineRunID: seed.OldRunID, Limit: 20})
	if err != nil {
		t.Fatalf("profile diff: %v", err)
	}
	if len(diff.Functions) == 0 {
		t.Fatalf("expected profile diff functions")
	}

	status, err := svc.StatusOverview(StatusOverviewRequest{ProcessName: "svc", RunID: seed.NewRunID})
	if err != nil {
		t.Fatalf("status overview: %v", err)
	}
	if status.RunID != seed.NewRunID || status.GitCommit == "" {
		t.Fatalf("unexpected status overview: %+v", status)
	}
}
