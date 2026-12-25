# THOR Lens Makefile
# ==================
# Build and development automation

.PHONY: all build build-frontend build-backend build-agents build-release notices check-licenses \
	install clean clean-all dev dev-frontend rebuild import serve test lint help

# Default target
all: build

# The version: the release line from internal/version/VERSION, the only place
# that names it, and the commit, such as 0.11-4f3d2e6. The binaries get it with
# -X; build-release builds it into the web UI as well. Other builds show the
# release line in the web UI. Override it for a release:
# make build-release THORLENS_VERSION=0.11.0
THORLENS_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null)
THORLENS_VERSION ?= $(shell cat internal/version/VERSION)$(if $(THORLENS_COMMIT),-$(THORLENS_COMMIT))
GO_LDFLAGS = -X github.com/NextronSystems/thor-lens/internal/version.Version=$(THORLENS_VERSION)

# The web UI build that the binary embeds. Vite writes it here and Git ignores
# it; without it, the binary serves the committed placeholder page instead.
WEB_UI_INDEX := internal/server/static/dist/index.html

# Full build (frontend + backend). The backend must start only after Vite has
# finished replacing the directory that Go embeds, including under `make -j`.
build: build-frontend
	@$(MAKE) build-backend
	@echo "✅ Build complete!"
	@echo "   Run: ./thorlens serve"

# Install frontend dependencies
install:
	@echo "📦 Installing frontend dependencies..."
	cd web && npm install

# Build frontend (React + Vite)
build-frontend: install
	@echo "🔨 Building frontend..."
	@# Remove the pre-embed output so an already-running legacy backend cannot
	@# serve a newly built UI against its older API surface.
	rm -rf web/dist
	cd web && npm run build
	@echo "   Output: internal/server/static/dist/ (embedded in the Go binary)"

# Build backend (Go). It embeds the web UI that build-frontend last built and
# does not rebuild it, so that Go changes, and the Vite dev server, need no
# Node.js build; `make build` rebuilds both. It says which UI it embeds.
build-backend:
	@echo "🔨 Building backend..."
	@if [ ! -f $(WEB_UI_INDEX) ]; then \
		echo "   ⚠️  No web UI build: the binary serves a placeholder page. Run 'make build' for the web UI."; \
	elif [ -n "$$(find web/src web/public web/index.html -newer $(WEB_UI_INDEX) 2>/dev/null | head -n 1)" ]; then \
		echo "   ⚠️  web/ changed after the last web UI build: the binary embeds that older UI. Run 'make build' to rebuild it."; \
	else \
		echo "   Embedding the web UI built in internal/server/static/dist/"; \
	fi
	go build -ldflags "$(GO_LDFLAGS)" -o thorlens ./cmd/thorlens
	@echo "   Output: thorlens"

# Build agents binary
build-agents:
	@echo "🔨 Building agents binary..."
	go build -ldflags "$(GO_LDFLAGS)" -o thorlens-agents ./cmd/thorlens-agents
	@echo "   Output: thorlens-agents"

# Build a release for this machine's OS and architecture into dist/, as the
# release workflow does on each runner: an archive with both binaries,
# LICENSE, README.md, scenarios/ and THIRD_PARTY_NOTICES.txt, its CycloneDX
# SBOM and SHA256SUMS, with THORLENS_VERSION in the web UI and the binaries.
# Nothing is signed: Nextron signs releases outside this repository.
build-release: export THORLENS_VERSION := $(THORLENS_VERSION)
build-release:
	./.github/scripts/build-release.sh

# Write the third-party notices for this machine's binaries to dist/; the web
# packages' licence texts need `npm ci` in web/ first.
notices:
	@mkdir -p dist
	node .github/scripts/third-party.mjs --notices dist/THIRD_PARTY_NOTICES.txt

# Check the licences of the Go modules linked on every release platform and of
# the web interface's production packages against .github/third-party-licenses.json.
check-licenses:
	node .github/scripts/third-party.mjs --check

# Run the gates that every pull request's CI runs (.github/workflows/test.yml
# and build.yml), with the same commands: the required-file and .gitignore
# check, gofmt, go vet, go test -race, npm ci and the frontend lint and tests,
# the production build of both binaries, the licence check and the smoke test.
# It leaves ./thorlens and ./thorlens-agents built. Not included: the browser
# tests and the Windows, macOS, vulnerability and fuzz jobs of platforms.yml.
# The smoke test serves on port 18080; set THORLENS_SMOKE_PORT for another.
.PHONY: check
check:
	./.github/scripts/check-required-files.sh
	@echo "🔍 Checking Go formatting..."
	@unformatted="$$(gofmt -l cmd internal)"; \
	if [ -n "$$unformatted" ]; then \
		echo "These files are not gofmt-formatted (run gofmt -w):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	go vet ./...
	go test -race ./...
	cd web && npm ci
	cd web && npm run lint
	cd web && npm test
	@$(MAKE) build
	@$(MAKE) build-agents
	@$(MAKE) check-licenses
	./.github/scripts/smoke-test.sh
	@echo "✅ All pull-request checks passed."

# Clean build artifacts
clean:
	@echo "🧹 Cleaning build artifacts..."
	rm -f thorlens thorlens-agents
	rm -rf dist
	rm -rf web/dist
	rm -rf internal/server/static/dist
	rm -rf web/node_modules/.vite
	@echo "   Done!"

# Deep clean (including node_modules)
clean-all: clean
	@echo "🧹 Removing node_modules..."
	rm -rf web/node_modules

# Run Go tests
test:
	@echo "🧪 Running tests..."
	go test -v ./internal/...

# Development mode: start backend server
# Use this with `make dev-frontend` in another terminal for hot reload
dev:
	@echo "🚀 Starting backend server..."
	@echo "   API: http://127.0.0.1:8080"
	@echo ""
	@echo "   For hot reload, run 'make dev-frontend' in another terminal"
	./thorlens serve --case ./cases/demo --port 8080

# Development mode: start Vite dev server with hot reload
dev-frontend:
	@echo "🚀 Starting Vite dev server..."
	@echo "   UI: http://127.0.0.1:5173 (proxies API to :8080)"
	cd web && npm run dev

# Quick rebuild after code changes
rebuild: build
	@echo "✅ Rebuild complete!"

# Import a test case (requires LOG_FILE to be set)
import:
ifndef LOG_FILE
	$(error LOG_FILE is not set. Usage: make import LOG_FILE=./path/to/audit.json CASE_NAME=demo)
endif
ifndef CASE_NAME
	$(error CASE_NAME is not set. Usage: make import LOG_FILE=./path/to/audit.json CASE_NAME=demo)
endif
	@echo "📥 Importing $(LOG_FILE) as case '$(CASE_NAME)'..."
	./thorlens import --log $(LOG_FILE) --case $(CASE_NAME)

# Start the browser importer/case selector, or serve a specific case with CASE.
serve:
ifndef CASE
	./thorlens serve --port $(or $(PORT),8080)
else
	./thorlens serve --case $(CASE) --port $(or $(PORT),8080)
endif

# Lint frontend
lint:
	@echo "🔍 Linting frontend..."
	cd web && npm run lint

# Run the browser test (web/e2e/) against a fresh build: the web UI, and a
# binary in a temporary directory that serves an empty cases directory there
# on port THORLENS_E2E_PORT (default 18090). It needs `npm ci` in web/ and,
# outside CI, Google Chrome; CI installs Playwright's Chromium instead.
.PHONY: e2e
e2e:
	@echo "🧪 Running the browser test..."
	@e2e_dir="$$(mktemp -d "$${TMPDIR:-/tmp}/thorlens-e2e.XXXXXX")" && trap 'rm -rf "$$e2e_dir"' EXIT && \
	(cd web && npx vite build) && \
	go build -o "$$e2e_dir/thorlens" ./cmd/thorlens && \
	cp -R scenarios "$$e2e_dir/scenarios" && \
	cd web && THORLENS_E2E_DIR="$$e2e_dir" npx playwright test --config e2e/playwright.config.ts

# Help
help:
	@echo "THOR Lens - Build Automation"
	@echo ""
	@echo "Usage: make [target]"
	@echo ""
	@echo "Build targets:"
	@echo "  all            Build everything (default)"
	@echo "  build          Build frontend and backend"
	@echo "  build-frontend Build the React frontend for embedding"
	@echo "  build-backend  Build Go backend with the last web UI build"
	@echo "  build-agents   Build agents binary (thorlens-agents)"
	@echo "  build-release  Build a release archive, SBOM and SHA256SUMS in dist/ (THORLENS_VERSION)"
	@echo "  notices        Write the third-party notices to dist/THIRD_PARTY_NOTICES.txt"
	@echo "  check-licenses Check third-party licences against the allowlist"
	@echo "  check          Run the checks of every pull request's CI"
	@echo "  rebuild        Quick rebuild after changes"
	@echo "  install        Install frontend dependencies only"
	@echo ""
	@echo "Development:"
	@echo "  dev            Start backend server (port 8080)"
	@echo "  dev-frontend   Start Vite dev server with hot reload (port 5173)"
	@echo "  test           Run Go tests"
	@echo "  lint           Lint frontend code"
	@echo "  e2e            Run the browser test against a fresh build"
	@echo ""
	@echo "Utilities:"
	@echo "  clean          Remove build artifacts"
	@echo "  clean-all      Remove build artifacts and node_modules"
	@echo "  import         Import a log file (LOG_FILE=... CASE_NAME=...)"
	@echo "  serve          Start the browser importer, or open CASE=./cases/demo"
	@echo "  help           Show this help"
	@echo ""
	@echo "Examples:"
	@echo "  make                          # Full build"
	@echo "  make rebuild                  # Quick rebuild after changes"
	@echo "  make serve                    # Start browser importer"
	@echo "  make serve CASE=./cases/demo  # Open a case immediately"
	@echo "  make import LOG_FILE=./audit.json CASE_NAME=mycase"
