# THOR Lens

A forensic timeline viewer for THOR v11 audit trail JSONL logs.

## Project Overview

THOR Lens transforms large THOR audit files into an interactive timeline explorer. It uses:
- **Go backend** with DuckDB for fast Parquet queries
- **React frontend** with dark-themed timeline UI
- **SQLite** for mutable annotations (tags, comments, bookmarks)

## MCP Server

This project includes an MCP (Model Context Protocol) server that allows LLMs to query and analyze forensic timeline data programmatically.

### Configuration

**We use HTTP transport** (not STDIO) for flexibility. This allows switching cases without restarting Claude Code.

Config location: `.mcp.json` (project root)
```json
{
  "mcpServers": {
    "thor-lens": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp/sse"
    }
  }
}
```

### Workflow

1. **Start the server** and import or select a case in the browser:
   ```bash
   ./thorlens serve
   ```

   To open an existing case directly:
   ```bash
   ./thorlens serve --case ./cases/<name> --port 8080
   ```

2. **Import or open a case** - the MCP tools become available as soon as a case is active

3. **Switch cases** - use the case-name menu in the web UI to close the active
   case and return to the case selector (no server or Claude Code restart needed)

### When to Use the MCP Server

Use the thor-lens MCP tools when:
- Analyzing forensic timeline data from THOR scans
- Searching for suspicious events by score, time range, or object type
- Correlating events temporally or by entity
- Tagging and annotating events during investigation
- Building attack chain timelines

### Available MCP Tools

**Query & Search:**
- `search_events` - Search with filters (query, time range, object type, score, pagination)
- `get_event` - Get full event details by ID
- `get_events_by_ids` - Batch retrieve events
- `get_events_around_time` - Temporal correlation within time window
- `get_high_score_events` - Find suspicious activity (score > threshold)

**Case Information:**
- `get_case_info` - Case metadata, time range, event counts
- `get_object_type_counts` - Event counts by type (File, Process, etc.)
- `get_time_kind_counts` - Event counts by time kind (CREATED, MODIFIED, etc.)

**Aggregation & Analysis:**
- `get_time_buckets` - Time-bucketed event counts
- `get_buckets_by_type` - Time buckets with type breakdown
- `get_buckets_by_score` - Time buckets with score aggregations
- `get_filtered_counts` - Event counts with current filters applied
- `summarize_time_range` - Summary of events in a time range
- `find_related_events` - Find events related by entity or time proximity

**Tags:**
- `list_tags` - List all tags in the case
- `get_event_tags` - Get tags for a specific event
- `add_tag` - Add a tag to an event
- `remove_tag` - Remove a tag from an event
- `get_events_by_tags` - Find events with specific tags
- `bulk_add_tag` - Add a tag to multiple events at once

**Comments:**
- `add_comment` - Add a comment to an event
- `get_event_comments` - Get comments for an event

**Bookmarks:**
- `set_bookmark` - Bookmark an event
- `remove_bookmark` - Remove a bookmark
- `list_bookmarks` - List all bookmarks
- `get_bookmarked_events` - Get all bookmarked events

**Selections:**
- `create_selection` - Create a named event selection
- `list_selections` - List all selections
- `get_selection_events` - Get events in a selection
- `add_to_selection` - Add an event to a selection
- `remove_from_selection` - Remove an event from a selection
- `bulk_add_to_selection` - Add multiple events to a selection

**Exclusion Filters:**
- `add_exclusion_filter` - Add an exclusion filter
- `list_exclusion_filters` - List all exclusion filters
- `remove_exclusion_filter` - Remove an exclusion filter

### Example Workflows

**Find suspicious activity:**
```
1. get_case_info → understand the case scope
2. get_high_score_events → find events with high detection scores
3. find_related_events → correlate with nearby events
4. add_tag → mark as "suspicious" or "ioc"
```

**Investigate a time period:**
```
1. summarize_time_range → get overview of activity
2. search_events → filter by object type or entity
3. get_events_around_time → expand context
4. add_comment → record findings
```

## Project Structure

```
thor-lens/
├── cmd/thorlens/          # CLI entrypoint
├── internal/
│   ├── cli/               # CLI commands (import, serve)
│   ├── importer/          # JSONL → Parquet streaming import
│   ├── mcp/               # MCP server implementation
│   ├── server/            # HTTP API server
│   ├── storage/           # DuckDB + SQLite storage
│   └── timeline/          # Case metadata handling
├── web/                   # React frontend
└── cases/                 # Imported case data (Parquet + SQLite)
```

## Build & Run

```bash
make build              # Build frontend + backend
./thorlens serve
# Or use the explicit CLI workflow:
./thorlens import --log <file.jsonl> --case <name>
./thorlens serve --case ./cases/<name>
```
