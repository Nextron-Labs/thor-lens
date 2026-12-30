# HTTP API

The web interface uses this local HTTP API at `http://127.0.0.1:8080`. The
MCP endpoint is described in [MCP.md](MCP.md).

## Conventions

| Topic | Rule |
|-------|------|
| Checks | Every request passes the [request checks](#request-checks) first. |
| Errors | The status and `{"error": "<message>"}`. |
| `500` | Says what failed and, if you can fix the cause, why: `Failed to add tag: the disk is full`. Such causes: a full disk, a lock another program holds on the case database, a read-only, missing, damaged or unreadable file, a case database a newer build wrote. The underlying error can hold SQL and paths, so it goes to the server log with method and path. Read the status, not the wording. An answer that cannot be encoded as JSON (a NaN) is a `500` too. |
| Body | JSON, at most 1 MiB (else `413`), read before the queries and within 30 seconds (else `400`). The answer is sent once the queries are done. |
| Unknown route | With a case open: unknown `/api` path `404`, unsupported method `405` with `Allow`, both with the JSON body. |
| Agent store | If it cannot be opened, every `/api/agents/...` route answers `503`; the server log says why. |
| Query parameters | `/api/events`, `/api/filtered-counts`, `/api/buckets`, `/api/buckets-by-type` and `/api/buckets-by-score` answer `400` for one they do not read, listing those they accept. Paging and selection are for `/api/events` only. The histograms accept and ignore `include_untimed`, which the web UI always sends. |
| Time bounds | `from`, `to`, `min_date`, `max_date` (event list, filtered counts, histograms): RFC 3339 (without offset: UTC) or a date, from `1677-09-22T00:00:00Z` to `2262-04-11T23:47:16Z`, the timeline's range. Outside it: `400` naming the range. |
| Data version | A case request reads one version of the case data while it queries. Live publications wait for its queries, not for its client. |
| Case closed | Closing the case, opening another or stopping the service cancels running case requests (`503`, `{"error": "the case was closed while the request ran"}`) and MCP calls. A request still waiting for its client two seconds later (it stopped sending or reading) is disconnected. |
| Stale tab | `409` ([Closing a case](#closing-a-case-and-stale-tabs)). |
| Repeated add | An existing tag (`{"status": "ok", "created": false}`) or exclusion filter (its `id` and `"created": false`) stays unchanged. Do not undo such an add by removing it. |
| Large lists | Case summaries leave them out unless `include` asks ([Case summaries](#case-summaries)). |

Opening a case upgrades its `annotations.sqlite` to the current schema. An
older build then refuses the case instead of writing to it:

| Schema version | Holds | Refused by builds that support |
|----------------|-------|--------------------------------|
| 3 | Exclusion filter origin, deleted comments | Up to 2: `annotations.sqlite has schema version 3, but this THOR Lens build supports versions 0 to 2` |
| 4 | Tag merge records | Up to 3 |
| 5 | Muted rules | Up to 4 |
| 6 | Rules muted on one host | Up to 5 |

## Routes

### Cases and imports

| Route | What it does |
|-------|--------------|
| `GET /api/app-state` | Service and case state ([Case summaries](#case-summaries)). |
| `GET /api/access-token` | The access token ([Request checks](#request-checks)). |
| `GET /api/cases` | Stored cases ([Case list](#case-list)). |
| `GET /api/cases/{name}/system-info` | A case's scanned system and scan. |
| `GET /api/cases/{name}/removal-preview` | Saved work for the delete dialog ([Managing cases](../README.md#managing-cases)). |
| `POST /api/cases/{name}/activate`, `POST /api/case/close` | Opens or closes a case ([Closing a case](#closing-a-case-and-stale-tabs)). |
| `DELETE /api/cases/{name}` | Deletes a case. |
| `GET /api/operations` | Service operations (**Operations**). |
| `POST /api/imports` | Uploads files into a new case ([Imports](#imports)). |
| `GET /api/imports/{id}`, `…/diagnostics` | An import job; its diagnostics. |
| `POST /api/imports/{id}/cancel` | Cancels the import ([Import cancel](#import-cancel)). |

### Network ingestion

Details in [network-ingestion.md](network-ingestion.md#local-api).

| Route | What it does |
|-------|--------------|
| `GET /api/ingest` | Receiver status, always with its lists (`[]` when empty). |
| `POST /api/ingest/finalize`, `…/stop` | Finalizes the session; stops receiving without sealing. |
| `POST /api/ingest/scans/{scan_ref}/removal-preview`, `DELETE /api/ingest/scans/{scan_ref}` | Checks whether a scan can be removed; removes it. |
| `POST /api/ingest/health/acknowledge` | Acknowledges the session-level health causes the analyst saw ([Sender provenance](network-ingestion.md#sender-provenance)). |
| `GET /api/cases/{name}/received-logs` | The THOR logs the case was received as. `…/files/{file_name}` is one log, `…/files/{file_name}/init` what its scan said before its first module, `…/archive` all logs as ZIP. |

### Case data and events

| Route | What it does |
|-------|--------------|
| `GET /api/meta` | Case summary ([Case summaries](#case-summaries)). |
| `GET /api/time-kinds`, `/api/hostname-counts` | Event counts by time kind; by host name. |
| `GET /api/filtered-counts` | Counts for the filters. |
| `GET /api/buckets`, `/api/buckets-by-type`, `/api/buckets-by-score` | Histograms. |
| `GET /api/events` | Event list. |
| `GET /api/event/{id}` | One event, with [`case_disposition`](#case-disposition) and, if muting changed its score, [`thor_score`](#muted-rules). |
| `GET /api/event/{id}/process-tree` | The processes of a process event's scan in tree order; `400` for another event. |
| `GET /api/event/{id}/process` | A process's sockets, handles, PE-Sieve findings, memory ranges, and the scan's other objects that name its image. |
| `GET /api/systems` | The case's scans, one per system, each with the process event that opens its process tree. |
| `GET /api/system-tree` | One level of a scan's file or registry tree (parameters below). |
| `GET /api/event/{id}/system-location` | Scan, tree and path that hold the event; `tree=files` places a process by its image. |
| `GET /api/event/{id}/investigation` | Preview of an [event investigation](#event-investigation). |
| `GET /api/system-sections` | `system`: the lists that scan has objects for (`services`, `connections`, `users`, …) with object counts. |
| `GET /api/system-list` | `system`, `list`: one row per object, highest score first, pages of 5,000, `offset` for later pages. A column with `link` `user` or `path` holds an account or file path. |
| `GET /api/rules` | The rules and heuristics that gave objects a score, most objects first ([Rules view](#rules-view)). |
| `GET /api/rules/objects` | `kind`, `name`: the objects one rule matched, one row per object and host. |
| `GET /api/rules/detail` | `kind`, `name`: what muting the rule would do, where its objects are, the other rules that matched them, what the rule says about itself. |
| `GET /api/reference-targets` | Resolves an exact reference target to events. |
| `GET /api/case-events` | One Case view lane ([Case events](#case-events-and-export)). |

`GET /api/system-tree` parameters:

| Parameter | Meaning |
|-----------|---------|
| `kind`, `system` | `files` or `registry`; the scan. |
| `path` | Level to list, pages of 2,000 entries. |
| `q` | Instead, the paths that contain it, pages of 500. |
| `offset` | A later page. |
| `min_score` | Score at least this, 0 to 100 (e.g. `60`). |
| `referenced=1` | File tree: paths other objects name without a file or MFT entry in the log. |
| `owner` | Files and folders one account owns. |

### Annotations

| Route | What it does |
|-------|--------------|
| `GET/POST /api/event/{id}/tags`, `DELETE …/tags/{tag}` | An event's tags ([Tags](#tags)). |
| `GET/DELETE /api/tags` | Events per tag; **Delete human tags…** (Settings, Danger zone). |
| `POST /api/tags/merge`, `…/merge/{id}/undo` | Gives tags one name; reverts that ([Tag merge](#tag-merge)). |
| `GET/POST /api/event/{id}/comments`, `DELETE …/comments/{commentId}`, `POST …/{commentId}/restore` | Comments ([Comments](#comments)). |
| `PUT/DELETE /api/event/{id}/bookmark` | Bookmark. |
| `PUT/DELETE /api/event/{id}/case-disposition` | Analyst verdict on the source record ([Case disposition](#case-disposition)). |
| `POST /api/case-dispositions` | Several verdicts, restores or an Undo at once ([Batch](#batch-case-dispositions)). |
| `GET/POST /api/selections`, `GET/POST …/{id}/events`, `DELETE …/{id}/events/{eventId}` | Selections and their events. A taken name answers `409` with the selection's ID. |
| `GET/POST /api/muted-reasons`, `DELETE …/{id}`, `PUT …/paused` | `{reasons: [{id, kind, name, host, created_at}], paused}`; mute `{kind, name, host}`; unmute; `{paused}`. Each answers the list ([Muted rules](#muted-rules)). |
| `GET /api/reason-rules` | Rules and heuristics that gave events a score, the one reaching most objects first: `rules` with `events`, `objects`, `hosts`, `max_score`, `muted_id`; `thor_scored_objects`, `scored_objects`, `muted_max_score`. |
| `GET/POST /api/exclusion-filters`, `DELETE …/{id}` | Exclusion filters ([Exclusion filters](#exclusion-filters)). |
| `GET /api/exclusion-filters/preview?pattern=...`, `…/hidden` | Read-only counts: rows one pattern would hide; rows the saved filters hide together. |

### Export, configuration, health

| Route | What it does |
|-------|--------------|
| `GET /api/case-events/export` | A lane as `format=csv` or `format=html` (default) ([Case events](#case-events-and-export)). |
| `POST /api/export/selection/{id}`, `/api/export/query` | Not implemented: `501`. |
| `GET/POST /api/config` | Timeline settings ([Configuration](#configuration)). |
| `GET/HEAD /healthz` | Outside `/api`; with or without a case ([Monitoring](../README.md#monitoring-the-service)). |

### Agents

| Route | What it does |
|-------|--------------|
| `GET /api/agents/runs` | Runs, newest first. `limit` (default 500); `after_run`, a page's last `run_id`, lists the runs after it (`400` if no such run). |
| `POST /api/agents/runs`, `…/batch` | Starts a run; several scenarios ([Starting agent runs](#starting-agent-runs)). |
| `POST /api/agents/runs/all` | Removed: `405`. Use `/batch`. |
| `GET /api/agents/runs/{id}`, `…/progress`, `…/steps`, `…/stats`, `…/annotations` | A run, its progress, steps, statistics, attribution records ([Run reads](#run-reads)). |
| `GET /api/agents/runs/{id}/thinking` | Stored trace: `after`, `before` (sequence numbers) page; `phase`, `kind`, `q` narrow; `limit` page size, at most 5,000 ([trace.md](agents/trace.md#http-api)). |
| `GET /api/agents/runs/{id}/outcome` | What the run left ([Run outcome](#run-outcome)). |
| `GET /api/agents/run-outcomes?run_id=…&run_id=…` | Up to 100 runs' outcomes, as `…/outcome` answers them; runs without a record in `not_found`. |
| `POST /api/agents/runs/{id}/pause`, `…/resume`, `…/stop` | `404` for a run not active; `409` if it cannot pause or resume now. |
| `GET /api/agents/runs/{id}/revert-preview`, `POST …/revert-annotations`, `GET /api/agents/annotation-runs` | Undo preview; undo; unrecorded runs with changes ([Undoing a run](#undoing-a-run)). |
| `DELETE /api/agents/runs/{id}` | Deletes a run. |
| `GET/POST /api/agents/config`, `POST …/config/test` | Reads or saves the settings; tests a provider's connection ([Agent configuration](#agent-configuration)). |
| `GET /api/agents/scenarios`, `GET/PUT …/scenarios/content` | Lists scenarios; reads or saves a file ([Scenarios](#scenarios)). |

## Operations in detail

### Case summaries

The web UI polls the summaries, so they leave out large lists: `ingestion.scans` and `ingestion.sources` of a received case (one entry per THOR scan), `ingestion.session.scans` and `ingestion.session.sources` of a receiver's status, and a case's `hostnames` and `source_files`.

- **`GET /api/app-state`** leaves all of them out of `active_case` and `ingestion.session`; activate and close answer it that way too.
- **`GET /api/meta`, `GET /api/cases`** leave out `ingestion.sources`.
- **`GET /api/ingest`** always sends them. Counters such as `identified_scans` stay everywhere.
- **`include`** brings lists back: comma-separated `scans`, `sources`, `hostnames`, `source_files` (`include=scans,sources`).
- **`exclusion_filters_version`** in `GET /api/app-state` (case active) changes when a filter is added or removed, so open tabs reload the list.

- **`cases_elsewhere`** in `GET /api/app-state` is there when a workstation had no case at start and a release folder next to its data directory has some: up to three of `data_dir`, `cases` (their number) and `command`, which starts THOR Lens with them ([Upgrade](../README.md#install-and-upgrade)).

### Case list

`GET /api/cases` lists stored cases, newest created first, with two fields that `GET /api/app-state` does not send:

| Field | Meaning |
|-------|---------|
| `last_opened` | When a service last opened the case, UTC: the modification time of `.thorlens.lock`, which every service writes on open. An open failing after taking the lock and `import --replace` (which locks too) also set it. Absent if no service that locks cases opened it. |
| `saved_work` | `tags`, `comments`, `verdicts`, `bookmarks`, `agent_runs` left on the evidence, counted as the [removal preview](../README.md#managing-cases) does: without deleted comments and the tag and comment that record a verdict. All `0` if never worked on. Read read-only, kept until a database file changes. Absent while this or another THOR Lens process has the case open, or if not countable. |

### Closing a case and stale tabs

1. Read `mcp.case_activation_id` from `GET /api/app-state`.
2. Send it quoted with `POST /api/case/close`: `If-Match: "<case_activation_id>"`.

| Status | When |
|--------|------|
| `428 Precondition Required` | `If-Match` missing. |
| `412 Precondition Failed` | Another case activation replaced it. |

The web UI sends its activation in `Thor-Lens-Case-Activation-ID` with every case-data request. If another tab or client closed or replaced the case, the request is not carried out: `409 Conflict`, `this case was closed or replaced, for example in another browser tab; the request was not carried out`. The page then reads `GET /api/app-state` and says where the case went. Without the header a request goes to the open case. MCP is unaffected; a stale activation there keeps its own answers ([MCP.md](MCP.md)).

### Configuration

`POST /api/config` answers `400` for a `timeline_min_date` that is neither empty nor a valid [time bound](#conventions); a `timeline_future_days` other than `-1` (no maximum) or a day count keeping today plus those days in range; a minimum after that maximum.

`GET /api/config` answers what a stored setting applies as and logs a warning:

| Stored | Applied as |
|--------|-----------|
| Date out of range | Nearer end. |
| Unreadable date | Default `2000-01-01`. |
| Negative days | No maximum. |
| Too many days | Most the range allows. |
| Minimum after maximum | Default. |

The file keeps the stored settings until the next save replaces it whole (through a temporary file that replaces `ui_config.json`).

### Case events and export

`GET /api/case-events` and `GET /api/case-events/export` read one lane and filter like the event list.

| Parameter | Meaning |
|-----------|---------|
| `lane` | `actionable`, `needs_review`, `ai_cleared`, `dismissed`. |
| `types` | Annotation types, `assessment` included. |
| `q`, `min_score` | Text match; at least this score, 0 to 100. |
| `sort_by`, `sort_direction` | `time` (default) or `score`; the direction. |
| `run_id` | Events that run assessed outside a dry run or still annotates; an unknown run selects none. |
| `format` | Export: `csv` or `html` (default). |

- **Totals:** `total` and the export follow `q` and `min_score`; `lane_totals` count whole lanes. With `run_id`, totals, pages and exports count that run's events only.
- **Lane reason:** a row that Needs review holds for a benign AI verdict at score 60 or more has `case_lane_reason: "benign_high_score"`.
- **Export:** reads the lane in one query and sends 500 events at a time, without `Content-Length`. A failure after the start ends the connection, so the download fails rather than saving a shortened file.

### Case disposition

`PUT /api/event/{id}/case-disposition` records an analyst's verdict:

| Body | Effect |
|------|--------|
| `{"disposition": "confirmed", "reason": "malicious"}` (or `suspicious`) | **Actionable**, whatever the AI assessments say. |
| `{"disposition": "dismissed", "reason": "false_positive"}` | Dismissed. Reasons: `not_relevant`, `incorrect_ai_interpretation`, `false_positive`, `benign_expected`, `duplicate`, `out_of_scope`, `other`. |

- **Answer:** the recorded disposition. Optional `note` up to 2,000 characters; any other disposition or reason answers `400`.
- **Replace, end:** a new decision replaces the current one. `DELETE` ends it (`disposition` `active`), returning the event to the lane its annotations and AI assessments give.
- **Comment:** each decision adds an analyst comment starting `Human decision:`, which alone does not make an event **Actionable**.
- **Scope:** the whole source record, every point sharing host, source file and line, and object ID (a file's CREATED, MODIFIED and ACCESSED times, say), loaded in the Case view or not, in one transaction; no point of a dismissed record stays in a lane or export. The answer is the named event's disposition. Records older versions decided per point keep that until their next verdict.
- **Shown in:** `case_disposition` of `GET /api/event/{id}` and `GET /api/case-events` rows (`active` once withdrawn); exports have a `Human Disposition` column (last in CSV) and a **Disposition** line.

### Batch case dispositions

`POST /api/case-dispositions` decides several items, all or nothing:

```json
{"decisions": [{"disposition": "dismissed", "reason": "duplicate", "note": "…",
  "event_ids": ["…", "…"]}]}
```

- **Decision:** `dismissed` or `confirmed` with a reason, or `active`, which ends the current one (no reason or note).
- **Scope:** the source records of `event_ids`; `"scope": "event"` covers the named events only (how the Case view's **Undo** returns each point to its own earlier decision). At most 5,000 named events and 5,000 decided points.
- **Answer:** per named event, in request order: the points covered, whether each changed, and `previous` (`null` if none); `changed` counts changed points.

| Status | When (nothing is written) |
|--------|------|
| `400` | Malformed decision, invalid event ID, over 5,000 events or points, two decisions covering one source record. |
| `404` | An event the timeline lacks; its ID is in `missing_event_ids`. |

### Tags

- **Add:** `POST /api/event/{id}/tags` trims surrounding blanks. A tag of dots only (`.`, `..`) answers `400`: `DELETE /api/event/{id}/tags/{tag}` cannot address it, as browser and router resolve the segment first. One stored earlier goes with **Delete human tags…** (`DELETE /api/tags`).
- **Matching:** that delete and the `tag` and `tags` filters compare trimmed tags, stored ones too: deleting `%20x%20` removes `x`, and an older tag stored with blanks is found and removed under its trimmed spelling.
- **Counts:** `GET /api/tags` answers `{"<tag>": <events>}`, counting such a tag under its trimmed spelling with the trimmed copies.
- **Origins:** `include=origin` maps each tag to `{"count": <events>, "human": <events>, "agent": <events>}`; an event tagged by both counts in both. Another `include` answers `400`. The Tags filter uses this to mark tags.

### Tag merge

`POST /api/tags/merge` gives every tag in `sources`, analyst's or agent's, the name `target`, in one transaction:

```json
{"sources": ["<tag>", "..."], "target": "<tag>"}
```

- **Merge:** an event already carrying `target` in that origin keeps one; agent tags keep run provenance. `case:not-relevant` cannot be merged.
- **Answer:** `{"merge_id", "target", "sources", "human", "agent", "collapsed"}`: changed tags per origin; how many folded into an existing `target`.
- **Undo:** `POST /api/tags/merge/{merge_id}/undo` restores tags and provenance.

| Status | When |
|--------|------|
| `400` | Target breaks the rules of `POST /api/event/{id}/tags`. |
| `404` | A source no event carries; Undo of an unknown or undone merge. |
| `409` | Undo after a merged tag was removed or its run undone. |

### Comments

`DELETE /api/event/{id}/comments/{commentId}` deletes a comment; `POST …/restore` (**Undo**) brings it back. A deleted comment stays in `annotations.sqlite` with the deletion time; event details, comment counts and filters, Case View, both exports and MCP tools leave it out. The analyst's comments and AI comments no run wrote (MCP `add_comment` without run provenance) can be deleted.

| Status | When |
|--------|------|
| `200` `{"status": "ok"}` | Done, also if already deleted or live. |
| `404` | The event has no such comment. |
| `409` | AI comment a run wrote; names the run. Undo that run on the Agents page. |

### Muted rules

A muted rule stays on its events but no longer counts towards their score ([Muted rules](timeline-ui.md#muted-rules)). `kind` is a reason's `signature.kind`; `name` its `signature.rule_name`, or `summary` without one.

- **Scores:** every `score` of the API, export and MCP tools counts only unmuted reasons; `0` if all are muted. `GET /api/event/{id}` adds THOR's score as `thor_score` when muting changed it.
- **Data version:** a list change rescores the whole case. Its answer carries the next `X-THOR-Lens-Data-Version`, as a receiver publication does; a request naming the earlier version answers `409`.
- **Host:** with `host`, the rule is muted on that host's events alone; hosts compare without case and surrounding spaces. A rule has at most one entry for the whole case and one for each host; `host` is left out of the entries of the whole case. `GET /api/reason-rules` names only the entry of the whole case as `muted_id`.
- **Pause:** `{"paused": true}` shows THOR's scores again and keeps the list.
- **Errors:** `POST` `400` for a name empty, over 1,000 bytes or with control characters, or a host over 255 bytes or with control characters; `DELETE` `404` for an ID not listed.

### Rules view

An object is an object ID on one host. Every count is made on THOR's scores, so muting a rule keeps its place in the list; `scored` and an object's `score` leave the muted rules out. The first request after an import or a receiver publication reads the case once (about 2 s for 80,000 scored rows); a mute does not.

| Route | Parameters | Answer |
|-------|-----------|--------|
| `GET /api/rules` | `host` (optional): that host's objects alone | `rules`: `kind`, `name`, `objects`, `rows`, `hosts`, `score` and `score_min` (the rule's own score), `bands` (objects by THOR's score: `alert`, `warning`, `notice`, `info`, `low`), `only_rule` (objects no other scored rule matched), `scored`, `first_seen`, `last_seen`, `muted` (its entries of the [muted list](#muted-rules)). A muted rule that matched nothing here follows with no objects. `truncated` past 5,000 rules; `objects`, `scored`; `hosts` (every named host of the case with its objects); `paused`. |
| `GET /api/rules/objects` | `kind`, `name`; `host`; `order`: THOR's score (default), `entity`, `host`, `first_seen`, `last_seen` or `rules`; `offset`; `limit` up to 500 (default 200) | `objects`: `event_id` (the row with THOR's highest score), `object_id`, `object_type`, `title`, `entity`, `host`, `score`, `thor_score`, `rows`, `other_rules`, `first_seen`, `last_seen`; `total`, `offset`, `has_more`. |
| `GET /api/rules/detail` | `kind`, `name`; `host`; `mute_host`: the impact of a mute on that host instead of the whole case | `impact`: `objects`, `loses` (objects that would have no score, by the band of their score now), `keep_other` (another rule keeps a score), `keep_unexplained` (a standard log's total that its reasons do not explain), `lowered`, `unscored`. `folders` (grouped as deep as most objects stay together, at most 8), `with_path`, `without_path`, `types`, `hosts`, `also_matched` (at most 25), `about` (`origin`, `description`, `author`, `date`, `id`, `tags`, `references`, `false_positives`). `404` for a rule that matched no object here. |

`kind` and `name` follow the [muted rules](#muted-rules): a `400` for a name that could not be muted.

### Exclusion filters

`GET /api/exclusion-filters` says who saved each filter:

| Field | Meaning |
|-------|---------|
| `origin` | `analyst` (`POST /api/exclusion-filters`), `agent` (MCP), `unknown` (saved before this was recorded; counts as analyst's). |
| `client` | `web` or the MCP client's name. |
| `run_id`, `scenario_id` | As an agent gave them. |

The web API removes any filter, MCP clients only an agent's. A run undo withdraws the run's filters (`exclusion_filters_removed`).

### Imports

`POST /api/imports` is multipart. Send `case_name` and `log_timezone` before the `file` parts; the server refuses as early as it can, without reading the rest.

| Status | When |
|--------|------|
| `400` | Invalid name or timezone, a file before `case_name`, an invalid or duplicate file name, over 256 files. |
| `409` | Name taken, a case open, or another upload or import running. |
| `507` | Cases directory disk full. |
| `503` | THOR Lens stops during the upload. |

With over 256 KB left, the server closes the connection after answering. With curl, pass `-H 'Expect:'`: with the default `Expect: 100-continue`, an early refusal can end in `Send failure: Broken pipe`. Clients that send everything first, such as Python's `urllib`, report a broken pipe or reset instead of the refusal.

### Import cancel

`POST /api/imports/{id}/cancel`, with `X-THOR-Lens-Request: 1`, cancels a queued or running import.

| Status | When |
|--------|------|
| `202` | Accepted; the job has `"cancel_requested": true`. Poll `GET /api/imports/{id}`. |
| `200` | Already cancelled. |
| `409` | The job created its case or failed. |
| `404` | Unknown job. |

| Job ends as | When |
|-------------|------|
| `cancelled` | Import stopped and deleted its staging; no case; upload deleted right after. |
| `completed` | It created its case before seeing the cancel. |
| `failed` | The service stopped; `error` says THOR Lens is stopping (seen only if the request beats the server's close). |

### Starting agent runs

`POST /api/agents/runs` and `POST /api/agents/runs/batch` always use the stored configuration. Before accepting, the server resolves the default provider as the run would, without contacting it.

| Status | When |
|--------|------|
| `400` | Unknown body field (`dryrun` for `dry_run`) or a `config` field; invalid request, configuration or scenario (step-based included); no default provider, an unsupported one, a missing API key (also a `${NAME}` key with its variable unset), or a base URL that is not absolute `http`/`https` (no run recorded); limits or `max_actions` negative, above maximum, or `max_runtime` not whole seconds, naming each ([Limits](../scenarios/README.md#limits)). |
| `404` | Scenario file missing. |
| `429` | `--max-agent-runs` runs (default 4) active; nothing created; retry unchanged once one ends. |
| `500` | Stored configuration file exists but cannot be loaded ([Agent configuration](agents/config.md)). |
| `503` | No MCP (`--mcp-port 0`), or the case is closing. |

A batch (`scenario_paths`) starts each file once, however often or in whatever spelling it is named:

- **`400`** if it names more files than may be active at once.
- **`429`**, starting none, if they do not all fit the free places: admitted whole, so a retry does not start a second copy.
- **`200`** if some start; the rest are in `failed`. If none starts: the status all failures share, `400` if they differ but are all the request's, else `500`.

A run's `limits` and a scenario's `effective_limits` carry `max_llm_tokens`, the token budget; runs recorded before it have none.

### Event investigation

`POST /api/agents/runs` with `seed_event_id` investigates one event (**Investigate** in its details).

| Field | Meaning |
|-------|---------|
| `seed_event_id` | The event. |
| `scenario_path` | Optional scenario with an `event_investigation` section; default `built-in/event-investigation.yaml`. |
| `dimensions` | Searched besides the event: `folder`, `user`, `rule`. Omitted: all the event has something for. `[]`: the event alone. |

`404` for an unknown event; `400` for an unknown dimension, `dimensions` without `seed_event_id`, or a scenario not starting from an event. A scenario that starts from an event is refused without `seed_event_id`, in a batch, and by the standalone CLI.

`GET /api/event/{id}/investigation` previews it: the `dimensions` `folder`, `user`, `rule`, each with its `value` or `available: false`; `quota`, the events one dimension adds; `available` with a `reason` if the service cannot start it.

### Run reads

`GET /api/agents/runs/{id}`, its `/thinking`, `/steps`, `/stats`, `/annotations`, and `DELETE` of the run answer `404` for a run that does not exist and `500` if the run history cannot be read or written. `/steps` answers `[]` without steps. `/annotations` lists attribution records in ID order, at most `limit` (default 1000, max 10,000); `truncated: true` means more follow, read with the last `id` as `after_id`.

### Run outcome

`GET /api/agents/runs/{id}/outcome` (`404` for an unknown run):

| Field | Meaning |
|-------|---------|
| `verdicts` | Assessments not undone, by verdict: `malicious`, `suspicious`, `benign`, `unknown`. |
| `annotated_events` | Events still carrying one of its tags, comments or bookmarks. |
| `case_events` | Its timeline points in the Case view. |
| `decisions` | Those as `open`, `confirmed`, `dismissed`. |
| `top` | Up to three undismissed items, one per source record: malicious, suspicious, unknown verdicts, then events annotated without one, each by score. |

### Undoing a run

`POST /api/agents/runs/{id}/revert-annotations` withdraws the run's tags, comments and bookmarks (keeping those another run claims), exclusion filters, and AI assessments (rows kept for audit). It is final.

- **No record:** runs of `thorlens-agents`, other MCP clients, or deleted runs qualify by their changes in the case. Undoing another client's registered run ends its registration first.
- **`partial`:** only if something was left. A run whose annotations the analyst removed since is `completed`.
- **Preview:** `GET …/revert-preview` answers the undo's `result` fields (`assessments_reverted` included) and `lane_exits`, the run's events that would leave each lane (`actionable`, `needs_review`, `ai_cleared`, `dismissed`). It changes nothing and refuses like the undo.
- **Unrecorded runs:** `GET /api/agents/annotation-runs` lists runs without a record that still have changes: `run_id`, `scenario_id`, and the `tags`, `comments`, `bookmarks`, `assessments` an undo would withdraw.

| Status | When |
|--------|------|
| `404` | Neither a record nor a change left. |
| `409` | Pending or running; stopped, but the worker has not returned (a stop records it cancelled at once); already undone. |
| `500` | Run history cannot be read or written. |

### Agent configuration

`GET /api/agents/config` never returns API keys; `has_key` says whether one is stored. `POST` trims blanks around a key and answers `400` for a blank or control character inside a key; a base URL it sets or changes, unless `https`, or `http` to this machine or a private network, without user name or password; a `${NAME}` reference outside `api_key`. See [Agent configuration](agents/config.md#configure-in-the-web-ui).

| Blank key, and | Stored key |
|----------------|-----------|
| nothing else | Kept. |
| `"has_key": false` | Removed. |
| new scheme, host or port in the base URL | Cleared; listed in `cleared_api_keys`. |

`POST /api/agents/config/test` takes `{"provider": "openai_compatible", "settings": {…}}`, with one provider's settings as a save sends them, and stores nothing. It sends the model one short request without case data and waits for the answer, at most `llm.timeout_seconds`. The settings pass the checks of a save (`400`), and a blank key stands for the stored one under the rules above.

| Answer (`200`) | Meaning |
|----------------|---------|
| `{"ok": true, "duration_ms": 3210}` | The model answered. |
| `{"ok": false, "error": "HTTP 401 …", "duration_ms": 12}` | It did not; `error` says why. |

### Scenarios

- **List:** `GET /api/agents/scenarios` gives each its `id` (runs record it as `scenario_id`) and `effective_limits`, the budget a run starts with unless the request overrides `max_actions` (`max_runtime_seconds`, `max_llm_calls`, `max_actions`, `max_steps`, `max_depth`, as in a run's `limits`). `limits` stay as the file declares. `.backups/` is skipped.
- **Hash:** `GET /api/agents/scenarios/content` answers `hash`, the content's SHA-256. `PUT` takes it as `base_hash`; without it, no check.
- **Save:** answers the new `hash`. Replacing a built-in (under `built-in/`) also answers `backup`: `path` of the kept copy, relative to the scenario directory (`.backups/built-in/<name>.yaml.<UTC time>.bak`), and `kept`, backups kept per scenario (5).

| Status | When |
|--------|------|
| `404` | Missing file. |
| `409` | `PUT`: file changed on disk since `base_hash`; nothing written. |
| `500` | File cannot be read or written. |

## Request checks

Without an access token THOR Lens has no authentication and is reached on
loopback only. Both listeners, the web port and a separate `--mcp-port`,
refuse requests a web page in the analyst's browser could send by itself. An
[access token](../README.md#serving-on-a-network) changes some checks.

| Check | Without token | With token |
|-------|---------------|------------|
| `Host` | `127.0.0.1`, `localhost` or `[::1]`, any port (SSH tunnels work); else `403`. Missing: `403`. | Any host, as the service is reached under its system's names. Missing: `403`. |
| `Origin` | If sent: same scheme and host, else `403`. | The request's host under `http` or `https` (for TLS-terminating reverse proxies). |
| `Sec-Fetch-Site` | `cross-site` or `same-site` on `/api` and `/mcp`: `403`. Another local port is same-site. | Same. |
| `X-THOR-Lens-Request: 1` | `/api` requests other than `GET`, `HEAD`, `OPTIONS`; `403` without. Not `/mcp`. | Same. |
| `Content-Type` | `application/json` for such a request with a body, else `415`; `POST /api/imports` sends multipart. | Same. |
| Token | — | Every request: `Authorization: Bearer <token>`, cookie `thorlens_access`, or HTTP Basic password. A page on another site has none. Missing: `401` with `WWW-Authenticate: Bearer` and `X-THOR-Lens-Access: token`, the sign-in page for a browser page request, a JSON error on `/api` and `/mcp`. No `Basic` challenge, so no browser login dialog. |
| `/sign-in`, `/sign-out` | — | `POST /sign-in` takes `token` and `next` (return path) from the sign-in form and sets the cookie: `HttpOnly`, `SameSite=Lax`, no lifetime, `Secure` when a reverse proxy reports `X-Forwarded-Proto: https`. `POST /sign-out` removes it. Both refuse forms from other sites. |
| `GET /api/access-token` | `404`. | With token or cookie: `{"token": "…", "variable": "THORLENS_AUTH_TOKEN"}` (**Connect AI** → **Show access token**). A signed-in browser can read the token, so sign out on shared systems. |
| `GET`/`HEAD /healthz` | — | No token needed. |

A script sends, for example:

```bash
curl -X POST -H 'X-THOR-Lens-Request: 1' -H 'Content-Type: application/json' \
  -d '{"comment": "checked"}' http://127.0.0.1:8080/api/event/<event_id>/comments
```

> [!WARNING]
> These checks are not authentication. Any user or process on the host can
> send these headers, call the loopback API and MCP, read every case, change
> annotations and delete cases. Use a host whose local users you trust, or set
> an access token.

### Response headers

- **Content Security Policy:** only the interface's own scripts; no framing by other pages.
- **Every answer:** `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.
- **API and MCP:** `Cache-Control: no-store`.
- **`/assets/` files:** content-hashed names, cacheable for a year; the page is checked on every load.
- **`/assets/` itself:** `404`, no file list.
