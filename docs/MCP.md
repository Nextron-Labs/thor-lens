# THOR Lens MCP Server

This document describes the Model Context Protocol (MCP) server implementation for THOR Lens, enabling LLM tools like Claude Code to query and analyze forensic timeline data.

## Overview

The MCP server exposes THOR Lens functionality through a standardized protocol, allowing LLMs to:
- Search and filter timeline events
- Analyze detection scores and suspicious activity
- Correlate events by time or entity
- Manage annotations (tags, comments, bookmarks)
- Build investigation workflows

## Transport Options

### HTTP (Recommended)

```bash
./thorlens serve --case ./cases/mycase --port 8080
```

THOR Lens exposes the standard, stateless Streamable HTTP transport at
`http://localhost:8080/mcp`. Configure it in the project-level `.mcp.json`:

```json
{
  "mcpServers": {
    "thor-lens": {
      "type": "http",
      "url": "http://localhost:8080/mcp"
    }
  }
}
```

Compatibility endpoints for clients that still use the older SSE transport are
also available:

- `GET /mcp/sse` establishes the SSE connection.
- `POST /mcp/message?sessionId=...` sends messages for that connection.
- `POST /mcp/sse` is accepted as a compatibility alias for Streamable HTTP.

### STDIO

For a client that requires a child process instead of HTTP, start the server
with STDIO transport:

```bash
./thorlens serve --case ./cases/mycase --mcp-stdio
```

```json
{
  "mcpServers": {
    "thor-lens": {
      "command": "/path/to/thorlens",
      "args": ["serve", "--case", "/path/to/cases/mycase", "--mcp-stdio"]
    }
  }
}
```

## Tool Reference

### Query Tools

#### `search_events`
Search timeline events with comprehensive filtering.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `query` | string | No | Text search on object ID, title, entity, raw object data, and source/reference paths |
| `from` | string | No | Start timestamp (ISO 8601) |
| `to` | string | No | End timestamp (ISO 8601) |
| `object_type` | string | No | Filter by object type |
| `time_kinds` | string | No | Comma-separated time kinds |
| `min_score` | number | No | Minimum detection score (0-100) |
| `hostname` | string | No | Filter by hostname |
| `limit` | number | No | Max results (default 100, max 500) |
| `offset` | number | No | Pagination offset |

#### `get_event`
Get full details of a specific event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID to retrieve |

#### `get_events_by_ids`
Get multiple events by their IDs (max 50).

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_ids` | array | Yes | Array of event IDs |

#### `get_events_around_time`
Get a bounded temporal neighborhood around an event or timestamp. The pivot
event is always included when `event_id` is used. Under a dense result limit,
the nearest events before and after the center are selected fairly, then
returned in chronological order. The response includes `total` and `has_more`.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `timestamp` | string | One of `timestamp` or `event_id` | Center timestamp (ISO 8601). If supplied with `event_id`, it must match that event. |
| `event_id` | string | One of `timestamp` or `event_id` | Event to use as the center and guaranteed pivot |
| `window_minutes` | number | No | Window size in each direction (default 30) |
| `limit` | number | No | Max results (default 50) |

#### `get_hostname_counts`
Get event counts grouped by hostname.

No parameters required.

#### `get_high_score_events`
Get events with high detection scores.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `min_score` | number | No | Score threshold (default 50) |
| `limit` | number | No | Max results (default 100) |
| `offset` | number | No | Pagination offset (default 0) |

The response includes `has_more` and, when another page exists,
`next_offset`.

### Case Information Tools

#### `get_case_info`
Get case metadata including name, source file, time range, and event counts.

No parameters required.

#### `get_object_type_counts`
Get event counts grouped by object type.

No parameters required.

#### `get_time_kind_counts`
Get event counts grouped by time kind.

No parameters required.

### Aggregation Tools

#### `get_time_buckets`
Get event counts bucketed by time.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `bucket` | string | No | Size: minute, hour, day, week, month |
| `from` | string | No | Start timestamp |
| `to` | string | No | End timestamp |
| `object_type` | string | No | Filter by type |

#### `get_buckets_by_type`
Get time buckets with per-type breakdown.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `bucket` | string | No | Bucket size |
| `from` | string | No | Start timestamp |
| `to` | string | No | End timestamp |

#### `get_buckets_by_score`
Get time buckets with score aggregations.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `bucket` | string | No | Bucket size |
| `from` | string | No | Start timestamp |
| `to` | string | No | End timestamp |

#### `get_filtered_counts`
Get object type and time kind counts for a time range.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `from` | string | No | Start timestamp |
| `to` | string | No | End timestamp |

### Analysis Tools

#### `get_schema`
Get the normalized timeline-event schema exposed by THOR Lens.

No parameters required.

#### `get_top_entities`
Get the most frequent non-empty entities.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `object_type` | string | No | Filter by object type |
| `min_score` | number | No | Minimum detection score |
| `limit` | number | No | Max results (default 25, max 200) |

#### `find_related_events`
Find events related by direct/reverse references, shared object IDs, shared
reference targets, entity match, or temporal proximity. Reference correlation
also works for untimed evidence. Results are returned in
`reference_matches`, `entity_matches`, and `temporal_matches`; reference
matches include `match_types` and a `direct` flag.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | Source event ID |
| `time_window_minutes` | number | No | Window for temporal correlation (default 60) |
| `limit` | number | No | Max results (default 50) |

#### `summarize_time_range`
Get a summary including counts, score stats, and notable events.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `from` | string | Yes | Start timestamp |
| `to` | string | Yes | End timestamp |

#### `get_file_activity`
Search file events with optional text, time, and score filters.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `query` | string | No | Search title, entity, and raw object |
| `from` | string | No | Start timestamp |
| `to` | string | No | End timestamp |
| `min_score` | number | No | Minimum detection score |
| `limit` | number | No | Max results (default 100, max 500) |

#### `get_process_activity`
Search process and process-start events. Parameters are the same as
`get_file_activity`.

#### `get_registry_activity`
Search registry-key and registry-value events. Parameters are the same as
`get_file_activity`.

### Tag Tools

#### `list_tags`
List all tags with usage counts.

#### `get_event_tags`
Get tags for a specific event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID |

#### `add_tag`
Add a tag to an event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID |
| `tag` | string | Yes | Tag to add |

#### `remove_tag`
Remove a tag from an event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID |
| `tag` | string | Yes | Tag to remove |

#### `get_events_by_tags`
Get events matching specified tags.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `tags` | array | Yes | Tags to search for |
| `logic` | string | No | 'or' (any) or 'and' (all) |
| `limit` | number | No | Max results |

#### `bulk_add_tag`
Add a tag to multiple events (max 100).

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_ids` | array | Yes | Event IDs to tag |
| `tag` | string | Yes | Tag to add |

### Comment Tools

#### `get_event_comments`
Get all comments for an event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID |

#### `add_comment`
Add a comment to an event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | The event ID |
| `comment` | string | Yes | Comment text |

### Bookmark Tools

#### `list_bookmarks`
List all bookmarked event IDs.

#### `get_bookmarked_events`
Get full details of bookmarked events.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `limit` | number | No | Max results |

#### `set_bookmark`
Bookmark an event.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | Event ID to bookmark |
| `label` | string | No | Optional label |

#### `remove_bookmark`
Remove a bookmark.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `event_id` | string | Yes | Event ID to unbookmark |

### Selection Tools

Selections are named groups of events for organizing investigations.

#### `list_selections`
List all named selections.

#### `create_selection`
Create a new selection.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `name` | string | Yes | Unique selection name |

#### `get_selection_events`
Get event IDs in a selection.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `selection_id` | number | Yes | Selection ID |

#### `add_to_selection`
Add an event to a selection.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `selection_id` | number | Yes | Selection ID |
| `event_id` | string | Yes | Event ID to add |

#### `remove_from_selection`
Remove an event from a selection.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `selection_id` | number | Yes | Selection ID |
| `event_id` | string | Yes | Event ID to remove |

#### `bulk_add_to_selection`
Add multiple events to a selection (max 100).

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `selection_id` | number | Yes | Selection ID |
| `event_ids` | array | Yes | Event IDs to add |

### Exclusion Filter Tools

Exclusion filters hide matching events from search results.

#### `list_exclusion_filters`
List all exclusion patterns.

#### `add_exclusion_filter`
Add an exclusion pattern.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `pattern` | string | Yes | Pattern to exclude |
| `filter_type` | string | No | 'entity' or 'path' |

#### `remove_exclusion_filter`
Remove an exclusion filter.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `id` | number | Yes | Filter ID to remove |

## Resources

The MCP server also exposes resources that can be read directly:

### `case://info`
Returns case metadata as JSON. Equivalent to `get_case_info` tool.

## Limits

| Limit | Value |
|-------|-------|
| Default result limit | 100 |
| Maximum result limit | 500 |
| Max bulk items | 100 |
| Max event IDs per batch | 50 |

## Example: Client Integration

1. Start THOR Lens with the case you want to investigate:

```bash
./thorlens serve --case ./cases/investigation --port 8080
```

2. Create `.mcp.json` in your project:

```json
{
  "mcpServers": {
    "thor-lens": {
      "type": "http",
      "url": "http://localhost:8080/mcp"
    }
  }
}
```

3. Restart or reconnect the MCP client.

4. The client can now query the timeline:

```
"Show me all high-score events from yesterday"
"Find events related to this suspicious process"
"Tag all these events as 'lateral-movement'"
```

## Error Handling

All tools return JSON responses. Errors include:
```json
{
  "error": "Error message",
  "details": "Additional information",
  "hint": "Suggested fix"
}
```

## See Also

- [MCP Specification](https://modelcontextprotocol.io/)
- [THOR Lens README](../README.md)
