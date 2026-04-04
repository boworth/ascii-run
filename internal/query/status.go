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

	result := StatusOverviewResult{ProcessName: req.ProcessName, RunID: runID}
	if err := s.loadRunMeta(&result, runID); err != nil {
		return StatusOverviewResult{}, err
	}
	if err := s.loadRunEventStats(&result, req.ProcessName, runID); err != nil {
		return StatusOverviewResult{}, err
	}

	return result, nil
}

func (s *DuckDBService) loadRunMeta(result *StatusOverviewResult, runID string) error {
	var endedAt sql.NullTime
	err := s.db.QueryRow(`
		SELECT status, started_at, ended_at,
			COALESCE(git_commit, ''),
			COALESCE(git_branch, ''),
			COALESCE(git_dirty, false)
		FROM runs
		WHERE run_id = ?
	`, runID).Scan(
		&result.RunStatus,
		&result.StartedAt,
		&endedAt,
		&result.GitCommit,
		&result.GitBranch,
		&result.GitDirty,
	)
	if err != nil {
		return err
	}
	if endedAt.Valid {
		result.EndedAt = endedAt.Time
	}
	return nil
}

func (s *DuckDBService) loadRunEventStats(result *StatusOverviewResult, processName, runID string) error {
	err := s.db.QueryRow(`
		SELECT
			COUNT(*),
			SUM(CASE WHEN level = '`+constants.LevelError+`' THEN 1 ELSE 0 END),
			SUM(CASE WHEN level = '`+constants.LevelWarn+`' THEN 1 ELSE 0 END),
			COALESCE(MAX(event_time), TIMESTAMP '1970-01-01')
		FROM log_events
		WHERE run_id = ? AND process_name = ?
	`, runID, processName).Scan(
		&result.TotalEvents,
		&result.ErrorCount,
		&result.WarnCount,
		&result.LastEventAt,
	)
	if err != nil {
		return fmt.Errorf("event stats for run %s: %w", runID, err)
	}
	return nil
}
