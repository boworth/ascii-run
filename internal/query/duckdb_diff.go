package query

import (
	"fmt"
	"sort"
	"time"

	"github.com/bo/ascii/internal/constants"
)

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

	res := DiffRunsResult{Process: req.ProcessName, Component: req.Component, CurrentRun: currentCtx, BaselineRun: baselineCtx}

	for key, cur := range currentMap {
		base, ok := baselineMap[key]
		if !ok {
			samples, err := s.sampleEvents(req.ProcessName, currentRunID, req.Component, cur.DedupKey, defaultDiffSampleEvents)
			if err != nil {
				return DiffRunsResult{}, err
			}
			res.NewGroups = append(res.NewGroups, DiffNewGroup{
				DedupKey:     cur.DedupKey,
				Message:      cur.Message,
				Level:        cur.Level,
				SourceFile:   normalizePath(cur.SourceFile),
				SourceLine:   cur.SourceLine,
				SourceFunc:   cur.SourceFunc,
				Count:        cur.Count,
				FirstSeen:    cur.FirstSeen,
				LastSeen:     cur.LastSeen,
				SampleEvents: samples,
			})
			continue
		}
		if cur.Count == base.Count {
			res.UnchangedCnt++
			continue
		}
		samples, err := s.sampleEvents(req.ProcessName, currentRunID, req.Component, cur.DedupKey, defaultDiffSampleEvents)
		if err != nil {
			return DiffRunsResult{}, err
		}
		res.Changed = append(res.Changed, DiffChangedGroup{
			DedupKey:             cur.DedupKey,
			Message:              cur.Message,
			Level:                cur.Level,
			SourceFile:           normalizePath(cur.SourceFile),
			SourceLine:           cur.SourceLine,
			SourceFunc:           cur.SourceFunc,
			BaselineCount:        base.Count,
			CurrentCount:         cur.Count,
			DeltaPct:             pctDelta(base.Count, cur.Count),
			BaselineSampleFields: parseFields(base.SampleFieldsJSON),
			CurrentSampleEvents:  samples,
		})
	}

	for key, base := range baselineMap {
		if _, ok := currentMap[key]; ok {
			continue
		}
		res.Resolved = append(res.Resolved, DiffResolvedGroup{
			DedupKey:             base.DedupKey,
			Message:              base.Message,
			Level:                base.Level,
			SourceFile:           normalizePath(base.SourceFile),
			SourceLine:           base.SourceLine,
			SourceFunc:           base.SourceFunc,
			BaselineCount:        base.Count,
			BaselineLastSeen:     base.LastSeen,
			BaselineSampleFields: parseFields(base.SampleFieldsJSON),
		})
	}

	sort.Slice(res.NewGroups, func(i, j int) bool { return res.NewGroups[i].Count > res.NewGroups[j].Count })
	sort.Slice(res.Resolved, func(i, j int) bool { return res.Resolved[i].BaselineCount > res.Resolved[j].BaselineCount })
	sort.Slice(res.Changed, func(i, j int) bool { return res.Changed[i].CurrentCount > res.Changed[j].CurrentCount })

	return res, nil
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
	anchor := req.Anchor
	if anchor.IsZero() {
		if err := s.db.QueryRow(`
			SELECT COALESCE(MAX(event_time), CURRENT_TIMESTAMP)
			FROM log_events
			WHERE run_id = ? AND process_name = ? AND component = ?
		`, runID, req.ProcessName, req.Component).Scan(&anchor); err != nil {
			return DiffWindowsResult{}, err
		}
	}
	currentFrom := anchor.Add(-req.Window)
	baselineFrom := currentFrom.Add(-req.Window)

	gitCommit := ""
	_ = s.db.QueryRow(`SELECT COALESCE(git_commit, '') FROM runs WHERE run_id = ?`, runID).Scan(&gitCommit)

	res := DiffWindowsResult{
		Process:   req.ProcessName,
		Component: req.Component,
		RunID:     runID,
		GitCommit: gitCommit,
		CurrentWindow: TimeWindow{
			From: currentFrom,
			To:   anchor,
		},
		BaselineWindow: TimeWindow{
			From: baselineFrom,
			To:   currentFrom,
		},
	}

	currentMap, err := s.dedupMapForWindow(req.ProcessName, runID, req.Component, currentFrom, anchor)
	if err != nil {
		return DiffWindowsResult{}, err
	}
	baselineMap, err := s.dedupMapForWindow(req.ProcessName, runID, req.Component, baselineFrom, currentFrom)
	if err != nil {
		return DiffWindowsResult{}, err
	}

	for key, cur := range currentMap {
		base, ok := baselineMap[key]
		if !ok {
			samples, err := s.sampleEventsWindow(req.ProcessName, runID, req.Component, cur.DedupKey, currentFrom, anchor, defaultDiffSampleEvents)
			if err != nil {
				return DiffWindowsResult{}, err
			}
			res.NewGroups = append(res.NewGroups, DiffNewGroup{
				DedupKey:     cur.DedupKey,
				Message:      cur.Message,
				Level:        cur.Level,
				SourceFile:   normalizePath(cur.SourceFile),
				SourceLine:   cur.SourceLine,
				SourceFunc:   cur.SourceFunc,
				Count:        cur.Count,
				FirstSeen:    cur.FirstSeen,
				LastSeen:     cur.LastSeen,
				SampleEvents: samples,
			})
			continue
		}
		if cur.Count == base.Count {
			res.UnchangedCnt++
			continue
		}
		samples, err := s.sampleEventsWindow(req.ProcessName, runID, req.Component, cur.DedupKey, currentFrom, anchor, defaultDiffSampleEvents)
		if err != nil {
			return DiffWindowsResult{}, err
		}
		res.Changed = append(res.Changed, DiffChangedGroup{
			DedupKey:             cur.DedupKey,
			Message:              cur.Message,
			Level:                cur.Level,
			SourceFile:           normalizePath(cur.SourceFile),
			SourceLine:           cur.SourceLine,
			SourceFunc:           cur.SourceFunc,
			BaselineCount:        base.Count,
			CurrentCount:         cur.Count,
			DeltaPct:             pctDelta(base.Count, cur.Count),
			BaselineSampleFields: parseFields(base.SampleFieldsJSON),
			CurrentSampleEvents:  samples,
		})
	}
	for key, base := range baselineMap {
		if _, ok := currentMap[key]; ok {
			continue
		}
		res.Resolved = append(res.Resolved, DiffResolvedGroup{
			DedupKey:             base.DedupKey,
			Message:              base.Message,
			Level:                base.Level,
			SourceFile:           normalizePath(base.SourceFile),
			SourceLine:           base.SourceLine,
			SourceFunc:           base.SourceFunc,
			BaselineCount:        base.Count,
			BaselineLastSeen:     base.LastSeen,
			BaselineSampleFields: parseFields(base.SampleFieldsJSON),
		})
	}

	sort.Slice(res.NewGroups, func(i, j int) bool { return res.NewGroups[i].Count > res.NewGroups[j].Count })
	sort.Slice(res.Resolved, func(i, j int) bool { return res.Resolved[i].BaselineCount > res.Resolved[j].BaselineCount })
	sort.Slice(res.Changed, func(i, j int) bool { return res.Changed[i].CurrentCount > res.Changed[j].CurrentCount })

	return res, nil
}

func (s *DuckDBService) dedupMapForRun(processName, runID, component string) (map[string]dedupRow, error) {
	rows, err := s.db.Query(`
		SELECT d.dedup_key, d.message, d.level, d.source_file, COALESCE(MAX(e.source_line), 0), d.source_func,
			d.count, d.first_seen, d.last_seen, COALESCE(d.sample_fields_json, '{}')
		FROM log_dedup d
		LEFT JOIN log_events e
			ON e.run_id = d.run_id AND e.process_name = d.process_name AND e.dedup_key = d.dedup_key
		WHERE d.run_id = ? AND d.process_name = ? AND d.component = ?
		GROUP BY d.dedup_key, d.message, d.level, d.source_file, d.source_func, d.count, d.first_seen, d.last_seen, d.sample_fields_json
	`, runID, processName, component)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]dedupRow{}
	for rows.Next() {
		var r dedupRow
		if err := rows.Scan(&r.DedupKey, &r.Message, &r.Level, &r.SourceFile, &r.SourceLine, &r.SourceFunc, &r.Count, &r.FirstSeen, &r.LastSeen, &r.SampleFieldsJSON); err != nil {
			return nil, err
		}
		out[r.DedupKey] = r
	}
	return out, rows.Err()
}

func (s *DuckDBService) dedupMapForWindow(processName, runID, component string, from, to time.Time) (map[string]dedupRow, error) {
	rows, err := s.db.Query(`
		SELECT dedup_key, any_value(message), any_value(level), any_value(source_file), MAX(source_line), any_value(source_func),
			COUNT(*), MIN(event_time), MAX(event_time), arg_max(COALESCE(fields_json, '{}'), event_time)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND entry_type <> '`+constants.EntryTypeAscii+`' AND event_time >= ? AND event_time < ?
		GROUP BY dedup_key
	`, runID, processName, component, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]dedupRow{}
	for rows.Next() {
		var r dedupRow
		if err := rows.Scan(&r.DedupKey, &r.Message, &r.Level, &r.SourceFile, &r.SourceLine, &r.SourceFunc, &r.Count, &r.FirstSeen, &r.LastSeen, &r.SampleFieldsJSON); err != nil {
			return nil, err
		}
		out[r.DedupKey] = r
	}
	return out, rows.Err()
}

func (s *DuckDBService) sampleEvents(processName, runID, component, dedupKey string, limit int) ([]DiffSampleEvent, error) {
	rows, err := s.db.Query(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiffSampleEvent
	for rows.Next() {
		var e DiffSampleEvent
		var fields string
		if err := rows.Scan(&e.EventTime, &fields); err != nil {
			return nil, err
		}
		e.Fields = parseFields(fields)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *DuckDBService) sampleEventsWindow(processName, runID, component, dedupKey string, from, to time.Time, limit int) ([]DiffSampleEvent, error) {
	rows, err := s.db.Query(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ? AND event_time >= ? AND event_time < ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiffSampleEvent
	for rows.Next() {
		var e DiffSampleEvent
		var fields string
		if err := rows.Scan(&e.EventTime, &fields); err != nil {
			return nil, err
		}
		e.Fields = parseFields(fields)
		out = append(out, e)
	}
	return out, rows.Err()
}
