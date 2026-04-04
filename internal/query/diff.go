package query

import (
	"fmt"
	"sort"
	"time"

	"github.com/bo/ascii/internal/constants"
)

// diffSet holds the classified outcome of comparing two dedup maps.
type diffSet struct {
	newGroups    []DiffNewGroup
	resolved     []DiffResolvedGroup
	changed      []DiffChangedGroup
	unchangedCnt int64
}

func (s *DuckDBService) DiffRuns(req DiffRunsRequest) (DiffRunsResult, error) {
	if req.Component == "" {
		return DiffRunsResult{}, fmt.Errorf("component is required for diff")
	}

	currentRunID, err := s.resolveRunID(req.ProcessName, req.CurrentRunID)
	if err != nil {
		return DiffRunsResult{}, err
	}
	baselineRunID, err := s.resolveBaselineRunID(req.ProcessName, currentRunID, req.BaselineRunID)
	if err != nil {
		return DiffRunsResult{}, err
	}

	currentCtx, err := s.runContext(currentRunID)
	if err != nil {
		return DiffRunsResult{}, err
	}
	baselineCtx, err := s.runContext(baselineRunID)
	if err != nil {
		return DiffRunsResult{}, err
	}

	currentMap, err := s.dedupMapForRun(req.ProcessName, currentRunID, req.Component)
	if err != nil {
		return DiffRunsResult{}, err
	}
	baselineMap, err := s.dedupMapForRun(req.ProcessName, baselineRunID, req.Component)
	if err != nil {
		return DiffRunsResult{}, err
	}

	sampleFn := func(dedupKey string) ([]DiffSampleEvent, error) {
		return s.sampleEventsForRun(req.ProcessName, currentRunID, req.Component, dedupKey, defaultDiffSampleEvents)
	}

	diff, err := applyDiff(currentMap, baselineMap, sampleFn)
	if err != nil {
		return DiffRunsResult{}, err
	}

	return DiffRunsResult{
		Process:      req.ProcessName,
		Component:    req.Component,
		CurrentRun:   currentCtx,
		BaselineRun:  baselineCtx,
		NewGroups:    diff.newGroups,
		Resolved:     diff.resolved,
		Changed:      diff.changed,
		UnchangedCnt: diff.unchangedCnt,
	}, nil
}

func (s *DuckDBService) DiffWindows(req DiffWindowsRequest) (DiffWindowsResult, error) {
	if req.Component == "" {
		return DiffWindowsResult{}, fmt.Errorf("component is required for diff")
	}

	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return DiffWindowsResult{}, err
	}
	if req.Window <= 0 {
		req.Window = time.Hour
	}

	anchor, err := s.resolveAnchorTime(runID, req.ProcessName, req.Component, req.Anchor)
	if err != nil {
		return DiffWindowsResult{}, err
	}

	currentFrom := anchor.Add(-req.Window)
	baselineFrom := currentFrom.Add(-req.Window)

	gitCommit := ""
	_ = s.db.QueryRow(`SELECT COALESCE(git_commit, '') FROM runs WHERE run_id = ?`, runID).Scan(&gitCommit)

	currentMap, err := s.dedupMapForWindow(req.ProcessName, runID, req.Component, currentFrom, anchor)
	if err != nil {
		return DiffWindowsResult{}, err
	}
	baselineMap, err := s.dedupMapForWindow(req.ProcessName, runID, req.Component, baselineFrom, currentFrom)
	if err != nil {
		return DiffWindowsResult{}, err
	}

	sampleFn := func(dedupKey string) ([]DiffSampleEvent, error) {
		return s.sampleEventsForWindow(req.ProcessName, runID, req.Component, dedupKey, currentFrom, anchor, defaultDiffSampleEvents)
	}

	diff, err := applyDiff(currentMap, baselineMap, sampleFn)
	if err != nil {
		return DiffWindowsResult{}, err
	}

	return DiffWindowsResult{
		Process:        req.ProcessName,
		Component:      req.Component,
		RunID:          runID,
		GitCommit:      gitCommit,
		CurrentWindow:  TimeWindow{From: currentFrom, To: anchor},
		BaselineWindow: TimeWindow{From: baselineFrom, To: currentFrom},
		NewGroups:      diff.newGroups,
		Resolved:       diff.resolved,
		Changed:        diff.changed,
		UnchangedCnt:   diff.unchangedCnt,
	}, nil
}

// applyDiff classifies dedup rows as new, resolved, changed, or unchanged.
// sampleFn is called lazily for new/changed groups to fetch sample events.
func applyDiff(currentMap, baselineMap map[string]dedupRow, sampleFn func(dedupKey string) ([]DiffSampleEvent, error)) (diffSet, error) {
	var result diffSet

	for key, current := range currentMap {
		baseline, existsInBaseline := baselineMap[key]

		if !existsInBaseline {
			samples, err := sampleFn(current.DedupKey)
			if err != nil {
				return diffSet{}, err
			}
			result.newGroups = append(result.newGroups, newGroupFromRow(current, samples))
			continue
		}

		if current.Count == baseline.Count {
			result.unchangedCnt++
			continue
		}

		samples, err := sampleFn(current.DedupKey)
		if err != nil {
			return diffSet{}, err
		}
		result.changed = append(result.changed, changedGroupFromRows(current, baseline, samples))
	}

	for key, baseline := range baselineMap {
		if _, stillPresent := currentMap[key]; stillPresent {
			continue
		}
		result.resolved = append(result.resolved, resolvedGroupFromRow(baseline))
	}

	sortDiffSet(&result)
	return result, nil
}

func sortDiffSet(diff *diffSet) {
	sort.Slice(diff.newGroups, func(i, j int) bool {
		return diff.newGroups[i].Count > diff.newGroups[j].Count
	})
	sort.Slice(diff.resolved, func(i, j int) bool {
		return diff.resolved[i].BaselineCount > diff.resolved[j].BaselineCount
	})
	sort.Slice(diff.changed, func(i, j int) bool {
		return diff.changed[i].CurrentCount > diff.changed[j].CurrentCount
	})
}

func newGroupFromRow(row dedupRow, samples []DiffSampleEvent) DiffNewGroup {
	return DiffNewGroup{
		DedupKey:     row.DedupKey,
		Message:      row.Message,
		Level:        row.Level,
		SourceFile:   normalizePath(row.SourceFile),
		SourceLine:   row.SourceLine,
		SourceFunc:   row.SourceFunc,
		Count:        row.Count,
		FirstSeen:    row.FirstSeen,
		LastSeen:     row.LastSeen,
		SampleEvents: samples,
	}
}

func changedGroupFromRows(current, baseline dedupRow, samples []DiffSampleEvent) DiffChangedGroup {
	return DiffChangedGroup{
		DedupKey:             current.DedupKey,
		Message:              current.Message,
		Level:                current.Level,
		SourceFile:           normalizePath(current.SourceFile),
		SourceLine:           current.SourceLine,
		SourceFunc:           current.SourceFunc,
		BaselineCount:        baseline.Count,
		CurrentCount:         current.Count,
		DeltaPct:             pctDelta(baseline.Count, current.Count),
		BaselineSampleFields: parseFields(baseline.SampleFieldsJSON),
		CurrentSampleEvents:  samples,
	}
}

func resolvedGroupFromRow(row dedupRow) DiffResolvedGroup {
	return DiffResolvedGroup{
		DedupKey:             row.DedupKey,
		Message:              row.Message,
		Level:                row.Level,
		SourceFile:           normalizePath(row.SourceFile),
		SourceLine:           row.SourceLine,
		SourceFunc:           row.SourceFunc,
		BaselineCount:        row.Count,
		BaselineLastSeen:     row.LastSeen,
		BaselineSampleFields: parseFields(row.SampleFieldsJSON),
	}
}

func (s *DuckDBService) resolveAnchorTime(runID, processName, component string, requested time.Time) (time.Time, error) {
	if !requested.IsZero() {
		return requested, nil
	}
	var anchor time.Time
	if err := s.db.QueryRow(`
		SELECT COALESCE(MAX(event_time), CURRENT_TIMESTAMP)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ?
	`, runID, processName, component).Scan(&anchor); err != nil {
		return time.Time{}, err
	}
	return anchor, nil
}

func (s *DuckDBService) dedupMapForRun(processName, runID, component string) (map[string]dedupRow, error) {
	rows, err := s.db.Query(`
		SELECT
			d.dedup_key, d.message, d.level, d.source_file,
			COALESCE(MAX(e.source_line), 0), d.source_func,
			d.count, d.first_seen, d.last_seen,
			COALESCE(d.sample_fields_json, '{}')
		FROM log_dedup d
		LEFT JOIN log_events e
			ON e.run_id = d.run_id AND e.process_name = d.process_name AND e.dedup_key = d.dedup_key
		WHERE d.run_id = ? AND d.process_name = ? AND d.component = ?
		GROUP BY
			d.dedup_key, d.message, d.level, d.source_file, d.source_func,
			d.count, d.first_seen, d.last_seen, d.sample_fields_json
	`, runID, processName, component)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanDedupRows(rows)
}

func (s *DuckDBService) dedupMapForWindow(processName, runID, component string, from, to time.Time) (map[string]dedupRow, error) {
	rows, err := s.db.Query(`
		SELECT
			dedup_key,
			any_value(message),
			any_value(level),
			any_value(source_file),
			MAX(source_line),
			any_value(source_func),
			COUNT(*),
			MIN(event_time),
			MAX(event_time),
			arg_max(COALESCE(fields_json, '{}'), event_time)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ?
			AND entry_type <> '`+constants.EntryTypeAscii+`'
			AND event_time >= ? AND event_time < ?
		GROUP BY dedup_key
	`, runID, processName, component, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanDedupRows(rows)
}

func scanDedupRows(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) (map[string]dedupRow, error) {
	result := make(map[string]dedupRow)
	for rows.Next() {
		var row dedupRow
		if err := rows.Scan(
			&row.DedupKey,
			&row.Message,
			&row.Level,
			&row.SourceFile,
			&row.SourceLine,
			&row.SourceFunc,
			&row.Count,
			&row.FirstSeen,
			&row.LastSeen,
			&row.SampleFieldsJSON,
		); err != nil {
			return nil, err
		}
		result[row.DedupKey] = row
	}
	return result, rows.Err()
}

func (s *DuckDBService) sampleEventsForRun(processName, runID, component, dedupKey string, limit int) ([]DiffSampleEvent, error) {
	return s.querySampleEvents(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, limit)
}

func (s *DuckDBService) sampleEventsForWindow(processName, runID, component, dedupKey string, from, to time.Time, limit int) ([]DiffSampleEvent, error) {
	return s.querySampleEvents(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ?
			AND event_time >= ? AND event_time < ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, from, to, limit)
}

func (s *DuckDBService) querySampleEvents(query string, args ...any) ([]DiffSampleEvent, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var samples []DiffSampleEvent
	for rows.Next() {
		var sample DiffSampleEvent
		var fieldsJSON string
		if err := rows.Scan(&sample.EventTime, &fieldsJSON); err != nil {
			return nil, err
		}
		sample.Fields = parseFields(fieldsJSON)
		samples = append(samples, sample)
	}
	return samples, rows.Err()
}
