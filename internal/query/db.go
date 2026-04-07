package query

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/marcboeker/go-duckdb"
)

const (
	defaultLogsLimit         = 50
	defaultInspectLimit      = 20
	maxInspectLimit          = 20
	defaultAroundWindowSec   = 5
	defaultProfileLimit      = 20
	defaultDiffSampleEvents  = 3
	maxAroundEvents          = 500
	profileDiffInternalLimit = 100000
)

type DuckDBService struct {
	db *sql.DB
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

// NewDuckDBServiceFromDB creates a query service sharing an existing *sql.DB connection.
func NewDuckDBServiceFromDB(db *sql.DB) *DuckDBService {
	return &DuckDBService{db: db}
}

func (s *DuckDBService) Close() error { return s.db.Close() }

func (s *DuckDBService) runContext(runID string) (RunContext, error) {
	var ctx RunContext
	err := s.db.QueryRow(`
		SELECT run_id, COALESCE(git_commit, ''), COALESCE(git_branch, ''), started_at
		FROM runs
		WHERE run_id = ?
	`, runID).Scan(&ctx.RunID, &ctx.GitCommit, &ctx.GitBranch, &ctx.StartedAt)
	if err != nil {
		return RunContext{}, err
	}
	return ctx, nil
}

func (s *DuckDBService) resolveRunID(processName, requestedRunID string) (string, error) {
	if requestedRunID != "" {
		return requestedRunID, nil
	}

	var runID string
	err := s.db.QueryRow(`
		SELECT run_id
		FROM runs
		WHERE process_name = ?
		ORDER BY started_at DESC
		LIMIT 1
	`, processName).Scan(&runID)
	if err == nil {
		return runID, nil
	}
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("no run found for process %q", processName)
	}
	return "", fmt.Errorf("resolve run for %q: %w", processName, err)
}

func (s *DuckDBService) resolveBaselineRunID(processName, currentRunID, explicitRunID string) (string, error) {
	if explicitRunID != "" {
		return explicitRunID, nil
	}

	var baselineRunID string
	err := s.db.QueryRow(`
		SELECT run_id
		FROM runs
		WHERE process_name = ? AND run_id <> ?
		ORDER BY started_at DESC
		LIMIT 1
	`, processName, currentRunID).Scan(&baselineRunID)
	if err == nil {
		return baselineRunID, nil
	}
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("no baseline run found for process %q", processName)
	}
	return "", err
}

func parseFields(fieldsJSON string) map[string]string {
	if strings.TrimSpace(fieldsJSON) == "" {
		return map[string]string{}
	}

	fields := map[string]string{}
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return map[string]string{}
	}
	return fields
}

func likeNeedle(query string) string {
	escaped := strings.ToLower(query)
	escaped = strings.ReplaceAll(escaped, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	return "%" + escaped + "%"
}

func pctDelta(baseline, current int64) float64 {
	if baseline == 0 {
		if current == 0 {
			return 0
		}
		return 100
	}
	return (float64(current-baseline) / float64(baseline)) * 100
}

func absf(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func normalizePath(path string) string {
	if path == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return path
	}
	return "/" + strings.TrimPrefix(filepath.Clean(path), "/")
}
