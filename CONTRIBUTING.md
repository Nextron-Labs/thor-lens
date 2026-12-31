# Contributing to THOR Lens

How to build THOR Lens from source, test a change, and make a release. The
repository map and the rules for contributors are in [CLAUDE.md](CLAUDE.md).

## Build from source

```bash
git clone https://github.com/Nextron-Labs/thor-lens.git
cd thor-lens
make build
./thorlens serve
```

| Requirement | Detail |
|---|---|
| Go | 1.26 or later. `go.mod` pins the `go1.26.12` toolchain; an older Go 1.26 downloads it on first use |
| C compiler | gcc or clang; MinGW-w64 gcc on Windows. DuckDB and SQLite are linked through cgo |
| Node.js | `^20.19.0` or `>=22.12.0` for the build (Vite 8). The frontend unit tests need `^22.13.0`, `^24.0.0` or `>=26.0.0` |
| npm | The version bundled with that Node.js |
| Make | Optional, but every common workflow uses it |

<details>
<summary>Install the toolchain</summary>

```bash
# macOS
brew install go node
xcode-select --install

# Ubuntu/Debian
sudo apt update
sudo apt install golang-go nodejs npm build-essential
```

On Windows, put a MinGW-w64 gcc on the `PATH`, for example MSYS2's
`mingw-w64-ucrt-x86_64-gcc`.

</details>

### What the build produces

- `make build` builds the web UI into `internal/server/static/dist/`, which
  Git ignores, and embeds it into `./thorlens`.
- `make build-agents` builds the standalone agent CLI `./thorlens-agents`.
- A plain `go build ./cmd/thorlens` or `go install ./cmd/thorlens` in the clone
  needs no Node.js. That binary serves a page at `/` saying it was built
  without its web interface and logs a warning; the HTTP API and MCP work.
- The module path `github.com/NextronSystems/thor-lens` is not the repository
  address `github.com/Nextron-Labs/thor-lens`, so build from a clone:
  - `go install github.com/Nextron-Labs/thor-lens/cmd/thorlens@latest` fails,
    because the module declares the other path.
  - `go install github.com/NextronSystems/thor-lens/cmd/thorlens@latest`
    downloads the whole module, the 65 MB test log in `testdata/audit/`
    included, and builds the binary without its web interface.

## Architecture

```text
Import
THOR JSONL/JSON/LOG (plain, .gz, .zst, .zstd) -> importer -> partitioned Parquet + meta.json

Receive
THOR JSON Log v3 or v2 -> durable receive spools -> live Parquet generations

Serve
Parquet -> DuckDB -> HTTP API / MCP -> Web UI / LLM tools
SQLite annotations, dispositions, and AI assessments ---------^
```

## Make targets

| Target | Description |
|---|---|
| `make` / `make build` | Build the web UI and `./thorlens` |
| `make build-frontend` | Install the frontend dependencies and build the web UI into `internal/server/static/dist/`, which the binary embeds |
| `make build-backend` | Build `./thorlens` with the last web UI build, without rebuilding it. It says whether it embeds that build, one older than the files in `web/`, or the placeholder page |
| `make build-agents` | Build `./thorlens-agents` |
| `make build-release` | Build a release for this platform into `dist/`, as the Release workflow does ([Releases](#releases)): the web UI from `npm ci`, both binaries, the smoke test, the archive, its SBOM and `SHA256SUMS` |
| `make notices` | Write the third-party notices of this platform's binaries to `dist/THIRD_PARTY_NOTICES.txt` |
| `make check-licenses` | Check the licences of the linked Go modules and production web packages against `.github/third-party-licenses.json` |
| `make check` | What CI runs on every pull request ([below](#make-check)). Run it before you hand a change in |
| `make rebuild` | Rebuild frontend and backend |
| `make dev` | Start the backend for `./cases/demo` on port `8080` |
| `make dev-frontend` | Start the Vite dev server on port `5173` |
| `make serve` | Start the start page (importer and case selector) on port `8080` |
| `make serve CASE=./cases/demo` | Serve one case. Optional `PORT=...` |
| `make import LOG_FILE=./audit.json CASE_NAME=demo` | Import one log file |
| `make test` | Go tests under `./internal/...` |
| `make lint` | Frontend ESLint |
| `make e2e` | The browser test (below). Needs `npm ci` in `web/` and Google Chrome |
| `make clean` | Remove build artifacts, the web UI build included |
| `make clean-all` | Also remove `web/node_modules` |

**Versions.** The binaries carry the release line of `internal/version/VERSION`
and the commit, such as `0.13-4f3d2e6`, or `THORLENS_VERSION=...`. Only
`make build-release` puts the full version into the web UI too; with the other
targets the web UI shows the release line. A plain `go build` reports the
release line.

### make check

`make check` runs these steps with the same commands as CI:

1. the required-file and `.gitignore` check, `gofmt`, `go vet ./...` and
   `go test -race ./...`;
2. `npm ci`, `npm run lint` and `npm test` in `web/`;
3. `make build`, `make build-agents` and `make check-licenses`;
4. the smoke test, on port `18080` or `THORLENS_SMOKE_PORT=...`.

It needs `curl` and `jq` and leaves both binaries built. It does not run the
browser test. The Windows, macOS, vulnerability and fuzz jobs run only in CI.

## Frontend hot reload

```bash
# Terminal 1
make build-backend
./thorlens serve --case ./cases/demo --port 8080

# Terminal 2
cd web
npm install
npm run dev
```

Open [http://127.0.0.1:5173](http://127.0.0.1:5173). Vite forwards API requests
to the Go server on port `8080`, which needs no web UI build for this (its own
port then serves the placeholder page).

## Tests

| Command | What it runs |
|---|---|
| `make check` | Everything CI runs on a pull request, except the browser test |
| `go test ./internal/...` | The Go tests |
| `npm test` in `web/` | The Vitest unit tests (`*.test.ts(x)` next to the code), once. `npm run test:watch` reruns them on every change. Needs Node.js `^22.13.0`, `^24.0.0` or `>=26.0.0` |
| `npm run lint` and `npm run build` in `web/` | ESLint and the production build |
| `make e2e` | The browser test |

**The browser test** (`make e2e`, Playwright, `web/e2e/`):

- **Setup.** Builds the web UI (`npx vite build`) and a binary into a temporary
  directory and serves an empty cases directory on port `18090`
  (`THORLENS_E2E_PORT=...` to change it).
- **Steps.** Drives the installed Google Chrome: imports
  `testdata/standard-log-seeds.jsonl` in the browser, filters the Timeline,
  bookmarks a row in the inspector, and checks the Case view, the built-in
  scenarios on the Agents page and the case in Operations.
- **Guided tours.** As a new browser it meets the
  [guided tours](docs/timeline-ui.md#guided-tours) and leaves each one: it
  skips the start page's tour, steps through the Timeline's, closes the
  details tour with `Esc`, follows the muted-rules tour from a finding to the
  status bar, chooses **Skip all tours** in the Case view and starts a tour
  again with **Tour**.
- **Time.** About 15 seconds with a warm Go build cache.
- **Failure.** Prints the step and what it waited for, and keeps a screenshot
  and a trace in `web/test-results/` and the report in `web/playwright-report/`
  (`npx playwright show-report playwright-report` in `web/`).
- **Browser.** Downloads none: without Google Chrome it fails with `Chromium
  distribution 'chrome' is not found`. CI uses Playwright's Chromium
  (`npx playwright install chromium` in `web/`, then `CI=1 make e2e`).

## Releases

| Topic | Detail |
|---|---|
| Trigger | A version tag such as `v0.13.0` runs the **Release** workflow (`.github/workflows/release.yml`) and uploads the files to a **draft** GitHub release. The tag must be on the release line of `internal/version/VERSION`, such as `v0.13.0` or `v0.13.1` for `0.13` |
| Manual run | `gh workflow run release.yml --ref master`, or **Actions → Release → Run workflow**: the same files, kept as workflow artifacts for seven days |
| Signing | This repository holds no signing key, and its workflows sign nothing. The binaries are unsigned unless the release notes say otherwise |
| Checks | Before the draft is created, `govulncheck` scans the six binaries and `npm audit --omit=dev` the web packages; a finding fails the release |
| Local build | `make build-release` builds this platform into `dist/`. Needs Go, Node.js, a C compiler, `curl` and `jq`, and access to the Go module proxy and the npm registry |

Each platform is built on its own runner, because DuckDB and SQLite are linked
through cgo. Each platform gets:

| File | Contents |
|---|---|
| `thorlens_<version>_<os>_<arch>.tar.gz`, `.zip` for Windows | `thorlens`, `thorlens-agents`, `LICENSE`, `README.md`, `scenarios/` and `THIRD_PARTY_NOTICES.txt` |
| `thorlens_<version>_<os>_<arch>.sbom.cdx.json` | A CycloneDX 1.6 SBOM: the Go modules and standard library that cyclonedx-gomod reads from both binaries, the C libraries DuckDB and SQLite with their CPEs, and the web interface's npm packages, each with its licence |

One `SHA256SUMS` lists the SHA-256 of every archive and SBOM. A release binary
also serves its notices at `/THIRD_PARTY_NOTICES.txt`.

### Platform support

| Platform | Release archive | Built and tested in CI |
|---|---|---|
| Linux amd64 | Yes, built on Ubuntu 22.04 | Every pull request: `go test -race ./...`, the production build and smoke test, frontend lint and tests. Master and nightly: the browser test (`make e2e`) in headless Chromium |
| Windows amd64 | Yes, built on Windows Server 2022 with MinGW-w64 gcc | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| macOS arm64 (Apple silicon) | Yes, built on macOS 15 for macOS 12 or later | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| Linux arm64, macOS amd64 (Intel) | No | No; go-duckdb has libraries for both, so `make build` works there |

| Workflow | Runs on | Also on pull requests that change |
|---|---|---|
| Windows and macOS (`.github/workflows/platforms.yml`) | Pushes to master, version tags, nightly | `platforms.yml`, `go.mod`, `go.sum` |
| Browser test (`.github/workflows/e2e.yml`) | Pushes to master, nightly, and on request (**Actions → Browser test → Run workflow**). A failed run keeps the Playwright report with its trace as the `playwright-report` artifact for 14 days | `web/e2e/`, `e2e.yml`, `web/package-lock.json` |
| Container image (`.github/workflows/container.yml`): builds the image and runs `.github/scripts/container-smoke-test.sh` against it | Pushes to master, and on request | The image or the pinned dependencies |

The nightly runs skip a commit that a successful run has already tested.

### Supply-chain checks

- **Vulnerabilities.** `govulncheck` and `npm audit --omit=dev` run on pushes
  to master, on tags, nightly (`platforms.yml`) and on the release binaries. An
  advisory that the Go code can reach, or any advisory in a shipped web
  package, fails the run. Advisories in Go code that is not called are only
  listed.
- **Licences.** `make check-licenses` runs in the production build of every
  pull request. It fails when a Go module linked on any release platform, or a
  production web package, has a licence outside the allowlist in
  `.github/third-party-licenses.json`, or when a Go module's licence file
  cannot be read. Allowed: MIT, MIT-0, ISC, 0BSD, BSD-2-Clause, BSD-3-Clause,
  Apache-2.0, MPL-2.0, Zlib, Unlicense, CC0-1.0, SQLite's blessing, and the
  SIL Open Font License 1.1 (OFL-1.1) for the fonts Inter and JetBrains Mono.
  The OFL asks that each copy carries the fonts' copyright notice and licence,
  which the notices file does, and that the fonts are not sold on their own.
- **Pinning.** `go.mod` pins the Go toolchain, which `actions/setup-go`
  installs in every job. Every action is pinned by commit SHA.
- **Updates.** Dependabot (`.github/dependabot.yml`) proposes grouped monthly
  minor and patch updates of the Go modules, npm packages and actions. Major
  versions are upgraded as planned work.
- **Security policy.** [SECURITY.md](SECURITY.md) names the supported versions
  and how to verify a release.
