# THOR Lens contributor context

THOR Lens is a local forensic timeline and investigation workspace for THOR
audit-trail and standard JSON logs. The main application imports evidence into
partitioned Parquet, queries it with DuckDB, stores mutable analyst and agent
annotations in SQLite, and serves a React web interface.

THOR Lens runs in two modes that share one code base: the **workstation**
mode (`thorlens serve` on loopback, no login, imported files only) and the
**service** mode (the container image: network receiver, MCP and web
interface behind an access token). THOR Lens is a service as soon as the
network receiver is on (`--ingest-listen`) or the web interface listens beyond
loopback (`--bind-address`); a workstation's interface shows no receiver. See
"Two modes" in `docs/serving.md`. Do not fork behavior by mode; a mode is a
set of `serve` options.

## Source of truth

- [`README.md`](README.md) is the start for new users: what THOR Lens is,
  installation and upgrade, a first import, receiving scans, connecting AI,
  and links. Keep it short, in tables and short lists; details go into a
  guide. It links to `docs/` with full addresses, because a release archive
  holds it without `docs/`.
- [`docs/importing.md`](docs/importing.md) covers the `import` command,
  timestamps, scores, event IDs and replacing a case.
- [`docs/serving.md`](docs/serving.md) covers the two modes, every `serve`
  option, network access, the container image and health checks.
- [`docs/troubleshooting.md`](docs/troubleshooting.md) lists messages and
  symptoms with their fixes.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) covers building, tests and releases.
- [`docs/http-api.md`](docs/http-api.md) is the complete HTTP API reference.
- [`docs/README.md`](docs/README.md) indexes the focused documentation and
  explains its terms.
- [`docs/MCP.md`](docs/MCP.md) is the canonical MCP transport and tool reference.
- [`scenarios/README.md`](scenarios/README.md) is the canonical scenario-schema
  reference.

When behavior and prose disagree, verify the implementation under `cmd/`,
`internal/`, and `web/src/`, then update the relevant document with the code
change.

## Repository map

```text
cmd/thorlens/          Main CLI
cmd/thorlens-agents/   Optional standalone agent CLI
internal/agents/       Scenario, model-provider, worker, and evaluation code
internal/cli/          Import and serve commands
internal/importer/     THOR JSON/JSONL/Gzip/Zstandard import pipeline
internal/mcp/          MCP tools and transports
internal/server/       HTTP API, case lifecycle, and embedded web assets
internal/storage/      DuckDB, Parquet, and SQLite persistence
internal/timeline/     Normalized event and case metadata types
scenarios/             Built-in scenarios and schema documentation
web/                   React frontend
```

The packages form layers, which `internal/architecture` tests: core
(`importer`, `ingest`, `storage`, `mcp`, `timeline`, `types`, `config` and the
small helper packages) imports only core; `agents` may import core; `server`
may import core and agents; `cli` may import everything. A new package below
`internal/` must be given a layer in that test.

## Build and verify

```bash
make build
make build-agents
make check-licenses
go test ./internal/...

cd web
npm run build
npm run lint
npm test
```

`make check` runs what CI runs on every pull request, with the same commands:
the required-file and `.gitignore` check, `gofmt`, `go vet`,
`go test -race ./...`, `npm ci`, the frontend lint and tests, `make build`,
`make build-agents`, `make check-licenses` and the smoke test. Run it before
handing a change in; it does not run the browser tests.

Frontend tests are Vitest files next to the code (`*.test.ts(x)`). They run
in Node; a test that needs the DOM starts with `// @vitest-environment jsdom`.

`make build` rebuilds the frontend before compiling it into `./thorlens`.
Restart a running server after rebuilding because its embedded frontend does
not change in place. The frontend build in `internal/server/static/dist/` is
ignored by Git and never committed; a binary built without it (`go build`,
`make build-backend` on a fresh clone) serves the committed placeholder page
in `internal/server/static/placeholder/` and logs a warning.

`make build-release` builds what the Release workflow builds for this
platform (archive, SBOM, notices, `SHA256SUMS`) into the ignored `dist/`.
Windows and macOS build and test only in `.github/workflows/platforms.yml`, on
master, tags and nightly; see the Releases section of `CONTRIBUTING.md`.

## Running the application

Start without an active case to use the browser importer and case selector:

```bash
./thorlens serve
```

Or import and open a case explicitly:

```bash
./thorlens import --log <file.jsonl> --case <name>
./thorlens serve --case ./cases/<name>
```

Do not commit case data, raw audit logs, model credentials, or populated agent
configuration files. The one approved audit trail in `testdata/audit/` is the
exception to the audit-log rule; committed tests do not read it (see
[`docs/test-data.md`](docs/test-data.md)).

## MCP

The preferred endpoint is Streamable HTTP at `http://127.0.0.1:8080/mcp`:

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

The endpoint is available only while a service case is active. A receiver-only
service automatically activates its destination after the first queryable
batch. Navigating to Operations does not deactivate it; explicit deactivation
interrupts MCP requests and built-in AI runs, and pauses receiver auto-binding
for the rest of the process. Manual activation restores MCP access; a service
restart restores automatic binding. A Streamable HTTP session belongs to one
case activation: after a close or switch its requests answer `404`, and the
client starts a new session with `initialize`. Older clients may use the legacy SSE
routes at `/mcp/sse` and `/mcp/message`, which `serve` adds only with
`--mcp-legacy-sse`; stdio clients can run:

```bash
./thorlens serve --case ./cases/<name> --mcp-stdio
```

Use read tools to establish case scope and retrieve exact event IDs before
mutating annotations. Agent-created annotations should retain run/scenario
provenance; score-shadow child annotations use the atomic annotation-bundle
tool. See [`docs/MCP.md`](docs/MCP.md) for the complete contract.
