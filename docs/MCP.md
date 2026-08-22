# THOR Lens MCP server

THOR Lens exposes the active forensic case through the Model Context Protocol
(MCP). Clients can inspect normalized evidence, correlate events, and manage
case annotations without using the web UI.

## Start a case-enabled server

Open a case directly:

```bash
./thorlens serve --case ./cases/mycase --port 8080
```

Or start the case selector and activate a saved or newly imported case in the
browser:

```bash
./thorlens serve
```

MCP routes return a no-active-case error until a case is open. Closing a case
releases its MCP handler; opening another case makes the same configured route
serve the new case.

## Transports

### Streamable HTTP

Streamable HTTP is the preferred transport. The default endpoint is:

```text
http://127.0.0.1:8080/mcp
```

Example project-level `.mcp.json`:

```json
{
  "mcpServers": {
    "thor-lens": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp"
    }
  }
}
```

`--mcp-port <port>` moves MCP to a separate port. `--mcp-port 0` disables MCP
while leaving the web application running.

### SSE compatibility

Older clients can use the compatibility transport:

- `GET /mcp/sse` opens the event stream.
- `POST /mcp/message?sessionId=...` sends messages for that stream.
- `POST /mcp/sse` is accepted as a Streamable HTTP compatibility alias.

Prefer `/mcp` for new client configurations.

### Stdio

Stdio mode requires an existing case and does not start the web server:

```bash
./thorlens serve --case ./cases/mycase --mcp-stdio
```

Example client configuration:

```json
{
  "mcpServers": {
    "thor-lens": {
      "command": "/absolute/path/to/thorlens",
      "args": [
        "serve",
        "--case",
        "/absolute/path/to/cases/mycase",
        "--mcp-stdio"
      ]
    }
  }
}
```

## Tool conventions

- Timestamps use ISO 8601/RFC 3339. Returned timestamps are normalized to UTC.
- Event IDs are 16-character lowercase hexadecimal strings. Always use an
  exact ID returned by a query tool.
- Score filters are inclusive and use the range `0..100`.
- Query tools apply saved exclusion filters where noted by their contract.
- List results normally default to 100 and are capped at 500.
- `get_events_by_ids` accepts at most 50 IDs; bulk mutation tools accept at
  most 100 IDs.
- `search_events` and `get_high_score_events` expose `has_more` and
  `next_offset` for pagination.
- Untimed evidence uses `time_kind: UNTIMED` and `ts_precision: none`. Use
  `include_untimed: true` when a range-filtered search must retain it.

## Tool reference

Parameters shown in braces are optional. Array parameters are written as
`name[]`.

### Case and schema

| Tool | Parameters | Result |
|---|---|---|
| `get_case_info` | none | Case name, primary source file, import/tool metadata, time range, row counts, object-type counts, skipped files, and import-diagnostic metadata. |
| `get_object_type_counts` | none | Event counts grouped by `object_type`. |
| `get_time_kind_counts` | none | Event counts grouped by `time_kind`. |
| `get_hostname_counts` | none | Event counts grouped by non-empty hostname. |
| `get_schema` | none | The normalized timeline columns exposed by the active case. |
| `get_top_entities` | `{object_type, min_score, limit}` | Frequent non-empty entities, optionally filtered by type and score. Default limit: 25; maximum: 200. |

### Event queries

| Tool | Parameters | Result |
|---|---|---|
| `search_events` | `{query, from, to, object_type, time_kinds, min_score, max_score, include_untimed, hostname, limit, offset}` | Paginated event summaries with annotation state. `time_kinds` is comma-separated. Search covers object IDs, titles, entities, raw objects, and source/reference paths. |
| `get_event` | `event_id` | Full event detail, raw object/reason/reference/record JSON, attributed tags and comments, bookmarks, and current human case disposition. |
| `get_events_by_ids` | `event_ids[]` | Full details for up to 50 IDs plus a `not_found` list. |
| `get_events_around_time` | `timestamp` or `event_id`, `{window_minutes, limit}` | A balanced chronological neighborhood around a timestamp. An event pivot is included and must be timed. Default window: 30 minutes in each direction; default limit: 50. |
| `get_high_score_events` | `{min_score, limit, offset}` | Paginated events at or above the threshold. Default threshold: 50. |
| `get_events_by_tags` | `tags[]`, `{logic, limit}` | Events matching any (`or`, default) or all (`and`) supplied tags. |
| `get_bookmarked_events` | `{limit}` | Full event summaries for bookmarked events, with total and truncation state. |

`max_score: 0` is useful for explicitly retrieving unscored evidence. When
both `min_score` and `max_score` are supplied, the minimum must not exceed the
maximum.

### Aggregation

| Tool | Parameters | Result |
|---|---|---|
| `get_time_buckets` | `{bucket, from, to, object_type}` | Event counts by time bucket. |
| `get_buckets_by_type` | `{bucket, from, to}` | Time buckets broken down by object type. |
| `get_buckets_by_score` | `{bucket, from, to}` | Count, sum, and maximum score by time bucket. |
| `get_filtered_counts` | `{from, to}` | Object-type and time-kind counts for the range. |

Supported MCP bucket sizes are `minute`, `hour`, `day`, `week`, and `month`;
the default is `hour`.

### Investigation helpers

| Tool | Parameters | Result |
|---|---|---|
| `find_related_events` | `event_id`, `{time_window_minutes, limit}` | Separate reference, entity, and temporal matches. Reference matches include their match types and whether the relationship is direct. Default window: 60 minutes; default limit: 50. |
| `get_log_line_neighborhood` | `event_id`, `{radius, limit, include_pivot}` | Nearby log-line evidence from the same source origin, ordered by line distance rather than time. Default radius: 20 lines; maximum: 10,000. Default limit: 50. |
| `summarize_time_range` | `from, to` | Counts, score statistics, and notable events in a time range. |
| `get_file_activity` | `{query, from, to, min_score, limit}` | File-event search. |
| `get_process_activity` | `{query, from, to, min_score, limit}` | Process and process-start search. |
| `get_registry_activity` | `{query, from, to, min_score, limit}` | Registry-key and registry-value search. |

`find_related_events` can correlate references for untimed evidence.
`get_log_line_neighborhood` requires a `log line` event with a valid
`object.line_index` and a source-origin reference; it is the preferred way to
reconstruct neighboring source lines when timestamps are missing or unreliable.

### Tags and comments

| Tool | Parameters | Result or effect |
|---|---|---|
| `list_tags` | none | All tag names with usage counts. |
| `get_event_tags` | `event_id` | Tags and their human/agent category and provenance. |
| `add_tag` | `event_id, tag`, `{category}` | Adds a tag. MCP defaults the category to `agent`. |
| `remove_tag` | `event_id, tag` | Removes the agent-category copy of the tag. |
| `bulk_add_tag` | `event_ids[], tag`, `{category}` | Adds one tag to up to 100 events; invalid or missing IDs are reported. |
| `get_event_comments` | `event_id` | Comments with category and provenance. |
| `add_comment` | `event_id, comment` | Adds an agent comment. |

`add_tag` accepts `category: human` for an explicitly human-authored caller;
ordinary MCP and worker mutations should remain `agent` so the UI can preserve
attribution. `bulk_add_tag` does not accept structured provenance and is not the
right mutation path for score-shadow findings.

### Bookmarks

| Tool | Parameters | Result or effect |
|---|---|---|
| `list_bookmarks` | none | Bookmarked event IDs. |
| `set_bookmark` | `event_id`, `{label}` | Adds or updates an agent bookmark. |
| `remove_bookmark` | `event_id` | Removes the agent-category bookmark, leaving any analyst bookmark intact. |

### Selections

| Tool | Parameters | Result or effect |
|---|---|---|
| `list_selections` | none | Named selections and their IDs. |
| `create_selection` | `name` | Creates a uniquely named selection. |
| `get_selection_events` | `selection_id` | Event IDs in a selection. |
| `add_to_selection` | `selection_id, event_id` | Adds one event. |
| `remove_from_selection` | `selection_id, event_id` | Removes one event. |
| `bulk_add_to_selection` | `selection_id, event_ids[]` | Adds up to 100 events. |

### Exclusion filters

| Tool | Parameters | Result or effect |
|---|---|---|
| `list_exclusion_filters` | none | Saved patterns and IDs. |
| `add_exclusion_filter` | `pattern`, `{filter_type}` | Adds an `entity` filter (default) or `path` filter. |
| `remove_exclusion_filter` | `id` | Removes a saved filter. |

Exclusion filters hide matching evidence from ordinary searches. Treat them as
case state, not as a harmless display-only preference.

### Atomic agent annotation bundle

`apply_agent_annotation_bundle` commits one or more agent tags, exactly one
comment, an optional bookmark, and full provenance in a single transaction. It
is the fail-closed mutation path for a verified score-shadow child.

Required arguments:

| Argument | Requirement |
|---|---|
| `event_id` | Child event being annotated. It must differ from the seed. |
| `tags[]` | One or more agent tags. |
| `comment` | Concise factual analyst-facing comment. |
| `run_id`, `scenario_id` | Durable worker attribution. |
| `seed_event_id`, `parent_event_id` | Root seed and immediate lineage parent. |
| `relationship`, `relation_type` | Verified factual relationship and its machine-readable type. |
| `evidence_event_ids[]` | Must include the child, seed, and parent IDs. |
| `candidate_family` | Candidate-harvest family. |
| `severity` | `medium`, `high`, or `critical`. |
| `disposition` | `suspicious` or `malicious`. |
| `gate_version` | `score-shadow-v1`. |
| `reason` | Concise internal reason for the mutation. |

Optional arguments are `bookmark` and `bookmark_label`. Mutation-safe relation
types are `direct_reference`, `same_object`, `same_source_log`,
`shared_artifact_path`, `same_entity`, and `tool_artifact`. Temporal-only,
generic, or unverified relationships are rejected.

## Annotation provenance

`add_tag`, `add_comment`, and `set_bookmark` also accept these optional
provenance fields:

```text
run_id, scenario_id, seed_event_id, parent_event_id, relationship,
relation_type, evidence_event_ids, candidate_family, severity, disposition,
gate_version, reason
```

If any provenance is supplied, both `run_id` and `scenario_id` are required.
Individual mutations must not use `gate_version: score-shadow-v1`; that gate
requires `apply_agent_annotation_bundle` so tag/comment/bookmark state cannot be
partially written.

## Resource

`case://info` returns the active case metadata as `application/json`. It is the
resource equivalent of `get_case_info`.

## Errors

Tool payloads are JSON. Failed tool results always include `error` and may add
context such as `details`, `hint`, `event_id`, `invalid_ids`, or
`not_found_ids`:

```json
{
  "error": "Invalid event_id",
  "event_id": "example",
  "hint": "Use an exact event_id returned by a query tool."
}
```

## Suggested investigation flow

1. Call `get_case_info` and the count tools to establish scope.
2. Use `get_high_score_events`, `search_events`, or an activity helper to find
   bounded pivots.
3. Read exact evidence with `get_event` or `get_events_by_ids`.
4. Correlate with `find_related_events`, `get_events_around_time`, or
   `get_log_line_neighborhood` as appropriate.
5. Apply only evidence-backed annotations and preserve agent provenance.

See the [main README](../README.md) for application setup and
[`agents/scenarios.md`](agents/scenarios.md) for worker execution.
