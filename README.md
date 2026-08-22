# THOR Lens

THOR Lens is a local forensic timeline viewer for THOR audit logs. It imports newline-delimited THOR evidence into Parquet, serves a fast web UI for timeline review, and keeps analyst annotations in SQLite.

## What It Does

- Imports THOR v11 audit trail JSONL and standard THOR JSON logs.
- Supports single files, multiple files, directories, and `.gz` compressed logs.
- Starts without an active case so audit trails can be imported and saved cases can be opened directly in the browser.
- Expands one source record into multiple timeline events when several timestamps are present.
- Stores immutable timeline evidence in partitioned Parquet queried through DuckDB.
- Stores mutable analyst work, including tags, comments, bookmarks, selections, settings, exclusions, and agent annotation provenance, in SQLite.
- Persists agent run history, investigation traces, and statistics in a per-case SQLite database.
- Serves a local React UI with case setup, timeline filtering, explicit untimed/outlier handling, reference drill-down, a chronological Case review, keyboard navigation, report exports, scenario editing, and agent run monitoring.
- Exposes an MCP server so compatible LLM tools can query and annotate the active case.

## Documentation

- [`docs/README.md`](docs/README.md) indexes the focused documentation.
- [`docs/timeline-ui.md`](docs/timeline-ui.md) explains setup, Timeline, Case,
  Agent Management, and keyboard controls.
- [`docs/MCP.md`](docs/MCP.md) is the complete MCP transport and tool reference.
- [`docs/agents/config.md`](docs/agents/config.md) covers model providers,
  reliability, context limits, and data handling.
- [`scenarios/README.md`](scenarios/README.md) is the canonical scenario-schema
  reference; [`docs/agents/scenarios.md`](docs/agents/scenarios.md) covers
  editing, execution, and evaluation.

## Screenshots

### Timeline Explorer

![THOR Lens timeline explorer](images/thor-lens-front-page.png)

### Agent Management

![THOR Lens agent management](images/llm-agents-1.png)

### Agent Configuration

![THOR Lens agent configuration](images/llm-agents-2.png)

### Agent Run Details

![THOR Lens agent run details](images/llm-agents-3.png)

## Prerequisites

| Requirement | Version | Notes |
|-------------|---------|-------|
| Go | 1.25+ | Required by `go.mod` |
| Node.js | `^20.19.0` or `>=22.12.0` | Required by Vite 8 and the React plugin |
| npm | Version bundled with a compatible Node.js release | Used by the frontend build |
| Make | any recent version | Optional, but all common workflows use `make` |

## Quick Start

```bash
git clone https://github.com/Nextron-Labs/thor-lens.git
cd thor-lens

make build

./thorlens serve
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080).

Select an audit trail in the browser, review the suggested case name, and start
the import. THOR Lens shows upload and import progress, preserves the case below
`./cases/`, and opens the timeline when the import is complete. Use the case-name
menu in the timeline header to close the active case and return to the selector;
closing a case does not delete it. From the selector, saved cases can be reopened
or permanently removed after reviewing a detailed warning. See
[Managing cases](#managing-cases) for the difference between closing and removing
a case.

The command-line import workflow remains available for scripts and batch work:

```bash
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1
./thorlens serve --case ./cases/investigation1
```

`make build` builds the web UI and the main `thorlens` binary. Build the standalone agent CLI separately with:

```bash
make build-agents
```

## Importing Logs

The importer auto-detects supported newline-delimited formats:

- THOR v11 audit trail JSONL: records with `id`, `object`, timestamps, reasons, and references.
- Standard THOR JSON logs: v1/v2/v3 style records with time, hostname, level, module, and message fields.

Examples:

```bash
# One file
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1

# Multiple files in one cross-host case
./thorlens import --log ./host1.json --log ./host2.json --case campaign

# All supported files directly in a directory
./thorlens import --log-dir ./scan-outputs --case campaign

# Gzipped input and more workers
./thorlens import --log ./audit.jsonl.gz --case investigation1 --workers 8

# Interpret zone-less log-line timestamps in the evidence host's timezone
./thorlens import --log ./audit.jsonl.gz --case investigation1 --log-timezone Europe/Berlin

# Replace an existing case after a successful staged import
./thorlens import --log ./audit.jsonl --case investigation1 --replace
```

For `import`, `--case` is a case name, not a path. The importer creates the case
below `--cases-dir`, which defaults to `./cases/`, so `--case investigation1`
writes to `./cases/investigation1/` unless a different case root is supplied.

Import options:

| Option | Description |
|--------|-------------|
| `--log, -l` | Path to a THOR log file. Can be specified more than once. |
| `--log-dir` | Import all supported log files from a directory. |
| `--case, -c` | Case name. Required. This is not a filesystem path and cannot contain path separators. |
| `--cases-dir` | Directory in which to create the case. Default: `./cases`. |
| `--workers, -w` | Number of parallel workers. Default: `4`. |
| `--replace` | Replace an existing case after the staged import succeeds. |
| `--log-timezone` | Timezone for extracted log-line timestamps without an offset. Accepts an IANA name such as `Europe/Berlin` or `Local`. Default: `Local`. |

Imported cases are written below `<cases-dir>/<name>/`.

`--log-dir` scans the named directory non-recursively. When both an
uncompressed file and its matching `.gz` copy are present in the same import
set, THOR Lens keeps the uncompressed path and avoids importing the duplicate
compressed copy.

For audit-trail objects of type `log line`, the importer also recognizes a
strict set of common timestamp prefixes and Apache/nginx access-log timestamps.
These rows use the distinct time kind `LOG_TIME_EXTRACTED`; timestamps supplied
by THOR or structured object fields always take precedence. Explicit UTC offsets
are honored, known UTC log formats are handled as UTC, and other zone-less
prefixes use `--log-timezone` before being normalized to UTC.

## Starting the Web Interface

Start THOR Lens without a case to import an audit trail or select a saved case:

```bash
./thorlens serve
```

The server listens on `127.0.0.1:8080` by default and stores browser imports
below `./cases/`. Both locations can be changed explicitly:

```bash
./thorlens serve --port 9090 --cases-dir ./investigations
```

To bypass the start page and open one case immediately, use the existing form:

```bash
./thorlens serve --case ./cases/investigation1 --port 8080
```

For `serve`, `--case` is the path to an imported case directory. If you imported with `--case investigation1`, serve it with `--case ./cases/investigation1`.

Serve options:

| Option | Description |
|--------|-------------|
| `--case, -c` | Optional path to an imported case directory to open immediately. |
| `--cases-dir` | Directory containing saved cases and receiving browser imports. Default: `./cases`. |
| `--port, -p` | Local HTTP server port. Default: `8080`. |
| `--web-dir` | Serve frontend assets from a specific directory, useful during development. |
| `--scenario-dir` | Path to scenarios for the agent UI. Default: `./scenarios`. |
| `--mcp-stdio` | Run MCP over stdio only; no web server is started. Requires `--case`. |
| `--mcp-port` | MCP HTTP/SSE port. Default: same as HTTP port; `0` disables MCP. |

### Browser imports

The start page accepts one THOR JSONL, JSON, LOG, or Gzip-compressed file at a
time. Selecting a file pre-fills an editable case name from the filename. The
advanced settings allow a log timezone to be chosen for timestamps without an
explicit offset.

During the import, the page shows upload and processing progress. The completion
report separates records imported normally, records imported with warnings,
unparsed records, records lost, and the total requiring review. When diagnostics
exist, their source line, error, and preserved raw preview can be inspected before
opening the timeline. A case is published to `--cases-dir` only after the staged
import succeeds.

Use the command-line importer when combining multiple files or importing an
entire directory into one case.

### Managing cases

The start page lists the valid cases below `--cases-dir`. The list remains
vertically scrollable as it grows, and long case names are shortened visually
without changing the stored name.

| Action | Where | Result |
|--------|-------|--------|
| Open | **Open** beside a saved case | Activates the case and opens its timeline. |
| Close | Case-name menu in the timeline header | Releases the active case and returns to the start page. No case files are deleted. |
| Remove | Trash button beside a saved case | Opens a confirmation dialog and, after confirmation, permanently deletes that case folder. |

Removal is deliberately separate from closing and cannot be undone. The warning
identifies the exact case and explains that removal includes:

- normalized timeline and event files;
- import metadata and diagnostics;
- tags, comments, bookmarks, selections, and exclusion filters; and
- case-bound agent run history, traces, logs, and status.

An original audit log stored outside the case folder is not removed. Back up the
case directory first if any of its generated data or analyst work must be kept.
THOR Lens refuses removal while a case is active or an import is running, and it
asks for a fresh confirmation if the listed case changed in the meantime. Close
the active case before removing it from the start page.

MCP routes are exposed by default when serving over HTTP and become available
after a case is active. The standard MCP HTTP endpoint is
`http://127.0.0.1:<port>/mcp`; SSE compatibility endpoints are also available
under `/mcp/sse` and `/mcp/message`.

## Make Targets

| Target | Description |
|--------|-------------|
| `make` / `make build` | Build frontend and main backend binary. |
| `make build-frontend` | Install frontend dependencies and build the React UI into the Go binary's embedded assets. |
| `make build-backend` | Build `./thorlens`. |
| `make build-agents` | Build `./thorlens-agents`. |
| `make build-release` | Build `./thorlens` with version info from Git. |
| `make rebuild` | Rebuild frontend and backend. |
| `make dev` | Start backend server for `./cases/demo` on port `8080`. |
| `make dev-frontend` | Start Vite dev server on port `5173`. |
| `make serve` | Start the browser importer and saved-case selector on port `8080`. |
| `make serve CASE=./cases/demo` | Serve a specific case. Optional `PORT=...`. |
| `make import LOG_FILE=./audit.json CASE_NAME=demo` | Import a single log file. |
| `make test` | Run Go tests under `./internal/...`. |
| `make lint` | Run frontend ESLint. |
| `make clean` | Remove build artifacts. |
| `make clean-all` | Remove build artifacts and `web/node_modules`. |

## Development

For frontend hot reload, run the backend and Vite dev server in separate terminals:

```bash
# Terminal 1
make build-backend
./thorlens serve --case ./cases/demo --port 8080

# Terminal 2
cd web
npm install
npm run dev
```

Open [http://127.0.0.1:5173](http://127.0.0.1:5173). The Vite server proxies API requests to the Go server on port `8080`.

Useful checks:

```bash
go test ./internal/...

cd web
npm run build
npm run lint
```

## Case Layout

```text
cases/<name>/
├── meta.json                # Import metadata
├── events/                  # Partitioned Parquet timeline events
│   ├── date=2024-11-14/
│   │   └── part-0000.parquet
│   └── ...
├── annotations.sqlite       # Analyst work and agent annotation provenance
├── agent_status.sqlite      # Agent runs, traces, steps, and statistics
└── diagnostics/             # Import diagnostics when needed
```

## Web UI

The web UI is organized around analyst review workflows:

- Start page for browser imports and opening or permanently removing saved cases.
- Header with case metadata, a close-case menu, and navigation between Timeline, Case, and Agents.
- Histogram with count and score modes, brush selection, bucket zooming, and date presets.
- Filter panel for object types, time kinds, hostnames, search, scores, annotations, and exclusions.
- Event table with resizable columns and infinite scrolling.
- Detail inspector with normalized fields, analyst/AI comments, structured subject/reason/reference data, complete raw JSON, provenance, reference drill-down, and annotation controls.
- Context menu and text selection helpers for quick tagging, filtering, and selections.
- Explicit handling for untimed evidence and extreme timestamp outliers.
- Case view that presents annotated evidence chronologically, filters human and AI annotations, dismisses/restores case items with analyst dispositions, and exports CSV or printable HTML reports.
- Agent management page for validated scenario editing, scenario execution, run monitoring, persistent investigation traces, and annotation rollback.

Keyboard shortcuts:

| Key | Action |
|-----|--------|
| `j` / `k` or `Down` / `Up` | Navigate events |
| `Enter` / `Right` | Open or show event details |
| `Left` / `Esc` | Go back in reference inspection or close details |
| `b` | Toggle bookmark |
| `t` | Focus tag input |
| `/` | Focus search |
| `f` | Add entity to exclusion filters |
| `p` | Add parent path to exclusion filters |
| `d` | Clear histogram brush selection |
| `c` | Clear search |
| `Esc` | Close detail pane or modal |

## Agentic Workflows

THOR Lens includes an agent system that can run YAML investigation scenarios against the active case. Agents use the MCP server, an LLM provider, and case-specific scenarios to inspect events and optionally apply tags, comments, and bookmarks.

Agents support:

- Mission-based YAML scenarios in `./scenarios/`.
- Built-in scenarios under `./scenarios/built-in/`.
- Validated viewing and editing of existing scenario files in the Agent Management UI.
- Deterministic score-shadow correlation for connecting high-score seeds with related low-score evidence.
- OpenAI, Anthropic, OpenRouter, and Ollama provider configuration.
- Configurable LLM timeouts, transient retries, structured-output repair retries, and output limits.
- Dry-run mode for read-only investigation.
- Web UI monitoring with completed, partial, failed, and cancelled run outcomes, progress, persistent investigation traces, steps, and stats.
- Agent annotation provenance and safe rollback of changes made by a completed run.
- CLI execution through the separate `thorlens-agents` binary.

### Choosing a Model

Generic LLM leaderboards do not reflect the asymmetric costs of security triage: sending benign findings to review wastes analyst time, while suppressing a real threat can hide an incident. The [Nextron THOR AI Benchmarks](https://nextron-labs.github.io/thor-ai-benchmarks/#explorer?preset=cw-vs-balanced-ots) compare models on enriched THOR findings using operational measures such as critical miss rate, false review load, threat capture rate, and Balanced Operational Triage Score (OTS).

There is no universally best model. The right choice depends on the safety level, acceptable analyst workload, deployment and data-control constraints, cost, and speed. The benchmark deliberately evaluates one finding at a time without tools, memory, analyst feedback, or customer-specific context. This provides a controlled baseline for model selection; performance in THOR Lens also depends on the investigation scenario, available tools, and case context.

For the motivation, scoring rationale, methodology, and early findings, read [Why I Built My Own LLM Benchmark for THOR Finding Triage](https://cyb3rops.medium.com/why-i-built-my-own-llm-benchmark-for-thor-finding-triage-c8492e3997dc).

Build the agent CLI:

```bash
make build-agents
```

Run from the CLI:

```bash
# Start the main server first so MCP is available
./thorlens serve --case ./cases/demo --port 8080

# Validate, list, and run scenarios
./thorlens-agents validate --scenario ./scenarios/built-in/top-score-neighborhood.yaml
./thorlens-agents list --scenario-dir ./scenarios
./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

The standalone CLI can also evaluate one attributed run against reviewed,
object-based ground truth:

```bash
./thorlens-agents evaluate \
  --case ./cases/demo \
  --run-id <run-id> \
  --ground-truth ./testdata/audit/<ground-truth>.yaml
```

By default, cloud LLM providers require explicit approval before case data is sent to them. When your agent config enables OpenAI, Anthropic, OpenRouter, or cloud Ollama, rerun with `--allow-cloud` after reviewing your data handling requirements.

Detailed agent docs:

- [Agent configuration](docs/agents/config.md)
- [Scenario format](docs/agents/scenarios.md)

## MCP Server

The MCP server lets compatible tools query and annotate the currently served case.

### HTTP Transport

Start the server:

```bash
./thorlens serve --case ./cases/demo --port 8080
```

Configure `.mcp.json`:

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

HTTP transport routes:

| Route | Description |
|-------|-------------|
| `POST /mcp` | Send MCP JSON-RPC messages. |
| `GET /mcp` | Receive HTTP transport notifications. |
| `DELETE /mcp` | End an MCP HTTP session. |
| `GET /mcp/sse` | Establish an SSE compatibility connection. |
| `POST /mcp/message?sessionId=...` | Send messages for SSE clients. |

### Stdio Transport

Stdio mode runs only MCP, without the web UI:

```bash
./thorlens serve --case ./cases/demo --mcp-stdio
```

Example configuration:

```json
{
  "mcpServers": {
    "thor-lens": {
      "command": "/absolute/path/to/thorlens",
      "args": ["serve", "--case", "/absolute/path/to/cases/demo", "--mcp-stdio"]
    }
  }
}
```

### MCP Tool Groups

The MCP server exposes tools for:

- Case information: metadata, object type counts, time kind counts.
- Query and search: filtered event search, event detail, batches, temporal neighborhoods, high-score events.
- Aggregation: time buckets, type buckets, score buckets, filtered counts.
- Analysis: schema and top-entity inspection, object-specific activity,
  related events, source-log line neighborhoods, and time range summaries.
- Tags, comments, bookmarks, selections, exclusion filters, attributed agent
  mutations, and the atomic score-shadow annotation bundle.

## HTTP API

The web UI uses these local API groups:

| Group | Routes |
|-------|--------|
| Setup and case lifecycle | `GET /api/app-state`, `GET /api/cases`, `POST /api/cases/{name}/activate`, `POST /api/case/close`, `DELETE /api/cases/{name}` |
| Browser imports | `POST /api/imports`, `GET /api/imports/{id}`, `GET /api/imports/{id}/diagnostics` |
| Case and counts | `GET /api/meta`, `/api/time-kinds`, `/api/hostname-counts`, `/api/filtered-counts` |
| Buckets | `GET /api/buckets`, `/api/buckets-by-type`, `/api/buckets-by-score` |
| Events | `GET /api/events`, `GET /api/event/{id}`, `GET /api/reference-targets`, `GET /api/case-events` |
| Tags and comments | `GET/POST /api/event/{id}/tags`, `DELETE /api/event/{id}/tags/{tag}`, `GET/POST /api/event/{id}/comments`, `GET/DELETE /api/tags` |
| Bookmarks | `PUT/DELETE /api/event/{id}/bookmark` |
| Case disposition | `PUT/DELETE /api/event/{id}/case-disposition` |
| Selections | `GET/POST /api/selections`, `GET/POST /api/selections/{id}/events`, `DELETE /api/selections/{id}/events/{eventId}` |
| Exclusions | `GET/POST /api/exclusion-filters`, `DELETE /api/exclusion-filters/{id}` |
| Exports | `POST /api/export/selection/{id}`, `POST /api/export/query`, and `GET /api/case-events/export` with `csv`, `html`, or `pdf` format |
| Config | `GET/POST /api/config` |
| Agents | `/api/agents/...` for scenario editing, config, runs, progress, traces, annotations, rollback, pause/resume/stop, and deletion |

## Architecture

```text
Import
THOR JSONL/JSON(.gz) -> importer -> partitioned Parquet + meta.json

Serve
Parquet -> DuckDB -> HTTP API / MCP -> Web UI / LLM tools
SQLite annotations --------------------------^
```

Every timeline event has a deterministic `event_id` derived from stable event fields, so annotations can survive re-imports when the underlying evidence is unchanged.

## Troubleshooting

### Build tools are missing

Install the required toolchain:

```bash
# macOS
brew install go node
xcode-select --install

# Ubuntu/Debian
sudo apt update
sudo apt install golang-go nodejs npm build-essential
```

### Port already in use

Use a different port:

```bash
./thorlens serve --case ./cases/demo --port 9000
```

### The browser still shows an older UI

The production web interface is embedded in the `thorlens` executable. Replacing
the executable with `make build` does not update a server process that is already
running. Stop the existing process, start the newly built `./thorlens serve`
again, and reload the browser tab. Use a hard refresh if the tab still displays
the previous interface.

### Import rejects a JSON file

THOR Lens expects newline-delimited JSON objects, not a single pretty-printed JSON object or JSON array.

### Import is slow

Increase worker count:

```bash
./thorlens import --log ./audit.jsonl --case demo --workers 8
```

### MCP client cannot connect

Check the configured endpoint:

- HTTP transport should use `http://localhost:8080/mcp`.
- SSE clients should connect to `GET /mcp/sse` and send to `POST /mcp/message?sessionId=...`.
- Stdio mode requires a valid binary path and case path.

## License

See [LICENSE](LICENSE) for details.
