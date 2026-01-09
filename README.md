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
./thorlens serve --case <path> [--port N]
```

| Option | Description |
|--------|-------------|
| `--case, -c` | Path to case directory (required) |
| `--port, -p` | HTTP port (default: 8080) |

---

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

---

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

---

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

---

## Event ID Stability

Every timeline event has a deterministic `event_id` derived from:

```
sha256(case_name|object_id|object_type|time_kind|timestamp)[:16]
```

This ensures:
- Same input → same ID (annotations survive re-import)
- 16 hex chars = 64 bits (sufficient for millions of events)

---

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

---

## Performance

Tested on 309 MB audit trail (200,751 records):
- Import: ~4 seconds (4 workers)
- Timeline rows: 575,950 (2.87x expansion from multi-timepoint)
- Parse errors: 0

---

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

---

## License

See [LICENSE](LICENSE) for details.
