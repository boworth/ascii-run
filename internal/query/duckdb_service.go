package query

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/marcboeker/go-duckdb"
)

type DuckDBService struct {
	db *sql.DB
}

func NewDuckDBService(dbPath string) (*DuckDBService, error) {
	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &DuckDBService{db: db}, nil
}

func (s *DuckDBService) Close() error { return s.db.Close() }

func (s *DuckDBService) StatusOverview(req StatusOverviewRequest) (StatusOverviewResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return StatusOverviewResult{}, err
	}
	res := StatusOverviewResult{ProcessName: req.ProcessName, RunID: runID, GeneratedAt: time.Now()}

	if err := s.db.QueryRow(`SELECT status FROM runs WHERE run_id = ?`, runID).Scan(&res.RunStatus); err != nil {
		return StatusOverviewResult{}, fmt.Errorf("run %s not found: %w", runID, err)
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ?`, runID, req.ProcessName).Scan(&res.TotalEvents)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ? AND level = 'error'`, runID, req.ProcessName).Scan(&res.ErrorCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ? AND level = 'warn'`, runID, req.ProcessName).Scan(&res.WarnCount)
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(event_time), TIMESTAMP '1970-01-01') FROM log_events WHERE run_id = ? AND process_name = ?`, runID, req.ProcessName).Scan(&res.LastEventAt)

	rows, err := s.db.Query(`
		SELECT component, COUNT(*) c
		FROM log_events
		WHERE run_id = ? AND process_name = ?
		GROUP BY component
		ORDER BY c DESC, component ASC
		LIMIT 5
	`, runID, req.ProcessName)
	if err != nil {
		return StatusOverviewResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var cc ComponentCount
		if err := rows.Scan(&cc.Component, &cc.Count); err != nil {
			return StatusOverviewResult{}, err
		}
		res.TopComponents = append(res.TopComponents, cc)
	}
	if err := rows.Err(); err != nil {
		return StatusOverviewResult{}, err
	}

	rows2, err := s.db.Query(`
		SELECT dedup_key, count
		FROM log_dedup
		WHERE run_id = ? AND process_name = ?
		ORDER BY count DESC, dedup_key ASC
		LIMIT 5
	`, runID, req.ProcessName)
	if err != nil {
		return StatusOverviewResult{}, err
	}
	defer rows2.Close()
	for rows2.Next() {
		var dk DedupCount
		if err := rows2.Scan(&dk.DedupKey, &dk.Count); err != nil {
			return StatusOverviewResult{}, err
		}
		res.TopDedupKeys = append(res.TopDedupKeys, dk)
	}
	if err := rows2.Err(); err != nil {
		return StatusOverviewResult{}, err
	}

	return res, nil
}

func (s *DuckDBService) RecentIssues(req RecentIssuesRequest) (RecentIssuesResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return RecentIssuesResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = 20
	}
	if req.LevelMin == "" {
		req.LevelMin = "warn"
	}
	rows, err := s.db.Query(`
		SELECT dedup_key, message, source_file, source_func, level, component, count, first_seen, last_seen, COALESCE(sample_fields_json, '{}')
		FROM log_dedup
		WHERE run_id = ? AND process_name = ?
		AND (CASE level WHEN 'debug' THEN 0 WHEN 'info' THEN 1 WHEN 'warn' THEN 2 WHEN 'error' THEN 3 ELSE -1 END) >=
		    (CASE ? WHEN 'debug' THEN 0 WHEN 'info' THEN 1 WHEN 'warn' THEN 2 WHEN 'error' THEN 3 ELSE 2 END)
		ORDER BY last_seen DESC, count DESC, dedup_key ASC
		LIMIT ?
	`, runID, req.ProcessName, strings.ToLower(req.LevelMin), req.Limit)
	if err != nil {
		return RecentIssuesResult{}, err
	}
	defer rows.Close()

	res := RecentIssuesResult{ProcessName: req.ProcessName, RunID: runID}
	for rows.Next() {
		var d DedupIssue
		if err := rows.Scan(&d.DedupKey, &d.Message, &d.SourceFile, &d.SourceFunc, &d.Level, &d.Component, &d.Count, &d.FirstSeen, &d.LastSeen, &d.SampleFieldsJSON); err != nil {
			return RecentIssuesResult{}, err
		}
		res.Issues = append(res.Issues, d)
	}
	if err := rows.Err(); err != nil {
		return RecentIssuesResult{}, err
	}
	return res, nil
}

func (s *DuckDBService) InspectDedupKey(req InspectDedupKeyRequest) (InspectDedupKeyResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return InspectDedupKeyResult{}, err
	}
	if req.LimitEvents <= 0 {
		req.LimitEvents = 50
	}
	res := InspectDedupKeyResult{ProcessName: req.ProcessName, RunID: runID}
	if err := s.db.QueryRow(`
		SELECT dedup_key, message, source_file, source_func, level, component, count, first_seen, last_seen, COALESCE(sample_fields_json, '{}')
		FROM log_dedup
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
	`, runID, req.ProcessName, req.DedupKey).Scan(
		&res.Aggregate.DedupKey, &res.Aggregate.Message, &res.Aggregate.SourceFile, &res.Aggregate.SourceFunc,
		&res.Aggregate.Level, &res.Aggregate.Component, &res.Aggregate.Count, &res.Aggregate.FirstSeen,
		&res.Aggregate.LastSeen, &res.Aggregate.SampleFieldsJSON,
	); err != nil {
		return InspectDedupKeyResult{}, err
	}

	rows, err := s.db.Query(`
		SELECT event_id, event_time, ingested_at, level, entry_type, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}'), dedup_key, process_name, process_pid, run_id
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, req.ProcessName, req.DedupKey, req.LimitEvents)
	if err != nil {
		return InspectDedupKeyResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var ev EventRow
		if err := rows.Scan(&ev.EventID, &ev.EventTime, &ev.IngestedAt, &ev.Level, &ev.EntryType, &ev.Component, &ev.Message, &ev.SourceFile, &ev.SourceLine, &ev.SourceFunc, &ev.FieldsJSON, &ev.DedupKey, &ev.ProcessName, &ev.ProcessPID, &ev.RunID); err != nil {
			return InspectDedupKeyResult{}, err
		}
		res.Events = append(res.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return InspectDedupKeyResult{}, err
	}
	return res, nil
}

func (s *DuckDBService) KeywordSearch(req KeywordSearchRequest) (KeywordSearchResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return KeywordSearchResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = 50
	}
	escaped := strings.ToLower(req.Query)
	escaped = strings.ReplaceAll(escaped, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	needle := "%" + escaped + "%"
	rows, err := s.db.Query(`
		SELECT event_id, event_time, ingested_at, level, entry_type, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}'), dedup_key, process_name, process_pid, run_id
		FROM log_events
		WHERE run_id = ? AND process_name = ?
		  AND (
			LOWER(message) LIKE ? ESCAPE '\' OR LOWER(component) LIKE ? ESCAPE '\' OR LOWER(source_file) LIKE ? ESCAPE '\' OR LOWER(source_func) LIKE ? ESCAPE '\' OR LOWER(COALESCE(fields_json, '{}')) LIKE ? ESCAPE '\'
		  )
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, req.ProcessName, needle, needle, needle, needle, needle, req.Limit)
	if err != nil {
		return KeywordSearchResult{}, err
	}
	defer rows.Close()
	res := KeywordSearchResult{ProcessName: req.ProcessName, RunID: runID}
	for rows.Next() {
		var ev EventRow
		if err := rows.Scan(&ev.EventID, &ev.EventTime, &ev.IngestedAt, &ev.Level, &ev.EntryType, &ev.Component, &ev.Message, &ev.SourceFile, &ev.SourceLine, &ev.SourceFunc, &ev.FieldsJSON, &ev.DedupKey, &ev.ProcessName, &ev.ProcessPID, &ev.RunID); err != nil {
			return KeywordSearchResult{}, err
		}
		res.Events = append(res.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return KeywordSearchResult{}, err
	}
	return res, nil
}

func (s *DuckDBService) SourceHotspots(req SourceHotspotsRequest) (SourceHotspotsResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return SourceHotspotsResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = 20
	}
	if req.LevelMin == "" {
		req.LevelMin = "debug"
	}
	rows, err := s.db.Query(`
		SELECT source_file, source_func, COUNT(*)
		FROM log_events
		WHERE run_id = ? AND process_name = ?
		AND (CASE level WHEN 'debug' THEN 0 WHEN 'info' THEN 1 WHEN 'warn' THEN 2 WHEN 'error' THEN 3 ELSE -1 END) >=
		    (CASE ? WHEN 'debug' THEN 0 WHEN 'info' THEN 1 WHEN 'warn' THEN 2 WHEN 'error' THEN 3 ELSE 0 END)
		GROUP BY source_file, source_func
		ORDER BY COUNT(*) DESC, source_file ASC, source_func ASC
		LIMIT ?
	`, runID, req.ProcessName, strings.ToLower(req.LevelMin), req.Limit)
	if err != nil {
		return SourceHotspotsResult{}, err
	}
	defer rows.Close()
	res := SourceHotspotsResult{ProcessName: req.ProcessName, RunID: runID}
	for rows.Next() {
		var sc SourceCount
		if err := rows.Scan(&sc.SourceFile, &sc.SourceFunc, &sc.Count); err != nil {
			return SourceHotspotsResult{}, err
		}
		res.Rows = append(res.Rows, sc)
	}
	if err := rows.Err(); err != nil {
		return SourceHotspotsResult{}, err
	}
	return res, nil
}

func (s *DuckDBService) TimeWindowSummary(req TimeWindowSummaryRequest) (TimeWindowSummaryResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return TimeWindowSummaryResult{}, err
	}
	if req.Since.IsZero() {
		req.Since = time.Now().Add(-5 * time.Minute)
	}
	res := TimeWindowSummaryResult{ProcessName: req.ProcessName, RunID: runID, Since: req.Since, LevelCounts: map[string]int64{}}

	rows, err := s.db.Query(`
		SELECT level, COUNT(*)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND event_time >= ?
		GROUP BY level
	`, runID, req.ProcessName, req.Since)
	if err != nil {
		return TimeWindowSummaryResult{}, err
	}
	for rows.Next() {
		var level string
		var c int64
		if err := rows.Scan(&level, &c); err != nil {
			rows.Close()
			return TimeWindowSummaryResult{}, err
		}
		res.LevelCounts[level] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return TimeWindowSummaryResult{}, err
	}

	topRows, err := s.db.Query(`
		SELECT dedup_key, COUNT(*)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND event_time >= ?
		GROUP BY dedup_key
		ORDER BY COUNT(*) DESC, dedup_key ASC
		LIMIT 5
	`, runID, req.ProcessName, req.Since)
	if err != nil {
		return TimeWindowSummaryResult{}, err
	}
	defer topRows.Close()
	for topRows.Next() {
		var d DedupCount
		if err := topRows.Scan(&d.DedupKey, &d.Count); err != nil {
			return TimeWindowSummaryResult{}, err
		}
		res.TopKeys = append(res.TopKeys, d)
	}
	if err := topRows.Err(); err != nil {
		return TimeWindowSummaryResult{}, err
	}

	_ = s.db.QueryRow(`SELECT COALESCE(MAX(event_time), TIMESTAMP '1970-01-01') FROM log_events WHERE run_id = ? AND process_name = ? AND event_time >= ?`, runID, req.ProcessName, req.Since).Scan(&res.LastEventAt)
	return res, nil
}

func (s *DuckDBService) resolveRunID(processName, reqRunID string) (string, error) {
	if reqRunID != "" {
		return reqRunID, nil
	}
	var runID string
	err := s.db.QueryRow(`
		SELECT run_id
		FROM runs
		WHERE process_name = ?
		ORDER BY started_at DESC
		LIMIT 1
	`, processName).Scan(&runID)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", fmt.Errorf("no run found for process %q", processName)
		}
		return "", err
	}
	return runID, nil
}
