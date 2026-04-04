package query

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/bo/ascii/internal/constants"
)

type whereBuilder struct {
	conditions []string
	args       []any
}

func newWhereBuilder(initialArgs ...any) *whereBuilder {
	return &whereBuilder{args: initialArgs}
}

func (w *whereBuilder) add(condition string, args ...any) {
	w.conditions = append(w.conditions, condition)
	w.args = append(w.args, args...)
}

func (w *whereBuilder) sql() string {
	return strings.Join(w.conditions, " AND ")
}

func (s *DuckDBService) LogsAggregated(req LogsAggregatedRequest) (LogsAggregatedResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return LogsAggregatedResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = defaultLogsLimit
	}

	result := LogsAggregatedResult{Process: req.ProcessName, RunID: runID}
	if err := s.loadLogsSummary(&result, req.ProcessName, runID); err != nil {
		return LogsAggregatedResult{}, err
	}
	if err := s.loadASCIIGroups(&result, req.ProcessName, runID, req.Limit); err != nil {
		return LogsAggregatedResult{}, err
	}
	if err := s.loadLogGroups(&result, req, runID); err != nil {
		return LogsAggregatedResult{}, err
	}

	return result, nil
}

func (s *DuckDBService) loadLogsSummary(result *LogsAggregatedResult, processName, runID string) error {
	var firstEvent, lastEvent sql.NullTime
	err := s.db.QueryRow(`
		SELECT
			COUNT(*) AS total_events,
			SUM(CASE WHEN level = '`+constants.LevelError+`' THEN 1 ELSE 0 END) AS errors,
			SUM(CASE WHEN level = '`+constants.LevelWarn+`' THEN 1 ELSE 0 END) AS warns,
			SUM(CASE WHEN level = '`+constants.LevelInfo+`' THEN 1 ELSE 0 END) AS infos,
			MIN(event_time) AS first_event,
			MAX(event_time) AS last_event
		FROM log_events
		WHERE run_id = ? AND process_name = ?
	`, runID, processName).Scan(
		&result.Summary.TotalEvents,
		&result.Summary.Errors,
		&result.Summary.Warns,
		&result.Summary.Infos,
		&firstEvent,
		&lastEvent,
	)
	if err != nil {
		return err
	}

	if firstEvent.Valid {
		result.Summary.FirstEvent = firstEvent.Time
	}
	if lastEvent.Valid {
		result.Summary.LastEvent = lastEvent.Time
		result.Summary.DurationS = int64(lastEvent.Time.Sub(firstEvent.Time).Seconds())
	}

	return nil
}

func (s *DuckDBService) loadASCIIGroups(result *LogsAggregatedResult, processName, runID string, limit int) error {
	rows, err := s.db.Query(`
		SELECT dedup_key, message, component, COUNT(*) AS c, MAX(event_time) AS last_seen
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND entry_type = '`+constants.EntryTypeAscii+`'
		GROUP BY dedup_key, message, component
		ORDER BY last_seen DESC, c DESC, dedup_key ASC
		LIMIT ?
	`, runID, processName, limit)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var row AsciiGroup
		if err := rows.Scan(&row.DedupKey, &row.Message, &row.Component, &row.Count, &row.LastSeen); err != nil {
			return err
		}
		result.ASCII = append(result.ASCII, row)
	}

	return rows.Err()
}

func (s *DuckDBService) loadLogGroups(result *LogsAggregatedResult, req LogsAggregatedRequest, runID string) error {
	where := newWhereBuilder(runID, req.ProcessName)
	where.add("run_id = ?")
	where.add("process_name = ?")
	where.add("entry_type <> '" + constants.EntryTypeAscii + "'")

	if len(req.Levels) > 0 {
		placeholders := make([]string, 0, len(req.Levels))
		for _, level := range req.Levels {
			placeholders = append(placeholders, "?")
			where.args = append(where.args, strings.ToLower(strings.TrimSpace(level)))
		}
		where.add("level IN (" + strings.Join(placeholders, ",") + ")")
	}
	if len(req.Components) > 0 {
		placeholders := make([]string, 0, len(req.Components))
		for _, component := range req.Components {
			placeholders = append(placeholders, "?")
			where.args = append(where.args, component)
		}
		where.add("component IN (" + strings.Join(placeholders, ",") + ")")
	}
	if req.SourceFunc != "" {
		where.add("source_func = ?", req.SourceFunc)
	}
	if !req.Since.IsZero() {
		where.add("event_time >= ?", req.Since)
	}
	if req.Search != "" {
		needle := likeNeedle(req.Search)
		where.add(`(
			LOWER(message) LIKE ? ESCAPE '\' OR
			LOWER(component) LIKE ? ESCAPE '\' OR
			LOWER(source_file) LIKE ? ESCAPE '\' OR
			LOWER(source_func) LIKE ? ESCAPE '\' OR
			LOWER(COALESCE(fields_json, '{}')) LIKE ? ESCAPE '\'
		)`, needle, needle, needle, needle, needle)
	}

	query := `
		SELECT
			dedup_key,
			any_value(message) AS message,
			any_value(level) AS level,
			any_value(component) AS component,
			any_value(source_file) AS source_file,
			MAX(source_line) AS source_line,
			any_value(source_func) AS source_func,
			COUNT(*) AS count,
			MIN(event_time) AS first_seen,
			MAX(event_time) AS last_seen,
			arg_max(COALESCE(fields_json, '{}'), event_time) AS sample_fields
		FROM log_events
		WHERE ` + where.sql() + `
		GROUP BY dedup_key
		ORDER BY count DESC, last_seen DESC, dedup_key ASC
		LIMIT ?
	`
	where.args = append(where.args, req.Limit)

	rows, err := s.db.Query(query, where.args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		group, err := scanLogGroup(rows)
		if err != nil {
			return err
		}
		result.Groups = append(result.Groups, group)
	}

	return rows.Err()
}

func scanLogGroup(rows *sql.Rows) (LogGroup, error) {
	var group LogGroup
	var sampleJSON string
	if err := rows.Scan(
		&group.DedupKey,
		&group.Message,
		&group.Level,
		&group.Component,
		&group.SourceFile,
		&group.SourceLine,
		&group.SourceFunc,
		&group.Count,
		&group.FirstSeen,
		&group.LastSeen,
		&sampleJSON,
	); err != nil {
		return LogGroup{}, err
	}

	group.SourceFile = normalizePath(group.SourceFile)
	group.SampleFields = parseFields(sampleJSON)
	return group, nil
}

func (s *DuckDBService) LogsInspect(req LogsInspectRequest) (LogsInspectResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return LogsInspectResult{}, err
	}
	if req.DedupKey == "" {
		return LogsInspectResult{}, fmt.Errorf("dedup key is required")
	}

	req.Limit = clampInspectLimit(req.Limit)

	result := LogsInspectResult{Process: req.ProcessName, RunID: runID}
	if err := s.loadInspectAggregate(&result, req.ProcessName, runID, req.DedupKey); err != nil {
		return LogsInspectResult{}, err
	}

	events, err := s.queryLogEvents(`
		SELECT event_time, level, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, req.ProcessName, req.DedupKey, req.Limit)
	if err != nil {
		return LogsInspectResult{}, err
	}
	result.Events = events

	return result, nil
}

func clampInspectLimit(limit int) int {
	if limit <= 0 {
		return defaultInspectLimit
	}
	if limit > maxInspectLimit {
		return maxInspectLimit
	}
	return limit
}

func (s *DuckDBService) loadInspectAggregate(result *LogsInspectResult, processName, runID, dedupKey string) error {
	err := s.db.QueryRow(`
		SELECT dedup_key, message, level, component, source_file, source_func, COUNT(*), MIN(event_time), MAX(event_time)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		GROUP BY dedup_key, message, level, component, source_file, source_func
	`, runID, processName, dedupKey).Scan(
		&result.Aggregate.DedupKey,
		&result.Aggregate.Message,
		&result.Aggregate.Level,
		&result.Aggregate.Component,
		&result.Aggregate.SourceFile,
		&result.Aggregate.SourceFunc,
		&result.Aggregate.Count,
		&result.Aggregate.FirstSeen,
		&result.Aggregate.LastSeen,
	)
	if err == nil {
		result.Aggregate.SourceFile = normalizePath(result.Aggregate.SourceFile)
		return nil
	}
	if err == sql.ErrNoRows {
		return fmt.Errorf("dedup key %q not found", dedupKey)
	}
	return err
}

func (s *DuckDBService) LogsAround(req LogsAroundRequest) (LogsAroundResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return LogsAroundResult{}, err
	}
	if req.DedupKey == "" {
		return LogsAroundResult{}, fmt.Errorf("dedup key is required")
	}
	if req.WindowSeconds <= 0 {
		req.WindowSeconds = defaultAroundWindowSec
	}

	result := LogsAroundResult{Process: req.ProcessName, RunID: runID, WindowSeconds: req.WindowSeconds}
	if err := s.loadAroundAnchor(&result, req.ProcessName, runID, req.DedupKey); err != nil {
		return LogsAroundResult{}, err
	}

	windowDuration := time.Duration(req.WindowSeconds) * time.Second
	from := result.Anchor.EventTime.Add(-windowDuration)
	to := result.Anchor.EventTime.Add(windowDuration)

	events, err := s.queryLogEvents(`
		SELECT event_time, level, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND event_time BETWEEN ? AND ?
		ORDER BY event_time ASC, event_id ASC
		LIMIT ?
	`, runID, req.ProcessName, from, to, maxAroundEvents)
	if err != nil {
		return LogsAroundResult{}, err
	}
	result.Events = events

	return result, nil
}

func (s *DuckDBService) loadAroundAnchor(result *LogsAroundResult, processName, runID, dedupKey string) error {
	var fieldsJSON string
	err := s.db.QueryRow(`
		SELECT dedup_key, event_time, message, level, component, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT 1
	`, runID, processName, dedupKey).Scan(
		&result.Anchor.DedupKey,
		&result.Anchor.EventTime,
		&result.Anchor.Message,
		&result.Anchor.Level,
		&result.Anchor.Component,
		&result.Anchor.SourceFile,
		&result.Anchor.SourceLine,
		&result.Anchor.SourceFunc,
		&fieldsJSON,
	)
	if err == nil {
		result.Anchor.SourceFile = normalizePath(result.Anchor.SourceFile)
		result.Anchor.Fields = parseFields(fieldsJSON)
		return nil
	}
	if err == sql.ErrNoRows {
		return fmt.Errorf("dedup key %q not found", dedupKey)
	}
	return err
}

func (s *DuckDBService) queryLogEvents(query string, args ...any) ([]LogEvent, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]LogEvent, 0)
	for rows.Next() {
		event, err := scanLogEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func scanLogEvent(rows *sql.Rows) (LogEvent, error) {
	var event LogEvent
	var fieldsJSON string
	if err := rows.Scan(
		&event.EventTime,
		&event.Level,
		&event.Component,
		&event.Message,
		&event.SourceFile,
		&event.SourceLine,
		&event.SourceFunc,
		&fieldsJSON,
	); err != nil {
		return LogEvent{}, err
	}

	event.SourceFile = normalizePath(event.SourceFile)
	event.Fields = parseFields(fieldsJSON)
	return event, nil
}
