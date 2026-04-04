package query

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/marcboeker/go-duckdb"
)

const (
	defaultLogsLimit        = 50
	defaultInspectLimit     = 20
	maxInspectLimit         = 20
	defaultAroundWindowSec  = 5
	defaultProfileLimit     = 20
	defaultDiffSampleEvents = 3
)

type DuckDBService struct {
	db *sql.DB
}

func NewDuckDBService(dbPath string) (*DuckDBService, error) {
	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open duckdb %s: %w", dbPath, err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping duckdb %s: %w", dbPath, err)
	}
	return &DuckDBService{db: db}, nil
}

func (s *DuckDBService) Close() error { return s.db.Close() }

func (s *DuckDBService) LogsAggregated(req LogsAggregatedRequest) (LogsAggregatedResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return LogsAggregatedResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = defaultLogsLimit
	}

	res := LogsAggregatedResult{Process: req.ProcessName, RunID: runID}

	var firstEvent, lastEvent sql.NullTime
	if err := s.db.QueryRow(`
		SELECT
			COUNT(*) AS total_events,
			SUM(CASE WHEN level = 'error' THEN 1 ELSE 0 END) AS errors,
			SUM(CASE WHEN level = 'warn' THEN 1 ELSE 0 END) AS warns,
			SUM(CASE WHEN level = 'info' THEN 1 ELSE 0 END) AS infos,
			MIN(event_time) AS first_event,
			MAX(event_time) AS last_event
		FROM log_events
		WHERE run_id = ? AND process_name = ?
	`, runID, req.ProcessName).Scan(
		&res.Summary.TotalEvents,
		&res.Summary.Errors,
		&res.Summary.Warns,
		&res.Summary.Infos,
		&firstEvent,
		&lastEvent,
	); err != nil {
		return LogsAggregatedResult{}, err
	}
	if firstEvent.Valid {
		res.Summary.FirstEvent = firstEvent.Time
	}
	if lastEvent.Valid {
		res.Summary.LastEvent = lastEvent.Time
		res.Summary.DurationS = int64(lastEvent.Time.Sub(firstEvent.Time).Seconds())
	}

	asciiRows, err := s.db.Query(`
		SELECT dedup_key, message, component, COUNT(*) AS c, MAX(event_time) AS last_seen
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND entry_type = 'ascii'
		GROUP BY dedup_key, message, component
		ORDER BY last_seen DESC, c DESC, dedup_key ASC
		LIMIT ?
	`, runID, req.ProcessName, req.Limit)
	if err != nil {
		return LogsAggregatedResult{}, err
	}
	defer asciiRows.Close()
	for asciiRows.Next() {
		var row AsciiGroup
		if err := asciiRows.Scan(&row.DedupKey, &row.Message, &row.Component, &row.Count, &row.LastSeen); err != nil {
			return LogsAggregatedResult{}, err
		}
		res.ASCII = append(res.ASCII, row)
	}
	if err := asciiRows.Err(); err != nil {
		return LogsAggregatedResult{}, err
	}

	args := []any{runID, req.ProcessName}
	conds := []string{"run_id = ?", "process_name = ?", "entry_type <> 'ascii'"}
	if len(req.Levels) > 0 {
		min := minSeverity(req.Levels)
		conds = append(conds, `(CASE level WHEN 'debug' THEN 0 WHEN 'info' THEN 1 WHEN 'warn' THEN 2 WHEN 'error' THEN 3 ELSE -1 END) >= ?`)
		args = append(args, min)
	}
	if len(req.Components) > 0 {
		ph := make([]string, 0, len(req.Components))
		for _, c := range req.Components {
			ph = append(ph, "?")
			args = append(args, c)
		}
		conds = append(conds, "component IN ("+strings.Join(ph, ",")+")")
	}
	if req.SourceFunc != "" {
		conds = append(conds, "source_func = ?")
		args = append(args, req.SourceFunc)
	}
	if !req.Since.IsZero() {
		conds = append(conds, "event_time >= ?")
		args = append(args, req.Since)
	}
	if req.Search != "" {
		needle := likeNeedle(req.Search)
		conds = append(conds, `(LOWER(message) LIKE ? ESCAPE '\' OR LOWER(component) LIKE ? ESCAPE '\' OR LOWER(source_file) LIKE ? ESCAPE '\' OR LOWER(source_func) LIKE ? ESCAPE '\' OR LOWER(COALESCE(fields_json, '{}')) LIKE ? ESCAPE '\')`)
		args = append(args, needle, needle, needle, needle, needle)
	}

	q := `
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
		WHERE ` + strings.Join(conds, " AND ") + `
		GROUP BY dedup_key
		ORDER BY count DESC, last_seen DESC, dedup_key ASC
		LIMIT ?
	`
	args = append(args, req.Limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return LogsAggregatedResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var g LogGroup
		var sampleJSON string
		if err := rows.Scan(&g.DedupKey, &g.Message, &g.Level, &g.Component, &g.SourceFile, &g.SourceLine, &g.SourceFunc, &g.Count, &g.FirstSeen, &g.LastSeen, &sampleJSON); err != nil {
			return LogsAggregatedResult{}, err
		}
		g.SourceFile = normalizePath(g.SourceFile)
		g.SampleFields = parseFields(sampleJSON)
		res.Groups = append(res.Groups, g)
	}
	if err := rows.Err(); err != nil {
		return LogsAggregatedResult{}, err
	}

	return res, nil
}

func (s *DuckDBService) LogsInspect(req LogsInspectRequest) (LogsInspectResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return LogsInspectResult{}, err
	}
	if req.DedupKey == "" {
		return LogsInspectResult{}, fmt.Errorf("dedup key is required")
	}
	if req.Limit <= 0 {
		req.Limit = defaultInspectLimit
	}
	if req.Limit > maxInspectLimit {
		req.Limit = maxInspectLimit
	}

	res := LogsInspectResult{Process: req.ProcessName, RunID: runID}
	if err := s.db.QueryRow(`
		SELECT dedup_key, message, level, component, source_file, source_func, COUNT(*), MIN(event_time), MAX(event_time)
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		GROUP BY dedup_key, message, level, component, source_file, source_func
	`, runID, req.ProcessName, req.DedupKey).Scan(
		&res.Aggregate.DedupKey,
		&res.Aggregate.Message,
		&res.Aggregate.Level,
		&res.Aggregate.Component,
		&res.Aggregate.SourceFile,
		&res.Aggregate.SourceFunc,
		&res.Aggregate.Count,
		&res.Aggregate.FirstSeen,
		&res.Aggregate.LastSeen,
	); err != nil {
		if err == sql.ErrNoRows {
			return LogsInspectResult{}, fmt.Errorf("dedup key %q not found", req.DedupKey)
		}
		return LogsInspectResult{}, err
	}
	res.Aggregate.SourceFile = normalizePath(res.Aggregate.SourceFile)

	rows, err := s.db.Query(`
		SELECT event_time, level, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, req.ProcessName, req.DedupKey, req.Limit)
	if err != nil {
		return LogsInspectResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var ev LogEvent
		var fieldsJSON string
		if err := rows.Scan(&ev.EventTime, &ev.Level, &ev.Component, &ev.Message, &ev.SourceFile, &ev.SourceLine, &ev.SourceFunc, &fieldsJSON); err != nil {
			return LogsInspectResult{}, err
		}
		ev.SourceFile = normalizePath(ev.SourceFile)
		ev.Fields = parseFields(fieldsJSON)
		res.Events = append(res.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return LogsInspectResult{}, err
	}
	return res, nil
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

	res := LogsAroundResult{Process: req.ProcessName, RunID: runID, WindowSeconds: req.WindowSeconds}

	var fieldsJSON string
	if err := s.db.QueryRow(`
		SELECT dedup_key, event_time, message, level, component, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT 1
	`, runID, req.ProcessName, req.DedupKey).Scan(
		&res.Anchor.DedupKey,
		&res.Anchor.EventTime,
		&res.Anchor.Message,
		&res.Anchor.Level,
		&res.Anchor.Component,
		&res.Anchor.SourceFile,
		&res.Anchor.SourceLine,
		&res.Anchor.SourceFunc,
		&fieldsJSON,
	); err != nil {
		if err == sql.ErrNoRows {
			return LogsAroundResult{}, fmt.Errorf("dedup key %q not found", req.DedupKey)
		}
		return LogsAroundResult{}, err
	}
	res.Anchor.SourceFile = normalizePath(res.Anchor.SourceFile)
	res.Anchor.Fields = parseFields(fieldsJSON)

	from := res.Anchor.EventTime.Add(-time.Duration(req.WindowSeconds) * time.Second)
	to := res.Anchor.EventTime.Add(time.Duration(req.WindowSeconds) * time.Second)

	rows, err := s.db.Query(`
		SELECT event_time, level, component, message, source_file, source_line, source_func, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND event_time BETWEEN ? AND ?
		ORDER BY event_time ASC, event_id ASC
	`, runID, req.ProcessName, from, to)
	if err != nil {
		return LogsAroundResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var ev LogEvent
		var f string
		if err := rows.Scan(&ev.EventTime, &ev.Level, &ev.Component, &ev.Message, &ev.SourceFile, &ev.SourceLine, &ev.SourceFunc, &f); err != nil {
			return LogsAroundResult{}, err
		}
		ev.SourceFile = normalizePath(ev.SourceFile)
		ev.Fields = parseFields(f)
		res.Events = append(res.Events, ev)
	}
	if err := rows.Err(); err != nil {
		return LogsAroundResult{}, err
	}
	return res, nil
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

	res := DiffRunsResult{Process: req.ProcessName, Component: req.Component, CurrentRun: currentCtx, BaselineRun: baselineCtx}

	for key, cur := range currentMap {
		base, ok := baselineMap[key]
		if !ok {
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
				SampleEvents: s.sampleEvents(req.ProcessName, currentRunID, req.Component, cur.DedupKey, defaultDiffSampleEvents),
			})
			continue
		}
		if cur.Count == base.Count {
			res.UnchangedCnt++
			continue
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
			CurrentSampleEvents:  s.sampleEvents(req.ProcessName, currentRunID, req.Component, cur.DedupKey, defaultDiffSampleEvents),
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
				SampleEvents: s.sampleEventsWindow(req.ProcessName, runID, req.Component, cur.DedupKey, currentFrom, anchor, defaultDiffSampleEvents),
			})
			continue
		}
		if cur.Count == base.Count {
			res.UnchangedCnt++
			continue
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
			CurrentSampleEvents:  s.sampleEventsWindow(req.ProcessName, runID, req.Component, cur.DedupKey, currentFrom, anchor, defaultDiffSampleEvents),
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
	return res, nil
}

func (s *DuckDBService) ProfileStats(req ProfileStatsRequest) (ProfileStatsResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return ProfileStatsResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = defaultProfileLimit
	}

	args := []any{runID, req.ProcessName}
	conds := []string{"run_id = ?", "process_name = ?", "entry_type = 'profile'"}
	if req.SourceFunc != "" {
		conds = append(conds, "message = ?")
		args = append(args, req.SourceFunc)
	}
	if !req.Since.IsZero() {
		conds = append(conds, "event_time >= ?")
		args = append(args, req.Since)
	}

	rows, err := s.db.Query(`
		SELECT
			message AS fn,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.count'), ''), '0') AS BIGINT)) AS count,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.total_ns'), ''), '0') AS BIGINT)) AS total_ns,
			MIN(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.min_ns'), ''), '0') AS BIGINT)) AS min_ns,
			MAX(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.max_ns'), ''), '0') AS BIGINT)) AS max_ns,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'), ''), '0') AS BIGINT)) AS mem_samples,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.avg_alloc_bytes'), ''), '0') AS BIGINT) * CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'), ''), '0') AS BIGINT)) AS alloc_bytes_weighted,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.avg_allocs'), ''), '0') AS BIGINT) * CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'), ''), '0') AS BIGINT)) AS allocs_weighted
		FROM log_events
		WHERE `+strings.Join(conds, " AND ")+`
		GROUP BY message
	`, args...)
	if err != nil {
		return ProfileStatsResult{}, err
	}
	defer rows.Close()

	res := ProfileStatsResult{Process: req.ProcessName, RunID: runID}
	for rows.Next() {
		var fn ProfileFunction
		var allocBytesWeighted int64
		var allocsWeighted int64
		if err := rows.Scan(&fn.Name, &fn.Count, &fn.TotalNs, &fn.MinNs, &fn.MaxNs, &fn.MemSamples, &allocBytesWeighted, &allocsWeighted); err != nil {
			return ProfileStatsResult{}, err
		}
		if fn.Count > 0 {
			fn.AvgNs = fn.TotalNs / fn.Count
		}
		if fn.MemSamples > 0 {
			fn.AvgAllocBytes = allocBytesWeighted / fn.MemSamples
			fn.AvgAllocs = allocsWeighted / fn.MemSamples
		}
		res.Functions = append(res.Functions, fn)
	}
	if err := rows.Err(); err != nil {
		return ProfileStatsResult{}, err
	}

	sortProfileFunctions(res.Functions, req.SortBy)
	if len(res.Functions) > req.Limit {
		res.Functions = res.Functions[:req.Limit]
	}
	return res, nil
}

func (s *DuckDBService) ProfileDiff(req ProfileDiffRequest) (ProfileDiffResult, error) {
	currentRunID, err := s.resolveRunID(req.ProcessName, req.CurrentRunID)
	if err != nil {
		return ProfileDiffResult{}, err
	}
	baselineRunID, err := s.resolveBaselineRunID(req.ProcessName, currentRunID, req.BaselineRunID)
	if err != nil {
		return ProfileDiffResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = defaultProfileLimit
	}

	curStats, err := s.ProfileStats(ProfileStatsRequest{ProcessName: req.ProcessName, RunID: currentRunID, SourceFunc: req.SourceFunc, Limit: 100000})
	if err != nil {
		return ProfileDiffResult{}, err
	}
	baseStats, err := s.ProfileStats(ProfileStatsRequest{ProcessName: req.ProcessName, RunID: baselineRunID, SourceFunc: req.SourceFunc, Limit: 100000})
	if err != nil {
		return ProfileDiffResult{}, err
	}

	curMap := make(map[string]ProfileFunction, len(curStats.Functions))
	for _, fn := range curStats.Functions {
		curMap[fn.Name] = fn
	}
	baseMap := make(map[string]ProfileFunction, len(baseStats.Functions))
	for _, fn := range baseStats.Functions {
		baseMap[fn.Name] = fn
	}

	res := ProfileDiffResult{Process: req.ProcessName, CurrentRun: currentRunID, BaselineRun: baselineRunID}
	for name, cur := range curMap {
		base := baseMap[name]
		res.Functions = append(res.Functions, ProfileDiffFunction{
			Name: name,
			Current: ProfileDiffPoint{
				Count: cur.Count,
				AvgNs: cur.AvgNs,
				MaxNs: cur.MaxNs,
			},
			Baseline: ProfileDiffPoint{
				Count: base.Count,
				AvgNs: base.AvgNs,
				MaxNs: base.MaxNs,
			},
			Delta: ProfileDiffDelta{
				AvgNsPct: pctDelta(base.AvgNs, cur.AvgNs),
				MaxNsPct: pctDelta(base.MaxNs, cur.MaxNs),
			},
		})
	}

	sort.Slice(res.Functions, func(i, j int) bool {
		return absf(res.Functions[i].Delta.AvgNsPct) > absf(res.Functions[j].Delta.AvgNsPct)
	})
	if len(res.Functions) > req.Limit {
		res.Functions = res.Functions[:req.Limit]
	}
	return res, nil
}

func (s *DuckDBService) StatusOverview(req StatusOverviewRequest) (StatusOverviewResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return StatusOverviewResult{}, err
	}
	res := StatusOverviewResult{ProcessName: req.ProcessName, RunID: runID}
	var endedAt sql.NullTime
	if err := s.db.QueryRow(`
		SELECT status, started_at, ended_at, COALESCE(git_commit, ''), COALESCE(git_branch, ''), COALESCE(git_dirty, false)
		FROM runs
		WHERE run_id = ?
	`, runID).Scan(&res.RunStatus, &res.StartedAt, &endedAt, &res.GitCommit, &res.GitBranch, &res.GitDirty); err != nil {
		return StatusOverviewResult{}, err
	}
	if endedAt.Valid {
		res.EndedAt = endedAt.Time
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ?`, runID, req.ProcessName).Scan(&res.TotalEvents)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ? AND level = 'error'`, runID, req.ProcessName).Scan(&res.ErrorCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM log_events WHERE run_id = ? AND process_name = ? AND level = 'warn'`, runID, req.ProcessName).Scan(&res.WarnCount)
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(event_time), TIMESTAMP '1970-01-01') FROM log_events WHERE run_id = ? AND process_name = ?`, runID, req.ProcessName).Scan(&res.LastEventAt)
	return res, nil
}

type dedupRow struct {
	DedupKey         string
	Message          string
	Level            string
	SourceFile       string
	SourceLine       int
	SourceFunc       string
	Count            int64
	FirstSeen        time.Time
	LastSeen         time.Time
	SampleFieldsJSON string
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
		WHERE run_id = ? AND process_name = ? AND component = ? AND entry_type <> 'ascii' AND event_time >= ? AND event_time < ?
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

func (s *DuckDBService) sampleEvents(processName, runID, component, dedupKey string, limit int) []DiffSampleEvent {
	rows, err := s.db.Query(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []DiffSampleEvent
	for rows.Next() {
		var e DiffSampleEvent
		var fields string
		if err := rows.Scan(&e.EventTime, &fields); err != nil {
			continue
		}
		e.Fields = parseFields(fields)
		out = append(out, e)
	}
	return out
}

func (s *DuckDBService) sampleEventsWindow(processName, runID, component, dedupKey string, from, to time.Time, limit int) []DiffSampleEvent {
	rows, err := s.db.Query(`
		SELECT event_time, COALESCE(fields_json, '{}')
		FROM log_events
		WHERE run_id = ? AND process_name = ? AND component = ? AND dedup_key = ? AND event_time >= ? AND event_time < ?
		ORDER BY event_time DESC, event_id DESC
		LIMIT ?
	`, runID, processName, component, dedupKey, from, to, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []DiffSampleEvent
	for rows.Next() {
		var e DiffSampleEvent
		var fields string
		if err := rows.Scan(&e.EventTime, &fields); err != nil {
			continue
		}
		e.Fields = parseFields(fields)
		out = append(out, e)
	}
	return out
}

func (s *DuckDBService) runContext(runID string) (RunContext, error) {
	var out RunContext
	if err := s.db.QueryRow(`
		SELECT run_id, COALESCE(git_commit, ''), COALESCE(git_branch, ''), started_at
		FROM runs
		WHERE run_id = ?
	`, runID).Scan(&out.RunID, &out.GitCommit, &out.GitBranch, &out.StartedAt); err != nil {
		return RunContext{}, err
	}
	return out, nil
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
		return "", fmt.Errorf("resolve run for %q: %w", processName, err)
	}
	return runID, nil
}

func (s *DuckDBService) resolveBaselineRunID(processName, currentRunID, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	var baseline string
	err := s.db.QueryRow(`
		SELECT run_id
		FROM runs
		WHERE process_name = ? AND run_id <> ?
		ORDER BY started_at DESC
		LIMIT 1
	`, processName, currentRunID).Scan(&baseline)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", fmt.Errorf("no baseline run found for process %q", processName)
		}
		return "", err
	}
	return baseline, nil
}

func parseFields(v string) map[string]string {
	if strings.TrimSpace(v) == "" {
		return map[string]string{}
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(v), &out); err == nil {
		return out
	}
	return map[string]string{}
}

func minSeverity(levels []string) int {
	if len(levels) == 0 {
		return 0
	}
	min := 4
	for _, l := range levels {
		s := severity(strings.ToLower(strings.TrimSpace(l)))
		if s < min {
			min = s
		}
	}
	if min == 4 {
		return 0
	}
	return min
}

func severity(level string) int {
	switch level {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	case "error":
		return 3
	default:
		return 0
	}
}

func likeNeedle(q string) string {
	escaped := strings.ToLower(q)
	escaped = strings.ReplaceAll(escaped, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	return "%" + escaped + "%"
}

func pctDelta(base, current int64) float64 {
	if base == 0 {
		if current == 0 {
			return 0
		}
		return 100
	}
	return (float64(current-base) / float64(base)) * 100
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func sortProfileFunctions(functions []ProfileFunction, sortBy string) {
	key := strings.ToLower(strings.TrimSpace(sortBy))
	if key == "" {
		key = "total_ns"
	}
	sort.Slice(functions, func(i, j int) bool {
		a, b := functions[i], functions[j]
		switch key {
		case "avg_ns":
			return a.AvgNs > b.AvgNs
		case "max_ns":
			return a.MaxNs > b.MaxNs
		case "count":
			return a.Count > b.Count
		case "avg_alloc_bytes":
			return a.AvgAllocBytes > b.AvgAllocBytes
		default:
			return a.TotalNs > b.TotalNs
		}
	})
}

func normalizePath(p string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return p
	}
	return "/" + strings.TrimPrefix(filepath.Clean(p), "/")
}
