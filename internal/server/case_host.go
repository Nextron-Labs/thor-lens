package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/mcp"
	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// caseHost keeps the HTTP listener alive independently of a case. A runtime is
// installed once an existing case is selected or a browser import publishes a
// new one.
type caseHost struct {
	cfg      Config
	casesDir string

	serviceCase

	jobsMu          sync.RWMutex
	jobs            map[string]*importJobState
	activeImportID  string
	importAdmission sync.Mutex
	// uploadReserved is set while a browser upload that was admitted for a
	// free case name is being received. It is guarded by jobsMu and counts as
	// an active import, so launcher mutations refuse at once instead of
	// waiting for the transfer; the upload holds importAdmission only while it
	// decides.
	uploadReserved bool
	// importWorkers counts the browser imports running in the background.
	// Imports are added under jobsMu, and only until shutdown begins.
	importWorkers sync.WaitGroup

	// shutdownCtx is done once the service begins to stop; see
	// shutdownContext and beginShutdown.
	shutdownOnce   sync.Once
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc

	// casesElsewhere is what FindCasesElsewhere found at start.
	casesElsewhere []CasesElsewhere

	removalTokensMu sync.Mutex
	removalTokens   map[string]caseRemovalToken

	// caseWork keeps the saved work counted for the case list (see
	// addSavedWork), by case directory.
	caseWorkMu     sync.Mutex
	caseWork       map[string]cachedCaseWork
	removeCaseTree func(*os.Root, string) error
	ingestion      *ingestionService

	// runImporter runs the importer of a browser import: importer.Run,
	// unless a test replaces it.
	runImporter func(importer.Config) (*importer.Result, error)
}

func newCaseHost(cfg Config) (*caseHost, error) {
	casesDir, err := filepath.Abs(cfg.CasesDir)
	if err != nil {
		return nil, fmt.Errorf("resolve cases directory: %w", err)
	}
	// The launcher owns this directory and creates it on first use. An explicit
	// --case keeps the historical behavior and must not require write access to
	// an unrelated ./cases directory in the current working directory.
	if strings.TrimSpace(cfg.CaseDir) == "" {
		if err := os.MkdirAll(casesDir, 0o755); err != nil {
			return nil, fmt.Errorf("create cases directory: %w", err)
		}
	}
	sweepStaleStaging(casesDir, time.Now())
	host := &caseHost{
		cfg:            cfg,
		casesElsewhere: FindCasesElsewhere(cfg),
		casesDir:       casesDir,
		jobs:           make(map[string]*importJobState),
		removalTokens:  make(map[string]caseRemovalToken),
		removeCaseTree: func(root *os.Root, name string) error {
			return root.RemoveAll(name)
		},
		runImporter: importer.Run,
	}
	return host, nil
}

func (h *caseHost) Close() {
	if h == nil {
		return
	}
	h.beginShutdown()
	if h.ingestion != nil {
		_ = h.ingestion.Close()
	}
	h.waitForImports(importShutdownGrace)
	h.deactivateCase(false)
}

// shutdownContext returns a context that is done once the service begins to
// stop.
func (h *caseHost) shutdownContext() context.Context {
	h.shutdownOnce.Do(func() {
		h.shutdownCtx, h.shutdownCancel = context.WithCancel(context.Background())
	})
	return h.shutdownCtx
}

// beginShutdown cuts off the uploads that are still being received, cancels the
// browser imports that are running and keeps new ones from starting. It holds
// jobsMu, under which an import is added to importWorkers, so every import is
// either counted before shutdown begins or refused.
func (h *caseHost) beginShutdown() {
	h.shutdownContext()
	h.jobsMu.Lock()
	h.shutdownCancel()
	h.jobsMu.Unlock()
}

// importShutdownGrace is how long a stopping service waits for the browser
// imports it cancelled. An import that sees the cancel removes its staging, and
// it sees it in a moment unless it is in the last Parquet flush or one file
// sync. One that is past its last check goes on: renaming the synced staging
// into place publishes the case in one step, and opening it is left to the next
// start. An import that needs longer ends with the process. That publishes at
// most a whole case, and leaves its staging to sweepStaleStaging otherwise.
const importShutdownGrace = 2 * time.Second

// waitForImports waits up to grace for the browser imports running in the
// background. An import that is still running afterwards is reported as
// interrupted and its upload is removed. Its case staging (.<case>.import-*)
// is left to sweepStaleStaging: the import may be renaming it into place, so
// removing it here could publish half a case.
func (h *caseHost) waitForImports(grace time.Duration) {
	finished := make(chan struct{})
	go func() {
		h.importWorkers.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		return
	case <-time.After(grace):
	}
	for _, job := range h.runningImports() {
		snapshot := job.snapshot()
		event := log.Warn().Str("case", snapshot.CaseName).Str("phase", snapshot.Phase)
		staging := filepath.Join(filepath.Dir(job.caseDir), "."+filepath.Base(job.caseDir)+".import-*")
		switch snapshot.Phase {
		case "activating":
			event.Msg("Shutdown interrupted opening a browser-imported case; the case was imported and can be opened from the case list")
		case string(importer.ProgressPhasePublishing), string(importer.ProgressPhaseCompleted):
			event.Str("staging", staging).
				Msg("Shutdown interrupted publishing a browser import; a case listed after the next start is complete, otherwise it has to be imported again")
		default:
			event.Str("staging", staging).
				Msg("Browser import interrupted by shutdown; the case was not created and has to be imported again")
		}
		if err := os.RemoveAll(job.uploadDir); err != nil {
			log.Warn().Err(err).Str("upload_dir", job.uploadDir).
				Msg("Could not remove the upload of an interrupted import; a start removes it once it has been unused for a day")
		}
	}
}

// cancelActiveCaseRequests starts the runtime's close phase without detaching
// it from the host. This lets persistent HTTP transports return before
// http.Server.Shutdown waits for them; the regular host Close path still owns
// case deactivation and resource disposal.
func (h *caseHost) cancelActiveCaseRequests() {
	if h == nil {
		return
	}
	h.runtimeMu.RLock()
	runtime := h.runtime
	h.runtimeMu.RUnlock()
	// beginClose stops the agent runs, which writes to their status store, so
	// it is called after runtimeMu is released; see the lock order on
	// serviceCase. It is safe on a runtime that deactivateCase closes meanwhile.
	runtime.beginClose()
}

func (h *caseHost) registerRoutes(mux *http.ServeMux) {
	// Launcher and import APIs are available before a case exists.
	mux.HandleFunc("GET /api/app-state", h.handleAppState)
	mux.HandleFunc("GET /api/access-token", h.handleAccessToken)
	mux.HandleFunc("GET /api/cases", h.handleListCases)
	mux.HandleFunc("GET /api/cases/{name}/system-info", h.handleCaseSystemInfo)
	mux.HandleFunc("GET /api/cases/{name}/removal-preview", h.handleCaseRemovalPreview)
	mux.HandleFunc("GET /api/cases/{name}/received-logs", h.handleListReceivedLogs)
	mux.HandleFunc("GET /api/cases/{name}/received-logs/archive", h.handleDownloadReceivedLogArchive)
	mux.HandleFunc("GET /api/cases/{name}/received-logs/files/{file}", h.handleDownloadReceivedLog)
	mux.HandleFunc("GET /api/cases/{name}/received-logs/files/{file}/init", h.handleReceivedScanInit)
	mux.HandleFunc("DELETE /api/cases/{name}", h.handleRemoveCase)
	mux.HandleFunc("POST /api/cases/{name}/activate", h.handleActivateCase)
	mux.HandleFunc("POST /api/case/close", h.handleCloseCase)
	mux.HandleFunc("POST /api/imports", h.handleCreateImport)
	mux.HandleFunc("GET /api/imports/{id}", h.handleGetImport)
	mux.HandleFunc("POST /api/imports/{id}/cancel", h.handleCancelImport)
	mux.HandleFunc("GET /api/imports/{id}/diagnostics", h.handleImportDiagnostics)
	mux.HandleFunc("GET /api/ingest", h.handleIngestionState)
	mux.HandleFunc("POST /api/ingest/finalize", h.handleFinalizeIngestion)
	mux.HandleFunc("POST /api/ingest/scans/{scanRef}/removal-preview", h.handlePreviewIngestionScanRemoval)
	mux.HandleFunc("DELETE /api/ingest/scans/{scanRef}", h.handleRemoveIngestionScan)
	mux.HandleFunc("POST /api/ingest/stop", h.handleStopIngestion)
	mux.HandleFunc("POST /api/ingest/health/acknowledge", h.handleAcknowledgeIngestionHealth)
	mux.HandleFunc("/healthz", h.handleHealth)

	// Everything else is delegated to the active case. Returning a structured
	// conflict keeps clients from mistaking the SPA document for API data.
	mux.HandleFunc("/api/", h.handleCaseAPI)
	if mcpServedOnWebPort(h.cfg) {
		h.registerMCPRoutes(mux)
	} else {
		// Do not let the SPA document masquerade as an MCP response when MCP is
		// disabled or has deliberately been moved to its own port.
		h.registerUnavailableMCPRoutes(mux)
	}

	staticHandler, err := getStaticHandler()
	if err != nil {
		// getStaticHandler only fails for an invalid embedded filesystem, which is
		// a build error. Preserve Run's error-returning API through this handler.
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			writeInternalError(w, r, "web interface is not available", err)
		})
		log.Error().Err(err).Msg("Failed to setup static file handler")
		return
	}
	mux.Handle("/", rejectUnknownAPIPaths(staticHandler))
}

// registerMCPRoutes serves Streamable HTTP at /mcp. The legacy SSE routes,
// /mcp/sse (including its POST alias of /mcp) and /mcp/message, are served
// only when serve runs with --mcp-legacy-sse; otherwise they answer a 404 that
// names the flag and /mcp, with or without an open case.
func (h *caseHost) registerMCPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/mcp", h.handleMCP)
	if h.cfg.MCPLegacySSE {
		mux.HandleFunc("/mcp/sse", h.handleMCP)
		mux.HandleFunc("/mcp/message", h.handleMCP)
		return
	}
	legacySSEOff := func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "the legacy MCP SSE transport is off: use the Streamable HTTP endpoint /mcp, or start serve with --mcp-legacy-sse")
	}
	mux.HandleFunc("/mcp/sse", legacySSEOff)
	mux.HandleFunc("/mcp/message", legacySSEOff)
}

func (h *caseHost) registerUnavailableMCPRoutes(mux *http.ServeMux) {
	unavailable := func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "MCP is not available on this port")
	}
	mux.HandleFunc("/mcp", unavailable)
	mux.HandleFunc("/mcp/sse", unavailable)
	mux.HandleFunc("/mcp/message", unavailable)
}

func (h *caseHost) handleCaseAPI(w http.ResponseWriter, r *http.Request) {
	h.runtimeMu.RLock()
	runtime := h.runtime
	if runtime == nil {
		h.runtimeMu.RUnlock()
		writeError(w, http.StatusConflict, "no case is active")
		return
	}
	if expectedActivationID := strings.TrimSpace(r.Header.Get(mcpprotocol.CaseActivationIDHeader)); expectedActivationID != "" && expectedActivationID != runtime.activationID {
		h.runtimeMu.RUnlock()
		writeError(w, http.StatusConflict, "this case was closed or replaced, for example in another browser tab; the request was not carried out")
		return
	}
	request, release, acquired := runtime.acquireRequest(w, r)
	h.runtimeMu.RUnlock()
	if !acquired {
		writeError(w, http.StatusConflict, "no case is active")
		return
	}
	defer release()
	runtime.apiHandler.ServeHTTP(w, request)
}

func (h *caseHost) handleMCP(w http.ResponseWriter, r *http.Request) {
	h.runtimeMu.RLock()
	runtime := h.runtime
	if runtime == nil {
		h.runtimeMu.RUnlock()
		writeNoActiveMCPCase(w, r)
		return
	}
	if runtime.mcpHTTP == nil {
		h.runtimeMu.RUnlock()
		writeError(w, http.StatusNotFound, "MCP is disabled")
		return
	}
	request, release, acquired := runtime.acquireRequest(w, r)
	if !acquired {
		h.runtimeMu.RUnlock()
		writeNoActiveMCPCase(w, r)
		return
	}
	runtime.activeMCPRequests.Add(1)
	h.runtimeMu.RUnlock()
	// A call with a run's token keeps the run's registration alive.
	runtime.agentRuns.touch(strings.TrimSpace(r.Header.Get(mcpprotocol.AgentRunTokenHeader)))
	defer func() {
		runtime.activeMCPRequests.Add(-1)
		release()
	}()

	switch {
	case request.URL.Path == "/mcp":
		runtime.mcpHTTP.ServeHTTP(w, request)
	case request.URL.Path == "/mcp/sse" && request.Method == http.MethodPost:
		cloned := request.Clone(request.Context())
		cloned.URL.Path = "/mcp"
		runtime.mcpHTTP.ServeHTTP(w, cloned)
	case request.URL.Path == "/mcp/sse" && request.Method == http.MethodGet:
		runtime.mcpSSE.ServeHTTP(w, request)
	case request.URL.Path == "/mcp/message" && request.Method == http.MethodPost:
		runtime.mcpSSE.ServeHTTP(w, request)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// writeNoActiveMCPCase answers an MCP request while no case is open: 503,
// except for a request in a Streamable HTTP session. That session belonged to
// a case that is no longer open, so it answers 404, which tells the client to
// start a new session (docs/MCP.md, Streamable HTTP).
func writeNoActiveMCPCase(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(mcpprotocol.SessionIDHeader) != "" {
		writeError(w, http.StatusNotFound, mcp.SessionEndedMessage)
		return
	}
	writeError(w, http.StatusServiceUnavailable, "no case is active")
}

// caseDirForName returns the directory of the case name, which often comes from
// a request. Every path of a case starts with it, so it never returns one
// outside the cases directory.
func (h *caseHost) caseDirForName(name string) (string, error) {
	if err := timeline.ValidateCaseName(name); err != nil {
		return "", err
	}
	// ValidateCaseName refuses such names already. This is the check that
	// guarantees it, and the one that code scanning knows.
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("case directory escapes the configured cases directory")
	}
	return filepath.Join(h.casesDir, name), nil
}
