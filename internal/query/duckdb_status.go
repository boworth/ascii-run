package query

import (
	"database/sql"
	"fmt"

	"github.com/bo/ascii/internal/constants"
)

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
	if err := s.db.QueryRow(`
		SELECT COUNT(*),
			SUM(CASE WHEN level='`+constants.LevelError+`' THEN 1 ELSE 0 END),
			SUM(CASE WHEN level='`+constants.LevelWarn+`' THEN 1 ELSE 0 END),
			COALESCE(MAX(event_time), TIMESTAMP '1970-01-01')
		FROM log_events
		WHERE run_id = ? AND process_name = ?
	`, runID, req.ProcessName).Scan(&res.TotalEvents, &res.ErrorCount, &res.WarnCount, &res.LastEventAt); err != nil {
		return StatusOverviewResult{}, fmt.Errorf("event stats for run %s: %w", runID, err)
	}
	return res, nil
}
