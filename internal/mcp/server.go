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
			_ = s.writeError(nil, -32700, "parse error")
			continue
		}

		if len(req.ID) == 0 {
			_ = s.handleNotification(req)
			continue
		}
		if err := s.handleRequest(req); err != nil {
			_ = s.writeError(req.ID, -32000, err.Error())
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
			"protocolVersion": "2025-03-26",
			"serverInfo": map[string]any{
				"name":    "ascii",
				"version": "0.1.0",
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
		return s.writeError(req.ID, -32601, "method not found")
	}
}

func (s *Server) handleToolCall(req rpcRequest) error {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return s.writeError(req.ID, -32602, "invalid params")
	}

	var result any
	var err error
	switch p.Name {
	case "ascii_status_overview":
		result, err = s.callStatusOverview(p.Arguments)
	case "ascii_recent_issues":
		result, err = s.callRecentIssues(p.Arguments)
	case "ascii_inspect_dedup_key":
		result, err = s.callInspectDedupKey(p.Arguments)
	case "ascii_keyword_search":
		result, err = s.callKeywordSearch(p.Arguments)
	case "ascii_source_hotspots":
		result, err = s.callSourceHotspots(p.Arguments)
	case "ascii_time_window_summary":
		result, err = s.callTimeWindowSummary(p.Arguments)
	default:
		return s.writeError(req.ID, -32601, "unknown tool")
	}
	if err != nil {
		return s.writeError(req.ID, -32010, err.Error())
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

func (s *Server) callStatusOverview(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	return s.service.StatusOverview(query.StatusOverviewRequest{ProcessName: process, RunID: runID})
}

func (s *Server) callRecentIssues(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	level, _ := optionalString(args, "level_min")
	limit, _ := optionalInt(args, "limit")
	return s.service.RecentIssues(query.RecentIssuesRequest{ProcessName: process, RunID: runID, LevelMin: level, Limit: limit})
}

func (s *Server) callInspectDedupKey(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	dk, err := requiredString(args, "dedup_key")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	limit, _ := optionalInt(args, "limit_events")
	return s.service.InspectDedupKey(query.InspectDedupKeyRequest{ProcessName: process, RunID: runID, DedupKey: dk, LimitEvents: limit})
}

func (s *Server) callKeywordSearch(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	q, err := requiredString(args, "query")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	limit, _ := optionalInt(args, "limit")
	return s.service.KeywordSearch(query.KeywordSearchRequest{ProcessName: process, RunID: runID, Query: q, Limit: limit})
}

func (s *Server) callSourceHotspots(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	level, _ := optionalString(args, "level_min")
	limit, _ := optionalInt(args, "limit")
	return s.service.SourceHotspots(query.SourceHotspotsRequest{ProcessName: process, RunID: runID, LevelMin: level, Limit: limit})
}

func (s *Server) callTimeWindowSummary(args map[string]any) (any, error) {
	process, err := requiredString(args, "process_name")
	if err != nil {
		return nil, err
	}
	runID, _ := optionalString(args, "run_id")
	since := time.Now().Add(-5 * time.Minute)
	if v, ok := args["since"]; ok {
		if s, ok := v.(string); ok && s != "" {
			if parsed, err := time.Parse(time.RFC3339, s); err == nil {
				since = parsed
			}
		}
	}
	return s.service.TimeWindowSummary(query.TimeWindowSummaryRequest{ProcessName: process, RunID: runID, Since: since})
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
	return s.write(rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *Server) writeError(id json.RawMessage, code int, message string) error {
	return s.write(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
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

func toolDefs() []map[string]any {
	return []map[string]any{
		{
			"name":        "ascii_status_overview",
			"description": "Get process run status summary, counts, and top components.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_recent_issues",
			"description": "Get recent warning/error issue groups from deduplicated store.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"level_min":    map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_inspect_dedup_key",
			"description": "Inspect one deduplicated issue key and fetch recent matching events.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"dedup_key":    map[string]any{"type": "string"},
					"limit_events": map[string]any{"type": "integer"},
				},
				"required": []string{"process_name", "dedup_key"},
			},
		},
		{
			"name":        "ascii_keyword_search",
			"description": "Search canonical events by keyword across message/component/source/fields.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"query":        map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name", "query"},
			},
		},
		{
			"name":        "ascii_source_hotspots",
			"description": "Find top source file/function hotspots by event count.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"level_min":    map[string]any{"type": "string"},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"process_name"},
			},
		},
		{
			"name":        "ascii_time_window_summary",
			"description": "Summarize event levels and top keys since an RFC3339 timestamp.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"process_name": map[string]any{"type": "string"},
					"run_id":       map[string]any{"type": "string"},
					"since":        map[string]any{"type": "string"},
				},
				"required": []string{"process_name"},
			},
		},
	}
}
