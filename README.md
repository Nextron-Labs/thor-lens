# THOR Lens

A forensic timeline viewer for THOR v11 audit trail JSONL logs. Import once, query a lot.

## Overview

THOR Lens transforms large THOR audit trail files (hundreds of MB) into an interactive timeline explorer with:

- **Streaming import** - Parses JSONL without loading into memory
- **Multi-timepoint extraction** - One audit record → multiple timeline events
- **Immutable evidence** - Imported data stored in Parquet, never modified
- **Mutable annotations** - Tags, comments, bookmarks stored separately in SQLite
- **Local web UI** - Dark-themed interface with histogram, filters, and keyboard navigation

## Prerequisites

Before getting started, make sure you have the following installed:

| Requirement | Version | Check Command |
|-------------|---------|---------------|
| **Go** | 1.21+ | `go version` |
| **Node.js** | 18+ | `node --version` |
| **npm** | 9+ | `npm --version` |
| **Make** | any | `make --version` |

### Installing Prerequisites

**macOS (with Homebrew):**
```bash
brew install go node
```

**Ubuntu/Debian:**
```bash
sudo apt update
sudo apt install golang-go nodejs npm build-essential
```

**Windows (with Chocolatey):**
```powershell
choco install golang nodejs
```

## Setup Guide

### Step 1: Clone the Repository

```bash
git clone https://github.com/NextronSystems/thor-lens.git
cd thor-lens
```

### Step 2: Build the Application

This builds both the React frontend and Go backend:

```bash
make build
```

This will:
1. Install npm dependencies (`npm install`)
2. Build the frontend (`npm run build` → outputs to `web/dist/`)
3. Compile the Go backend (`go build` → outputs `./thorlens`)

### Step 3: Import Your Audit Trail

```bash
./thorlens import --log /path/to/your/audit.jsonl --case mycase
```

This creates a new case folder under `./cases/mycase/` with:
- Partitioned Parquet files for fast querying
- Metadata about the import

**Example:**
```bash
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1
```

### Step 4: Start the Web Server

```bash
./thorlens serve --case ./cases/mycase --port 8080
```

### Step 5: Open in Browser

Navigate to **http://127.0.0.1:8080** in your web browser.

That's it! You should see the THOR Lens interface with your timeline data.

---

## Quick Reference

### Make Targets

| Target | Description |
|--------|-------------|
| `make` | Full build (frontend + backend) |
| `make rebuild` | Quick rebuild after code changes |
| `make dev` | Start backend server on :8080 |
| `make dev-frontend` | Start Vite dev server with hot reload on :5173 |
| `make test` | Run Go tests |
| `make clean` | Remove build artifacts |
| `make help` | Show all available targets |

### CLI Commands

**Import an audit trail:**
```bash
./thorlens import --log <path> --case <name> [--workers N]
```

| Option | Description |
|--------|-------------|
| `--log, -l` | Path to JSONL file (required) |
| `--case, -c` | Case name (required) |
| `--workers, -w` | Parallel workers (default: 4) |

**Start the web server:**
```bash
./thorlens serve --case <path> [--port N] [--mcp-stdio] [--mcp-port N]
```

| Option | Description |
|--------|-------------|
| `--case, -c` | Path to case directory (required) |
| `--port, -p` | HTTP port (default: 8080) |
| `--mcp-stdio` | Enable MCP server over stdio (no HTTP server, MCP only) |
| `--mcp-port` | MCP HTTP/SSE port (default=same as HTTP port, 0=disabled, N=specific port) |

**Examples:**
```bash
# Standard web server with MCP enabled on same port (default)
# MCP endpoint: http://localhost:8080/mcp
./thorlens serve --case ./cases/demo --port 8080

# Web server with MCP disabled
./thorlens serve --case ./cases/demo --mcp-port 0

# Web server with MCP on separate port
# MCP endpoint: http://localhost:9091/mcp
./thorlens serve --case ./cases/demo --port 8080 --mcp-port 9091

# MCP stdio mode (no HTTP server, MCP only)
./thorlens serve --case ./cases/demo --mcp-stdio
```

## Screenshots 

![Screenshot 1](images/thor-lens-front-page.png)

## Agentic Workflows (Agents)

THOR Lens includes an autonomous agent system that can analyze forensic timelines using LLMs. Agents process user-defined scenarios (YAML files) to automatically tag, comment, and bookmark findings.

### Overview

Agents use LLMs to:
- **Analyze events** - Understand context and severity of forensic events
- **Make decisions** - Determine which events need attention
- **Annotate findings** - Tag suspicious items, add explanatory comments, and bookmark important events
- **Adapt dynamically** - Create investigation plans based on mission descriptions and adjust as they discover new information

![Agent Management Interface](images/llm-agents-1.png)

### Key Features

- **Scenario-based workflows** - Define investigation goals in YAML files
- **Multiple LLM providers** - Support for OpenAI, Anthropic, Ollama (local), and Gemini
- **Real-time monitoring** - Watch agents work in the web UI with live thinking logs
- **Pattern detection** - Automatically skip repetitive events to avoid noise
- **Goal-driven** - Agents work towards specific investigation goals and can conclude when objectives are met
- **Markdown comments** - Agents can add detailed markdown-formatted comments explaining their findings

![Agent Configuration](images/llm-agents-2.png)

### Using Agents

1. **Configure LLM Settings** - Click "Configure LLM" in the Agents page to set up your preferred provider (API keys, models, etc.)

2. **Start an Agent** - Click "Start Agent" and select:
   - A scenario to run
   - Execution mode (single agent/single scenario, single agent/all scenarios, or multiple agents)

3. **Monitor Progress** - Watch agents work in real-time:
   - See thinking logs showing the agent's reasoning
   - Track todo progress (processed, pending, skipped)
   - View statistics (events analyzed, tags applied, comments added)

4. **Review Results** - After completion, review:
   - Tags applied to events
   - Comments explaining findings
   - Bookmarks on important events

![Agent Run Details](images/llm-agents-3.png)

### Scenario Format

Scenarios are YAML files that define investigation missions. They can be placed in `./scenarios/` (supports subfolders). Example:

```yaml
name: Top score neighborhood triage
description: >
  Identify and analyze high-scoring events and their temporal context.

goals:
  - id: find-high-score
    description: "Identify events with detection scores >= 70"
    success_criteria: "All high-score events have been reviewed"

limits:
  max_events_per_step: 50
  max_total_actions: 200
  max_runtime: 30m

mission: |
  Goal: Find and analyze events with high detection scores (>= 70).
  
  What to do:
    1) Query for events with score >= 70
    2) For each high-score event, get surrounding context (events within 5 minutes)
    3) Analyze the event and its context to understand the activity
    4) Tag suspicious items, add comments explaining findings, bookmark critical events
    5) Look for related events (same entity, same time window)
```

### Agent Capabilities

- **Dynamic planning** - Agents create their own investigation steps based on mission descriptions
- **Context awareness** - Agents retrieve surrounding events to understand activity chains
- **Pattern recognition** - Automatically detect and skip repetitive patterns
- **Goal evaluation** - Agents check progress against goals and can conclude when objectives are met
- **Conservative annotation** - Only tags/comments events with clear justification

### CLI Usage

You can also run agents from the command line:

```bash
# Validate a scenario
./thorlens-agents validate --scenario ./scenarios/built-in/top-score-neighborhood.yaml

# Run a scenario with debug logging
./thorlens-agents run --scenario ./scenarios/built-in/top-score-neighborhood.yaml --debug

# List available scenarios
./thorlens-agents list
```

For more details, see:
- [Agent Configuration Guide](docs/agents/config.md)
- [Scenario Format Documentation](docs/agents/scenarios.md)

## Keyboard Shortcuts

| Key | Action |
|-----|--------|
| `↑` / `↓` | Navigate events |
| `←` / `→` | Hide/show detail pane |
| `b` | Toggle bookmark |
| `t` | Focus tag input |
| `/` | Focus search |
| `f` | Add entity to exclusion filters |
| `p` | Add parent path to exclusion filters |
| `d` | Clear brush selection on histogram |
| `c` | Clear search |
| `Esc` | Close detail pane |

---

## Architecture

```
Import Phase (Immutable)
┌──────────────┐     ┌──────────┐     ┌─────────────┐
│ THOR JSONL   │────▶│ Importer │────▶│ Parquet     │
│ (309 MB)     │     │ (stream) │     │ (partitioned)│
└──────────────┘     └──────────┘     └─────────────┘

Query Phase
┌─────────────┐     ┌────────┐     ┌─────────┐     ┌────────┐
│ Parquet     │────▶│ DuckDB │────▶│ HTTP    │────▶│ Web UI │
│ (events)    │     │ (views)│     │ API     │     │        │
└─────────────┘     └────────┘     └─────────┘     └────────┘
                                        ▲
┌─────────────┐                         │
│ SQLite      │─────────────────────────┘
│ (annotations)│
└─────────────┘
```

## Case Folder Structure

```
./cases/<name>/
├── meta.json              # Import metadata (immutable)
├── events/                # Parquet files (immutable)
│   ├── date=2024-11-14/
│   │   └── part-0000.parquet
│   └── ...
└── annotations.sqlite     # Tags, comments, bookmarks (mutable)
```

---

## Web UI Features

### Layout

- **Header** - Case name, time range, settings
- **Histogram** - Brush-select time ranges, click buckets to zoom
- **Filters** - Object types, time kinds, search, score filter, exclusions
- **Event Table** - Resizable columns, infinite scroll
- **Detail Pane** - Tabs for Overview, JSON, Reasons, References

### Predefined Tags

- suspicious, benign, IOC
- lateral-movement, persistence, exfiltration
- needs-review, false-positive

### Histogram Features

- **Count mode** - Bars colored by event type
- **Score mode** - Bars colored by max score (hot = high score)
- **Brush selection** - Click and drag to filter to a time range
- **Quick presets** - 2 days, 7 days, 30 days, 3 months, All

## API Endpoints

### Event Queries (DuckDB over Parquet)

| Endpoint | Description |
|----------|-------------|
| `GET /api/meta` | Case metadata |
| `GET /api/buckets` | Time-bucket aggregations |
| `GET /api/buckets-by-type` | Buckets with type breakdown |
| `GET /api/buckets-by-score` | Buckets with score aggregations |
| `GET /api/events` | Paged event list |
| `GET /api/event/:id` | Full event detail |

### Annotations (SQLite)

| Endpoint | Description |
|----------|-------------|
| `GET/POST /api/event/:id/tags` | Manage tags |
| `GET/POST /api/event/:id/comments` | Manage comments |
| `PUT/DELETE /api/event/:id/bookmark` | Toggle bookmark |
| `GET/POST /api/selections` | Named event sets |
| `GET/POST/DELETE /api/exclusion-filters` | Manage exclusion filters |

## Development

### Running in Development Mode

For active development with hot reload:

**Terminal 1 - Go backend:**
```bash
./thorlens serve --case ./cases/demo --port 8080
```

**Terminal 2 - Vite dev server:**
```bash
cd web
npm run dev
```

Open **http://localhost:5173** - the Vite dev server proxies API requests to the Go backend.

### Backend Development

```bash
# Run tests
go test ./internal/...

# Build with version
go build -ldflags "-X github.com/NextronSystems/thor-lens/internal/version.Version=1.0.0" ./cmd/thorlens
```

### Frontend Development

```bash
cd web

# Install dependencies
npm install

# Development server (hot reload)
npm run dev

# Production build
npm run build

# Type check
npm run build  # tsc is run as part of build
```

## MCP Server

THOR Lens includes a Model Context Protocol (MCP) server that enables Claude Code and other MCP-compatible tools to interact with your forensic timeline data. The MCP server provides comprehensive tools for querying, analyzing, and annotating events.

### MCP Server Modes

**1. Stdio Mode:**
```bash
./thorlens serve --case ./cases/demo --mcp-stdio
```
This mode runs the MCP server over stdio (no HTTP server, MCP only). When using this mode, only the MCP server is available.

**2. HTTP Transport Mode:**
```bash
./thorlens serve --case ./cases/demo
```
This mode enables MCP HTTP transport (StreamableHTTPServer) by default on the same port as the HTTP server. The MCP endpoint is available at `http://127.0.0.1:<port>/mcp`. To use a different port, use `--mcp-port N`, or to disable MCP use `--mcp-port 0`.

**HTTP Transport endpoints:**
- `POST /mcp` - Send JSON-RPC messages (standard MCP HTTP transport)
- `GET /mcp` - Listen for notifications (polling)
- `DELETE /mcp` - End session

**SSE Transport endpoints** (also enabled for clients that need SSE):
- `GET /mcp/sse` - Establish SSE connection and get sessionId
- `POST /mcp/message?sessionId=xxx` - Send messages via SSE

**Note:** Both HTTP and SSE transports are enabled simultaneously. Claude Code's HTTP transport uses the `/mcp` endpoint.

### MCP Tools Available (41 tools)

The MCP server provides comprehensive tools for timeline analysis:

**Case Information (3):**
- `get_case_info` - Case metadata, time range, event counts
- `get_object_type_counts` - Event counts by type (File, Process, etc.)
- `get_time_kind_counts` - Event counts by time kind (CREATED, MODIFIED, etc.)

**Query & Search (5):**
- `search_events` - Search timeline events with comprehensive filtering
- `get_event` - Get full event details by ID
- `get_events_by_ids` - Batch retrieve multiple events by their IDs
- `get_events_around_time` - Get events within a time window for temporal correlation
- `get_high_score_events` - Find suspicious activity (score > threshold)

**Aggregation (4):**
- `get_time_buckets` - Time-bucketed event counts
- `get_buckets_by_type` - Time buckets with type breakdown
- `get_buckets_by_score` - Time buckets with score aggregations
- `get_filtered_counts` - Event counts with current filters applied

**Analysis (2):**
- `find_related_events` - Find events related by entity or time proximity
- `summarize_time_range` - Get summaries of events in time ranges

**Tags (6):**
- `list_tags` - List all tags in the case
- `get_event_tags` - Get tags for a specific event
- `add_tag` - Add a tag to an event
- `remove_tag` - Remove a tag from an event
- `get_events_by_tags` - Find events with specific tags
- `bulk_add_tag` - Add a tag to multiple events at once

**Comments (2):**
- `add_comment` - Add a comment to an event
- `get_event_comments` - Get comments for an event

**Bookmarks (4):**
- `set_bookmark` - Bookmark an event
- `remove_bookmark` - Remove a bookmark
- `list_bookmarks` - List all bookmarks
- `get_bookmarked_events` - Get all bookmarked events

**Selections (6):**
- `create_selection` - Create a named event selection
- `list_selections` - List all selections
- `get_selection_events` - Get events in a selection
- `add_to_selection` - Add an event to a selection
- `remove_from_selection` - Remove an event from a selection
- `bulk_add_to_selection` - Add multiple events to a selection

**Exclusion Filters (3):**
- `add_exclusion_filter` - Add an exclusion filter
- `list_exclusion_filters` - List all exclusion filters
- `remove_exclusion_filter` - Remove an exclusion filter

### Using MCP with Claude Code

Claude Code supports two MCP transport modes: **stdio** and **HTTP**. Both are supported.

#### Option 1: Stdio Mode (Recommended)

Stdio mode is simpler and requires no network configuration:

1. Create or edit `.mcp.json` in your project root (or `~/.claude.json` for user-wide configuration):
```json
{
  "mcpServers": {
    "thor-lens": {
      "command": "./thorlens",
      "args": ["serve", "--case", "./cases/demo", "--mcp-stdio"]
    }
  }
}
```

2. Replace `./thorlens` with the full path to the thorlens binary if it's not in your PATH.
3. Replace `./cases/demo` with the path to your case directory.

4. Restart Claude Code to connect to the MCP server.

#### Option 2: HTTP Transport Mode

HTTP transport allows you to switch cases without restarting Claude Code:

1. Start the server:
```bash
./thorlens serve --case ./cases/demo --port 8080
```

2. Create or edit `.mcp.json`:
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

3. Restart Claude Code to connect to the MCP server.

**Note:** The HTTP transport uses the `/mcp` endpoint (not `/mcp/sse`). The server automatically handles both HTTP and SSE transports simultaneously.

**Troubleshooting:**
- If Claude Code cannot connect via stdio, ensure the thorlens binary is executable and the case path is correct
- If Claude Code cannot connect via HTTP, verify the server is running on the specified port
- Check that the case directory contains `meta.json` and an `events/` subdirectory
- Verify the MCP server is running by checking Claude Code's debug logs

## Event ID Stability

Every timeline event has a deterministic `event_id` derived from:

```
sha256(case_name|object_id|object_type|time_kind|timestamp)[:16]
```

This ensures:
- Same input → same ID (annotations survive re-import)
- 16 hex chars = 64 bits (sufficient for millions of events)

## Object Type Registry

The importer handles 34 object types from THOR v11:

| Category | Types |
|----------|-------|
| Files | file |
| Processes | process, process handle, process connection, process start |
| Registry | registry key, registry value |
| System | Windows service, scheduled task, autorun entry |
| Network | firewall rule, network share, named pipe |
| Artifacts | AmCache entry, shim cache entry, shellbag entry, jump list entry |
| Logs | eventlog entry, log line |
| Web | web page visit, web download |
| SRUM | SRUM Resource Usage Entry |
| Other | environment variable, Windows user, user profile, WMI startup command, antivirus exclusion |

Each type has a handler that extracts:
- Timestamps (from `timestamps` map + nested object fields)
- Title (short display name)
- Entity (primary identifier like path or PID)

## Performance

Tested on 309 MB audit trail (200,751 records):
- Import: ~4 seconds (4 workers)
- Timeline rows: 575,950 (2.87x expansion from multi-timepoint)
- Parse errors: 0

## Troubleshooting

### "Command not found: make"

Install build tools:
- macOS: `xcode-select --install`
- Ubuntu: `sudo apt install build-essential`
- Windows: Use Git Bash or install Make via Chocolatey

### "go: command not found"

Make sure Go is installed and in your PATH:
```bash
export PATH=$PATH:/usr/local/go/bin
```

### "npm: command not found"

Install Node.js which includes npm:
- macOS: `brew install node`
- Ubuntu: `sudo apt install nodejs npm`

### Port already in use

Change the port:
```bash
./thorlens serve --case ./cases/mycase --port 9000
```

### Import is slow

Increase the number of workers:
```bash
./thorlens import --log audit.jsonl --case mycase --workers 8
```

## License

See [LICENSE](LICENSE) for details.
