package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/bo/ascii/internal/query"
)

const (
	rpcParseError      = -32700
	rpcMethodNotFound  = -32601
	rpcInvalidParams   = -32602
	rpcServerError     = -32000
	rpcToolError       = -32010
	mcpProtocolVersion = "2025-03-26"
	serverName         = "ascii"
	serverVersion      = "0.1.0"
	jsonrpcVersion     = "2.0"
)

type Server struct {
	service query.Service
	in      *bufio.Reader
	out     io.Writer
}

func NewServer(service query.Service, in io.Reader, out io.Writer) *Server {
	return &Server{service: service, in: bufio.NewReader(in), out: out}
}

func (s *Server) Run() error {
	for {
		payload, err := readMessage(s.in)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		var req rpcRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			_ = s.writeError(nil, rpcParseError, "parse error")
			continue
		}

		if len(req.ID) == 0 {
			_ = s.handleNotification(req)
			continue
		}
		if err := s.handleRequest(req); err != nil {
			_ = s.writeError(req.ID, rpcServerError, err.Error())
		}
	}
}

func (s *Server) handleNotification(req rpcRequest) error {
	if req.Method == "notifications/initialized" {
		return nil
	}
	return nil
}

func (s *Server) handleRequest(req rpcRequest) error {
	switch req.Method {
	case "initialize":
		return s.writeResult(req.ID, map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"serverInfo": map[string]any{
				"name":    serverName,
				"version": serverVersion,
			},
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
		})
	case "ping":
		return s.writeResult(req.ID, map[string]any{})
	case "tools/list":
		return s.writeResult(req.ID, map[string]any{"tools": toolDefs()})
	case "tools/call":
		return s.handleToolCall(req)
	default:
		return s.writeError(req.ID, rpcMethodNotFound, "method not found")
	}
}

func (s *Server) handleToolCall(req rpcRequest) error {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return s.writeError(req.ID, rpcInvalidParams, "invalid params")
	}

	var result any
	var err error
	switch p.Name {
	case "ascii_logs":
		result, err = s.callLogs(p.Arguments)
	case "ascii_logs_inspect":
		result, err = s.callLogsInspect(p.Arguments)
	case "ascii_logs_around":
		result, err = s.callLogsAround(p.Arguments)
	case "ascii_diff_runs":
		result, err = s.callDiffRuns(p.Arguments)
	case "ascii_diff_windows":
		result, err = s.callDiffWindows(p.Arguments)
	case "ascii_profile":
		result, err = s.callProfile(p.Arguments)
	case "ascii_profile_diff":
		result, err = s.callProfileDiff(p.Arguments)
	case "ascii_status":
		result, err = s.callStatus(p.Arguments)
	default:
		return s.writeError(req.ID, rpcMethodNotFound, "unknown tool")
	}
	if err != nil {
		return s.writeError(req.ID, rpcToolError, err.Error())
	}

	b, _ := json.Marshal(result)
	return s.writeResult(req.ID, map[string]any{
		"content": []map[string]any{{
			"type": "text",
			"text": string(b),
		}},
		"structuredContent": result,
	})
}

func (s *Server) callLogs(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	sourceFunc, _ := optionalString(args, "source_func")
	search, _ := optionalString(args, "search")
	limit, _ := optionalInt(args, "limit")
	levels, _ := optionalCSV(args, "levels")
	components, _ := optionalCSV(args, "components")
	since := time.Time{}
	if d, ok := optionalDuration(args, "last"); ok {
		since = time.Now().Add(-d)
	}
	return s.service.LogsAggregated(query.LogsAggregatedRequest{
		ProcessName: process,
		RunID:       runID,
		Levels:      levels,
		Components:  components,
		SourceFunc:  sourceFunc,
		Search:      search,
		Since:       since,
		Limit:       limit,
	})
}

func (s *Server) callLogsInspect(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	dedupKey, err := requiredString(args, "dedup_key")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	limit, _ := optionalInt(args, "limit")
	return s.service.LogsInspect(query.LogsInspectRequest{ProcessName: process, RunID: runID, DedupKey: dedupKey, Limit: limit})
}

func (s *Server) callLogsAround(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	dedupKey, err := requiredString(args, "dedup_key")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	window, _ := optionalInt(args, "window_seconds")
	return s.service.LogsAround(query.LogsAroundRequest{ProcessName: process, RunID: runID, DedupKey: dedupKey, WindowSeconds: window})
}

func (s *Server) callDiffRuns(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	component, err := requiredString(args, "component")
	if err != nil {
		return nil, err
	}
	currentRunID, _ := optionalString(args, "current_run_id")
	baselineRunID, _ := optionalString(args, "baseline_run_id")
	return s.service.DiffRuns(query.DiffRunsRequest{
		ProcessName:   process,
		Component:     component,
		CurrentRunID:  currentRunID,
		BaselineRunID: baselineRunID,
	})
}

func (s *Server) callDiffWindows(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	component, err := requiredString(args, "component")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	window := time.Hour
	if d, ok := optionalDuration(args, "window"); ok {
		window = d
	}
	return s.service.DiffWindows(query.DiffWindowsRequest{ProcessName: process, RunID: runID, Component: component, Window: window})
}

func (s *Server) callProfile(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	sourceFunc, _ := optionalString(args, "source_func")
	sortBy, _ := optionalString(args, "sort")
	limit, _ := optionalInt(args, "limit")
	since := time.Time{}
	if d, ok := optionalDuration(args, "last"); ok {
		since = time.Now().Add(-d)
	}
	return s.service.ProfileStats(query.ProfileStatsRequest{
		ProcessName: process,
		RunID:       runID,
		SourceFunc:  sourceFunc,
		SortBy:      sortBy,
		Since:       since,
		Limit:       limit,
	})
}

func (s *Server) callProfileDiff(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	currentRunID, _ := optionalString(args, "current_run_id")
	baselineRunID, _ := optionalString(args, "baseline_run_id")
	sourceFunc, _ := optionalString(args, "source_func")
	limit, _ := optionalInt(args, "limit")
	return s.service.ProfileDiff(query.ProfileDiffRequest{
		ProcessName:   process,
		CurrentRunID:  currentRunID,
		BaselineRunID: baselineRunID,
		SourceFunc:    sourceFunc,
		Limit:         limit,
	})
}

func (s *Server) callStatus(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	return s.service.StatusOverview(query.StatusOverviewRequest{ProcessName: process, RunID: runID})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) writeResult(id json.RawMessage, result any) error {
	return s.write(rpcResponse{JSONRPC: jsonrpcVersion, ID: id, Result: result})
}

func (s *Server) writeError(id json.RawMessage, code int, message string) error {
	return s.write(rpcResponse{JSONRPC: jsonrpcVersion, ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (s *Server) write(resp rpcResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(b))
	if err != nil {
		return err
	}
	_, err = s.out.Write(b)
	return err
}

func readMessage(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(parts[0]), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil {
				return nil, err
			}
			contentLength = n
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("missing content-length")
	}
	buf := make([]byte, contentLength)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func requiredString(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok {
		return "", fmt.Errorf("missing required argument: %s", key)
	}
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("invalid argument %s", key)
	}
	return s, nil
}

func optionalString(args map[string]any, key string) (string, bool) {
	v, ok := args[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	return s, true
}

func optionalInt(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

func optionalDuration(args map[string]any, key string) (time.Duration, bool) {
	v, ok := optionalString(args, key)
	if !ok || strings.TrimSpace(v) == "" {
		return 0, false
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, false
	}
	return d, true
}

func optionalCSV(args map[string]any, key string) ([]string, bool) {
	v, ok := optionalString(args, key)
	if !ok || strings.TrimSpace(v) == "" {
		return nil, false
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

func toolDefs() []map[string]any {
	return []map[string]any{
		{
			"name":        "ascii_logs",
			"description": "Query aggregated logs with optional filters.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"levels":       map[string]any{"type": "string", "description": "comma-separated levels"},
					"components":   map[string]any{"type": "string", "description": "comma-separated components"},
					"source_func":  map[string]any{"type": "string"},
					"search":       map[string]any{"type": "string"},
					"last":         map[string]any{"type": "string", "description": "Go duration"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_logs_inspect",
			"description": "Inspect one dedup key and fetch recent matching events.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"dedup_key":    map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name", "dedup_key"},
			},
		},
		{
			"name":        "ascii_logs_around",
			"description": "Fetch events around the latest matching dedup event.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name":   map[string]any{"type": "string"},
					"run_id":         map[string]any{"type": "string"},
					"dedup_key":      map[string]any{"type": "string"},
					"window_seconds": map[string]any{"type": "integer"},
				},
				"required": []string{"process_name", "dedup_key"},
			},
		},
		{
			"name":        "ascii_diff_runs",
			"description": "Diff one component across runs.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name":    map[string]any{"type": "string"},
					"component":       map[string]any{"type": "string"},
					"current_run_id":  map[string]any{"type": "string"},
					"baseline_run_id": map[string]any{"type": "string"},
				},
				"required": []string{"process_name", "component"},
			},
		},
		{
			"name":        "ascii_diff_windows",
			"description": "Diff one component across adjacent windows in a run.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"component":    map[string]any{"type": "string"},
					"window":       map[string]any{"type": "string", "description": "Go duration"},
				},
				"required": []string{"process_name", "component"},
			},
		},
		{
			"name":        "ascii_profile",
			"description": "Query profile aggregates.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"source_func":  map[string]any{"type": "string"},
					"sort":         map[string]any{"type": "string"},
					"last":         map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_profile_diff",
			"description": "Diff profile aggregates across runs.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name":    map[string]any{"type": "string"},
					"current_run_id":  map[string]any{"type": "string"},
					"baseline_run_id": map[string]any{"type": "string"},
					"source_func":     map[string]any{"type": "string"},
					"limit":           map[string]any{"type": "integer"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_status",
			"description": "Get status overview for a process run.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
				},
				"required": []string{"process_name"},
			},
		},
	}
}
