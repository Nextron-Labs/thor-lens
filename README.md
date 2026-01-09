# THOR Lens

A forensic timeline viewer for THOR v11 audit trail JSONL logs. Import once, query a lot.

## Overview

THOR Lens transforms large THOR audit trail files (hundreds of MB) into an interactive timeline explorer with:

- **Streaming import** - Parses JSONL without loading into memory
- **Multi-timepoint extraction** - One audit record → multiple timeline events
- **Immutable evidence** - Imported data stored in Parquet, never modified
- **Mutable annotations** - Tags, comments, bookmarks stored separately in SQLite
- **Local web UI** - Dark-themed interface with histogram, filters, and keyboard navigation

## Quick Start

```bash
# Build everything (frontend + backend)
make build

# Import an audit trail
./thorlens import --log ./audit.json --case demo

# Start the web interface
./thorlens serve --case ./cases/demo --port 8080
```

Then open http://127.0.0.1:8080 in your browser.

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

## CLI Commands

### Import

```bash
thorlens import --log <path> --case <name> [--workers N]
```

Reads a THOR v11 audit trail JSONL file and produces normalized timeline events.

**Options:**
- `--log, -l` - Path to JSONL file (required)
- `--case, -c` - Case name (required)
- `--workers, -w` - Parallel workers (default: 4)

### Serve

```bash
thorlens serve --case <path> [--port N]
```

Starts a local web server for timeline exploration.

**Options:**
- `--case, -c` - Path to case directory (required)
- `--port, -p` - HTTP port (default: 8080)

## Web UI

Built with React + Mantine for a modern, professional look.

### Layout

- **Header** - Case name, time range, settings
- **Histogram** - Click buckets to zoom, DateTimePicker for precise range
- **Filters** - Object types, time kinds, search, bookmarked/tagged
- **Event List** - Paged timeline with keyboard navigation
- **Detail Pane** - Tabs for Overview, JSON, Reasons, References

### Keyboard Shortcuts

| Key | Action |
|-----|--------|
| `j` | Next event |
| `k` | Previous event |
| `Enter` | Open detail pane |
| `t` | Add tag |
| `b` | Toggle bookmark |
| `/` | Focus search |

### Predefined Tags

- suspicious, benign, IOC
- lateral-movement, persistence, exfiltration
- needs-review, false-positive

## API Endpoints

### Event Queries (DuckDB over Parquet)

| Endpoint | Description |
|----------|-------------|
| `GET /api/meta` | Case metadata |
| `GET /api/buckets` | Time-bucket aggregations |
| `GET /api/events` | Paged event list |
| `GET /api/event/:id` | Full event detail |

### Annotations (SQLite)

| Endpoint | Description |
|----------|-------------|
| `GET/POST /api/event/:id/tags` | Manage tags |
| `GET/POST /api/event/:id/comments` | Manage comments |
| `PUT/DELETE /api/event/:id/bookmark` | Toggle bookmark |
| `GET/POST /api/selections` | Named event sets |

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

## Development

### Backend

```bash
# Run tests
go test ./internal/...

# Build with version
go build -ldflags "-X github.com/NextronSystems/thor-lens/internal/version.Version=1.0.0" ./cmd/thorlens
```

### Frontend

The web UI is built with React, TypeScript, Vite, and Mantine v7.

```bash
cd web

# Install dependencies
npm install

# Development server (hot reload) - proxies API to Go backend
npm run dev

# Production build (outputs to web/dist/)
npm run build
```

During development, run both:
1. `./thorlens serve --case ./cases/demo` (Go backend on :8080)
2. `cd web && npm run dev` (Vite dev server on :5173 with API proxy)

For production, build the frontend first (`npm run build`), then the Go server automatically serves from `web/dist/`.

## Performance

Tested on 309 MB audit trail (200,751 records):
- Import: ~4 seconds (4 workers)
- Timeline rows: 575,950 (2.87x expansion from multi-timepoint)
- Parse errors: 0

## License

See [LICENSE](LICENSE) for details.
