# MCP Tools v1 (DB/query-layer only)

Run server:

```bash
ascii mcp
```

Transport: stdio JSON-RPC with Content-Length framing.

## Implemented methods

- `initialize`
- `ping`
- `tools/list`
- `tools/call`

## Read-only tools

- `ascii_status_overview`
- `ascii_recent_issues`
- `ascii_inspect_dedup_key`
- `ascii_keyword_search`
- `ascii_source_hotspots`
- `ascii_time_window_summary`

All tool handlers call `internal/query.Service` methods backed by DuckDB.
No MCP handler reads ring buffers.
