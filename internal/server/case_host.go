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

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/rs/zerolog/log"
)

// caseHost keeps the HTTP listener alive independently of a case. A runtime is
// installed once an existing case is selected or a browser import publishes a
// new one.
type caseHost struct {
	cfg      Config
	casesDir string

	activationMu sync.Mutex
	runtimeMu    sync.RWMutex
	runtime      *caseRuntime

	receiverBindingMu         sync.RWMutex
	receiverBindingSuppressed bool
	receiverBindingStatus     string
	serviceCaseDeactivated    bool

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

	removalTokensMu sync.Mutex
	removalTokens   map[string]caseRemovalToken
	removeCaseTree  func(*os.Root, string) error
	ingestion       *ingestionService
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
		cfg:           cfg,
		casesDir:      casesDir,
		jobs:          make(map[string]*importJobState),
		removalTokens: make(map[string]caseRemovalToken),
		removeCaseTree: func(root *os.Root, name string) error {
			return root.RemoveAll(name)
		},
	}
	if receiverCaseAutoActivationEnabled(cfg) {
		host.receiverBindingStatus = mcpStatusWaitingForFirstBatch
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
	h.deactivateCase()
}

// shutdownContext returns a context that is done once the service begins to
// stop.
func (h *caseHost) shutdownContext() context.Context {
	h.shutdownOnce.Do(func() {
		h.shutdownCtx, h.shutdownCancel = context.WithCancel(context.Background())
	})
	return h.shutdownCtx
}

// beginShutdown cuts off the uploads that are still being received and keeps
// new browser imports from starting. It holds jobsMu, under which an import is
// added to importWorkers, so every import is either counted before shutdown
// begins or refused.
func (h *caseHost) beginShutdown() {
	h.shutdownContext()
	h.jobsMu.Lock()
	h.shutdownCancel()
	h.jobsMu.Unlock()
}

// importShutdownGrace is how long a stopping service waits for the browser
// imports that are still running. An import cannot be cancelled, so one that
// needs longer ends with the process.
const importShutdownGrace = 2 * time.Second

// waitForImports waits up to grace for the browser imports running in the
// background. An import that is still running afterwards is reported as
// interrupted and its upload is removed. Its case staging (.<case>.import-*)
// is still being written to and is left to sweepStaleStaging.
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
		if snapshot.Status == "activating" {
			event.Msg("Shutdown interrupted opening a browser-imported case; the case was imported and can be opened from the case list")
		} else {
			staging := filepath.Join(filepath.Dir(job.caseDir), "."+filepath.Base(job.caseDir)+".import-*")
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
	if runtime != nil {
		runtime.beginClose()
	}
	h.runtimeMu.RUnlock()
}

// deactivateCase makes the active runtime unavailable before releasing its
// resources. activationMu prevents a replacement runtime from being installed
// until the old one has finished closing.
func (h *caseHost) deactivateCase() bool {
	h.activationMu.Lock()
	defer h.activationMu.Unlock()

	h.runtimeMu.Lock()
	runtime := h.runtime
	h.runtime = nil
	h.runtimeMu.Unlock()
	if runtime == nil {
		return false
	}

	runtime.Close()
	log.Info().Str("case", runtime.meta.CaseName).Str("case_dir", runtime.caseDir).Msg("Case closed")
	return true
}

func (h *caseHost) activateCase(caseDir string) error {
	h.activationMu.Lock()
	defer h.activationMu.Unlock()

	h.runtimeMu.RLock()
	alreadyActive := h.runtime != nil
	h.runtimeMu.RUnlock()
	if alreadyActive {
		return fmt.Errorf("a case is already active")
	}

	absCaseDir, err := filepath.Abs(caseDir)
	if err != nil {
		return fmt.Errorf("resolve case directory: %w", err)
	}
	// One process per case. newCaseRuntime reconciles the case's pending and
	// running agent runs as interrupted by a previous process, so the lock comes
	// first and stays with the runtime until it is closed. The lock is nil when
	// it could not be taken (see lockCase) and the case opens without it.
	lock, err := lockCase(absCaseDir)
	if err != nil {
		return err
	}
	runtime, err := newCaseRuntime(h.cfg, absCaseDir)
	if err != nil {
		_ = lock.Close()
		return fmt.Errorf("open case %s: %w", filepath.Base(absCaseDir), err)
	}
	runtime.lock = lock

	h.runtimeMu.Lock()
	h.runtime = runtime
	h.runtimeMu.Unlock()
	h.clearServiceCaseDeactivated()
	log.Info().Str("case", runtime.meta.CaseName).Str("case_dir", absCaseDir).Msg("Case activated")
	return nil
}

func (h *caseHost) registerRoutes(mux *http.ServeMux) {
	// Launcher and import APIs are available before a case exists.
	mux.HandleFunc("GET /api/app-state", h.handleAppState)
	mux.HandleFunc("GET /api/cases", h.handleListCases)
	mux.HandleFunc("GET /api/cases/{name}/system-info", h.handleCaseSystemInfo)
	mux.HandleFunc("DELETE /api/cases/{name}", h.handleRemoveCase)
	mux.HandleFunc("POST /api/cases/{name}/activate", h.handleActivateCase)
	mux.HandleFunc("POST /api/case/close", h.handleCloseCase)
	mux.HandleFunc("POST /api/imports", h.handleCreateImport)
	mux.HandleFunc("GET /api/imports/{id}", h.handleGetImport)
	mux.HandleFunc("GET /api/imports/{id}/diagnostics", h.handleImportDiagnostics)
	mux.HandleFunc("GET /api/ingest", h.handleIngestionState)
	mux.HandleFunc("POST /api/ingest/finalize", h.handleFinalizeIngestion)
	mux.HandleFunc("POST /api/ingest/scans/{scanRef}/removal-preview", h.handlePreviewIngestionScanRemoval)
	mux.HandleFunc("DELETE /api/ingest/scans/{scanRef}", h.handleRemoveIngestionScan)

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
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusInternalServerError, "web interface is not available")
		})
		log.Error().Err(err).Msg("Failed to setup static file handler")
		return
	}
	mux.Handle("/", rejectUnknownAPIPaths(staticHandler))
}

func (h *caseHost) registerMCPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/mcp", h.handleMCP)
	mux.HandleFunc("/mcp/sse", h.handleMCP)
	mux.HandleFunc("/mcp/message", h.handleMCP)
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
		writeError(w, http.StatusConflict, "active service case changed; return to Operations and reopen the intended case")
		return
	}
	request, release, acquired := runtime.acquireRequest(r)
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
		writeError(w, http.StatusServiceUnavailable, "no case is active")
		return
	}
	if runtime.mcpHTTP == nil {
		h.runtimeMu.RUnlock()
		writeError(w, http.StatusNotFound, "MCP is disabled")
		return
	}
	request, release, acquired := runtime.acquireRequest(r)
	if !acquired {
		h.runtimeMu.RUnlock()
		writeError(w, http.StatusServiceUnavailable, "no case is active")
		return
	}
	runtime.activeMCPRequests.Add(1)
	h.runtimeMu.RUnlock()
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

func validateCaseName(name string) error {
	if name == "" {
		return fmt.Errorf("case name is required")
	}
	if name != strings.TrimSpace(name) {
		return fmt.Errorf("case name must not start or end with whitespace")
	}
	if len(name) > 128 {
		return fmt.Errorf("case name must be 128 characters or fewer")
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return fmt.Errorf("case name must not be a relative or hidden path")
	}
	if filepath.IsAbs(name) || filepath.Clean(name) != filepath.Base(name) || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("case name must not contain path separators")
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return fmt.Errorf("case name must not contain control characters")
		}
	}
	return nil
}

// windowsReservedNames are the device names Windows reserves in every
// directory, also when followed by an extension.
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"COM¹": true, "COM²": true, "COM³": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"LPT¹": true, "LPT²": true, "LPT³": true,
}

// validateNewCaseName checks the name of a case that is about to be created.
// Besides validateCaseName it applies the Windows folder naming rules on every
// platform, so that a case folder can be copied to and opened on any analyst
// system. Existing cases are resolved with validateCaseName alone and stay
// available whatever their name.
func validateNewCaseName(name string) error {
	if err := validateCaseName(name); err != nil {
		return err
	}
	if strings.ContainsAny(name, `<>:"|?*`) {
		return fmt.Errorf(`case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)`)
	}
	if strings.HasSuffix(name, ".") {
		return fmt.Errorf("case name must not end with a period (Windows removes it from folder names)")
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReservedNames[strings.ToUpper(strings.TrimRight(stem, " "))] {
		return fmt.Errorf("case name %q is a device name reserved by Windows", name)
	}
	return nil
}

func (h *caseHost) caseDirForName(name string) (string, error) {
	if err := validateCaseName(name); err != nil {
		return "", err
	}
	candidate := filepath.Join(h.casesDir, name)
	relative, err := filepath.Rel(h.casesDir, candidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("case directory escapes the configured cases directory")
	}
	return candidate, nil
}
