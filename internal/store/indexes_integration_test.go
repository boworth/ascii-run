package store

import (
	"context"
	"testing"
)

func TestDuckDBExpectedIndexesExist(t *testing.T) {
	sink, err := NewDuckDBSink(DuckDBConfig{Path: t.TempDir() + "/agent_store.duckdb"})
	if err != nil {
		t.Fatalf("new duckdb sink: %v", err)
	}
	defer sink.Close()

	rows, err := sink.db.QueryContext(context.Background(), `
		SELECT index_name
		FROM duckdb_indexes()
		WHERE schema_name = 'main'
	`)
	if err != nil {
		t.Fatalf("query duckdb_indexes: %v", err)
	}
	defer rows.Close()

	found := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		found[name] = true
	}

	expected := []string{
		"idx_runs_process_started",
		"idx_events_run_process_time",
		"idx_events_run_process_component_level",
		"idx_events_run_process_source",
		"idx_events_run_process_dedup_time",
		"idx_dedup_run_process_component_level",
		"idx_dedup_run_process_source",
	}

	for _, name := range expected {
		if !found[name] {
			t.Fatalf("expected index %q to exist, found=%v", name, found)
		}
	}
}
