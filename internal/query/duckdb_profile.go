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

	args := []any{runID, req.ProcessName}
	conds := []string{"run_id = ?", "process_name = ?", "entry_type = '" + constants.EntryTypeProfile + "'"}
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

	curStats, err := s.ProfileStats(ProfileStatsRequest{ProcessName: req.ProcessName, RunID: currentRunID, SourceFunc: req.SourceFunc, Limit: profileDiffInternalLimit})
	if err != nil {
		return ProfileDiffResult{}, err
	}
	baseStats, err := s.ProfileStats(ProfileStatsRequest{ProcessName: req.ProcessName, RunID: baselineRunID, SourceFunc: req.SourceFunc, Limit: profileDiffInternalLimit})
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
	for name, base := range baseMap {
		if _, ok := curMap[name]; ok {
			continue
		}
		res.Functions = append(res.Functions, ProfileDiffFunction{
			Name: name,
			Baseline: ProfileDiffPoint{
				Count: base.Count,
				AvgNs: base.AvgNs,
				MaxNs: base.MaxNs,
			},
			Delta: ProfileDiffDelta{
				AvgNsPct: pctDelta(base.AvgNs, 0),
				MaxNsPct: pctDelta(base.MaxNs, 0),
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
