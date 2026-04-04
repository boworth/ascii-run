package query

import (
	"sort"
	"strings"

	"github.com/bo/ascii/internal/constants"
)

func (s *DuckDBService) ProfileStats(req ProfileStatsRequest) (ProfileStatsResult, error) {
	runID, err := s.resolveRunID(req.ProcessName, req.RunID)
	if err != nil {
		return ProfileStatsResult{}, err
	}
	if req.Limit <= 0 {
		req.Limit = defaultProfileLimit
	}

	where := newWhereBuilder(runID, req.ProcessName)
	where.add("run_id = ?")
	where.add("process_name = ?")
	where.add("entry_type = '" + constants.EntryTypeProfile + "'")
	if req.SourceFunc != "" {
		where.add("message = ?", req.SourceFunc)
	}
	if !req.Since.IsZero() {
		where.add("event_time >= ?", req.Since)
	}

	// Profile events store timing and allocation metrics as JSON fields.
	// Weighted averages for allocation are computed as sum(value * mem_samples) / sum(mem_samples).
	rows, err := s.db.Query(`
		SELECT
			message AS func_name,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.count'),            ''), '0') AS BIGINT)) AS call_count,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.total_ns'),         ''), '0') AS BIGINT)) AS total_ns,
			MIN(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.min_ns'),           ''), '0') AS BIGINT)) AS min_ns,
			MAX(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.max_ns'),           ''), '0') AS BIGINT)) AS max_ns,
			SUM(CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'),      ''), '0') AS BIGINT)) AS mem_samples,
			SUM(
				CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.avg_alloc_bytes'), ''), '0') AS BIGINT) *
				CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'),     ''), '0') AS BIGINT)
			) AS alloc_bytes_weighted,
			SUM(
				CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.avg_allocs'),      ''), '0') AS BIGINT) *
				CAST(COALESCE(NULLIF(json_extract_string(fields_json, '$.mem_samples'),     ''), '0') AS BIGINT)
			) AS allocs_weighted
		FROM log_events
		WHERE `+where.sql()+`
		GROUP BY message
	`, where.args...)
	if err != nil {
		return ProfileStatsResult{}, err
	}
	defer rows.Close()

	result := ProfileStatsResult{Process: req.ProcessName, RunID: runID}
	for rows.Next() {
		fn, err := scanProfileFunction(rows)
		if err != nil {
			return ProfileStatsResult{}, err
		}
		result.Functions = append(result.Functions, fn)
	}
	if err := rows.Err(); err != nil {
		return ProfileStatsResult{}, err
	}

	sortProfileFunctions(result.Functions, req.SortBy)
	if len(result.Functions) > req.Limit {
		result.Functions = result.Functions[:req.Limit]
	}

	return result, nil
}

func scanProfileFunction(rows interface {
	Scan(...any) error
}) (ProfileFunction, error) {
	var fn ProfileFunction
	var allocBytesWeighted, allocsWeighted int64
	if err := rows.Scan(
		&fn.Name,
		&fn.Count,
		&fn.TotalNs,
		&fn.MinNs,
		&fn.MaxNs,
		&fn.MemSamples,
		&allocBytesWeighted,
		&allocsWeighted,
	); err != nil {
		return ProfileFunction{}, err
	}

	if fn.Count > 0 {
		fn.AvgNs = fn.TotalNs / fn.Count
	}
	if fn.MemSamples > 0 {
		fn.AvgAllocBytes = allocBytesWeighted / fn.MemSamples
		fn.AvgAllocs = allocsWeighted / fn.MemSamples
	}

	return fn, nil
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

	currentStats, err := s.ProfileStats(ProfileStatsRequest{
		ProcessName: req.ProcessName,
		RunID:       currentRunID,
		SourceFunc:  req.SourceFunc,
		Limit:       profileDiffInternalLimit,
	})
	if err != nil {
		return ProfileDiffResult{}, err
	}
	baselineStats, err := s.ProfileStats(ProfileStatsRequest{
		ProcessName: req.ProcessName,
		RunID:       baselineRunID,
		SourceFunc:  req.SourceFunc,
		Limit:       profileDiffInternalLimit,
	})
	if err != nil {
		return ProfileDiffResult{}, err
	}

	currentByName := indexProfileFunctions(currentStats.Functions)
	baselineByName := indexProfileFunctions(baselineStats.Functions)

	result := ProfileDiffResult{
		Process:     req.ProcessName,
		CurrentRun:  currentRunID,
		BaselineRun: baselineRunID,
	}

	for name, current := range currentByName {
		baseline := baselineByName[name]
		result.Functions = append(result.Functions, ProfileDiffFunction{
			Name:     name,
			Current:  profileDiffPoint(current),
			Baseline: profileDiffPoint(baseline),
			Delta: ProfileDiffDelta{
				AvgNsPct: pctDelta(baseline.AvgNs, current.AvgNs),
				MaxNsPct: pctDelta(baseline.MaxNs, current.MaxNs),
			},
		})
	}

	// Include functions present only in baseline (regression-to-zero).
	for name, baseline := range baselineByName {
		if _, inCurrent := currentByName[name]; inCurrent {
			continue
		}
		result.Functions = append(result.Functions, ProfileDiffFunction{
			Name:     name,
			Baseline: profileDiffPoint(baseline),
			Delta: ProfileDiffDelta{
				AvgNsPct: pctDelta(baseline.AvgNs, 0),
				MaxNsPct: pctDelta(baseline.MaxNs, 0),
			},
		})
	}

	sort.Slice(result.Functions, func(i, j int) bool {
		return absf(result.Functions[i].Delta.AvgNsPct) > absf(result.Functions[j].Delta.AvgNsPct)
	})
	if len(result.Functions) > req.Limit {
		result.Functions = result.Functions[:req.Limit]
	}

	return result, nil
}

func indexProfileFunctions(functions []ProfileFunction) map[string]ProfileFunction {
	index := make(map[string]ProfileFunction, len(functions))
	for _, fn := range functions {
		index[fn.Name] = fn
	}
	return index
}

func profileDiffPoint(fn ProfileFunction) ProfileDiffPoint {
	return ProfileDiffPoint{
		Count: fn.Count,
		AvgNs: fn.AvgNs,
		MaxNs: fn.MaxNs,
	}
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
		default: // total_ns
			return a.TotalNs > b.TotalNs
		}
	})
}
