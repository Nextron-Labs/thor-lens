package server

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

//go:embed static
var staticFS embed.FS

// Config holds server configuration
type Config struct {
	CaseDir     string
	Port        int
	WebDir      string // Optional: path to web/dist for development
	MCPStdio    bool   // Enable MCP over stdio
	MCPPort     int    // MCP SSE port (-1=default same as HTTP, 0=disabled, N=specific port)
	ScenarioDir string // Optional: path to scenarios directory (default: ./scenarios in current working directory)
}

// Run starts the HTTP server
func Run(cfg Config) error {
	// Initialize DuckDB query engine
	queryEngine, err := storage.NewDuckDBEngine(cfg.CaseDir)
	if err != nil {
		return fmt.Errorf("failed to initialize query engine: %w", err)
	}
	defer queryEngine.Close()

	// Initialize SQLite annotations store
	annotations, err := storage.NewAnnotationsStore(cfg.CaseDir)
	if err != nil {
		return fmt.Errorf("failed to initialize annotations store: %w", err)
	}
	defer annotations.Close()

	// If stdio mode, run MCP server and block
	if cfg.MCPStdio {
		return mcp.RunStdio(queryEngine, annotations, cfg.CaseDir)
	}

	// Initialize agent service
	agentService, err := NewAgentService(cfg.CaseDir, cfg.ScenarioDir)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to initialize agent service (agents will not be available)")
		agentService = nil
	} else {
		defer agentService.Close()

		// Set MCP server URL for agent workers to use
		mcpPort := cfg.Port
		if cfg.MCPPort > 0 {
			mcpPort = cfg.MCPPort
		}
		mcpURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)
		agentService.SetMCPServerURL(mcpURL)
		log.Debug().Str("mcp_url", mcpURL).Msg("Agent service configured with MCP URL")
	}

	// Create API handlers
	api := NewAPIHandler(queryEngine, annotations, cfg.CaseDir, agentService)

	// Setup routes
	mux := http.NewServeMux()

	// API routes
	mux.HandleFunc("GET /api/meta", api.HandleMeta)
	mux.HandleFunc("GET /api/buckets", api.HandleBuckets)
	mux.HandleFunc("GET /api/buckets-by-type", api.HandleBucketsByType)
	mux.HandleFunc("GET /api/buckets-by-score", api.HandleBucketsByScore)
	mux.HandleFunc("GET /api/tags", api.HandleListAllTags)
	mux.HandleFunc("DELETE /api/tags", api.HandleClearAllTags)
	mux.HandleFunc("GET /api/time-kinds", api.HandleTimeKinds)
	mux.HandleFunc("GET /api/hostname-counts", api.HandleHostnameCounts)
	mux.HandleFunc("GET /api/filtered-counts", api.HandleFilteredCounts)
	mux.HandleFunc("GET /api/config", api.HandleGetConfig)
	mux.HandleFunc("POST /api/config", api.HandleSetConfig)
	mux.HandleFunc("GET /api/events", api.HandleEvents)
	mux.HandleFunc("GET /api/reference-targets", api.HandleReferenceTargets)
	mux.HandleFunc("GET /api/case-events", api.HandleCaseEvents)
	mux.HandleFunc("GET /api/case-events/export", api.HandleCaseEventsExport)
	mux.HandleFunc("GET /api/event/{id}", api.HandleEventDetail)

	// Annotation routes
	mux.HandleFunc("GET /api/event/{id}/tags", api.HandleGetTags)
	mux.HandleFunc("POST /api/event/{id}/tags", api.HandleAddTag)
	mux.HandleFunc("DELETE /api/event/{id}/tags/{tag}", api.HandleDeleteTag)
	mux.HandleFunc("PUT /api/event/{id}/case-disposition", api.HandleDismissCaseEvent)
	mux.HandleFunc("DELETE /api/event/{id}/case-disposition", api.HandleRestoreCaseEvent)
	mux.HandleFunc("GET /api/event/{id}/comments", api.HandleGetComments)
	mux.HandleFunc("POST /api/event/{id}/comments", api.HandleAddComment)
	mux.HandleFunc("PUT /api/event/{id}/bookmark", api.HandleSetBookmark)
	mux.HandleFunc("DELETE /api/event/{id}/bookmark", api.HandleDeleteBookmark)

	// Selection routes
	mux.HandleFunc("GET /api/selections", api.HandleListSelections)
	mux.HandleFunc("POST /api/selections", api.HandleCreateSelection)
	mux.HandleFunc("GET /api/selections/{id}/events", api.HandleGetSelectionEvents)
	mux.HandleFunc("POST /api/selections/{id}/events", api.HandleAddToSelection)
	mux.HandleFunc("DELETE /api/selections/{id}/events/{eventId}", api.HandleRemoveFromSelection)

	// Export routes
	mux.HandleFunc("POST /api/export/selection/{id}", api.HandleExportSelection)
	mux.HandleFunc("POST /api/export/query", api.HandleExportQuery)

	// Exclusion filter routes
	mux.HandleFunc("GET /api/exclusion-filters", api.HandleGetExclusionFilters)
	mux.HandleFunc("POST /api/exclusion-filters", api.HandleAddExclusionFilter)
	mux.HandleFunc("DELETE /api/exclusion-filters/{id}", api.HandleRemoveExclusionFilter)

	// Agent routes (if agent service is available)
	if agentService != nil {
		mux.HandleFunc("GET /api/agents/runs", api.HandleListAgentRuns)
		mux.HandleFunc("GET /api/agents/runs/{run_id}", api.HandleGetAgentRun)
		mux.HandleFunc("POST /api/agents/runs", api.HandleStartAgentRun)
		mux.HandleFunc("POST /api/agents/runs/all", api.HandleStartAllScenarios)
		mux.HandleFunc("POST /api/agents/runs/batch", api.HandleStartBatchAgentRuns)
		mux.HandleFunc("POST /api/agents/runs/{run_id}/stop", api.HandleStopAgentRun)
		mux.HandleFunc("POST /api/agents/runs/{run_id}/pause", api.HandlePauseAgentRun)
		mux.HandleFunc("POST /api/agents/runs/{run_id}/resume", api.HandleResumeAgentRun)
		mux.HandleFunc("GET /api/agents/runs/{run_id}/steps", api.HandleGetAgentRunSteps)
		mux.HandleFunc("GET /api/agents/runs/{run_id}/stats", api.HandleGetAgentRunStats)
		mux.HandleFunc("GET /api/agents/runs/{run_id}/thinking", api.HandleGetAgentThinking)
		mux.HandleFunc("GET /api/agents/runs/{run_id}/annotations", api.HandleGetAgentRunAnnotations)
		mux.HandleFunc("POST /api/agents/runs/{run_id}/revert-annotations", api.HandleRevertAgentRunAnnotations)
		mux.HandleFunc("GET /api/agents/runs/{run_id}/progress", api.HandleGetAgentProgress)
		mux.HandleFunc("DELETE /api/agents/runs/{run_id}", api.HandleDeleteAgentRun)
		mux.HandleFunc("GET /api/agents/config", api.HandleGetAgentConfig)
		mux.HandleFunc("POST /api/agents/config", api.HandleSaveAgentConfig)
		mux.HandleFunc("GET /api/agents/scenarios", api.HandleListScenarios)
		mux.HandleFunc("GET /api/agents/scenarios/content", api.HandleGetScenario)
		mux.HandleFunc("PUT /api/agents/scenarios/content", api.HandleSaveScenario)
		log.Info().Msg("Agent API endpoints enabled")
	}

	// MCP SSE routes (if enabled)
	// MCPPort semantics: -1=default (same port), 0=disabled, >0=specific port
	if cfg.MCPPort != 0 {
		mcpHandler, err := mcp.NewHandler(queryEngine, annotations, cfg.CaseDir)
		if err != nil {
			return fmt.Errorf("failed to initialize MCP handler: %w", err)
		}

		// If MCPPort < 0 (default), use same port as HTTP, otherwise use specified port
		mcpPort := cfg.Port
		if cfg.MCPPort > 0 {
			mcpPort = cfg.MCPPort
		}
		baseURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)

		// HTTP transport (StreamableHTTPServer) - standard MCP HTTP transport
		// Handles POST/GET/DELETE directly at /mcp endpoint (stateless, no sessions)
		// This is what Claude Code's HTTP transport uses
		httpServer := mcpHandler.ServeHTTP()

		// Register HTTP transport at exact path /mcp (standard endpoint)
		mux.Handle("/mcp", httpServer)

		// Handle POST to /mcp/sse for Claude Code compatibility (if it POSTs there)
		// Route it to StreamableHTTPServer which handles POST requests
		mux.HandleFunc("POST /mcp/sse", func(w http.ResponseWriter, r *http.Request) {
			// Route POST /mcp/sse to StreamableHTTPServer at /mcp
			r.URL.Path = "/mcp"
			httpServer.ServeHTTP(w, r)
		})

		// SSE transport (SSEServer) - for clients that need SSE protocol
		// Requires GET /mcp/sse first to establish SSE connection, then POST /mcp/message
		sseServer := mcpHandler.ServeSSE(baseURL)
		mux.HandleFunc("GET /mcp/sse", sseServer.ServeHTTP)      // SSE connection (GET only)
		mux.HandleFunc("POST /mcp/message", sseServer.ServeHTTP) // SSE messages (POST with sessionId)

		log.Info().Str("base_url", baseURL).Msg("MCP server enabled (HTTP + SSE transport)")
	}

	// Static files (web UI)
	staticHandler, err := getStaticHandler(cfg.WebDir)
	if err != nil {
		return fmt.Errorf("failed to setup static file handler: %w", err)
	}
	mux.Handle("/", rejectUnknownAPIPaths(staticHandler))

	// Start server
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	log.Info().Str("addr", addr).Msg("Server listening")

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	return server.ListenAndServe()
}

// getStaticHandler returns a handler for static files.
// It checks for a local web/dist directory first (for development),
// then falls back to embedded static files.
func getStaticHandler(webDir string) (http.Handler, error) {
	// Check for explicit web directory
	if webDir != "" {
		if info, err := os.Stat(webDir); err == nil && info.IsDir() {
			log.Info().Str("dir", webDir).Msg("Serving frontend from local directory")
			return spaHandler(http.Dir(webDir)), nil
		}
	}

	// Check for web/dist relative to working directory
	if info, err := os.Stat("web/dist"); err == nil && info.IsDir() {
		absPath, _ := filepath.Abs("web/dist")
		log.Info().Str("dir", absPath).Msg("Serving frontend from local web/dist directory")
		return spaHandler(http.Dir("web/dist")), nil
	}

	// Fall back to embedded static files
	staticContent, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	log.Info().Msg("Serving frontend from embedded static files")
	return http.FileServer(http.FS(staticContent)), nil
}

// spaHandler wraps a file server to handle SPA routing.
// For any path that doesn't exist, it serves index.html.
type spaFileHandler struct {
	root http.FileSystem
}

func spaHandler(root http.FileSystem) http.Handler {
	return &spaFileHandler{root: root}
}

func rejectUnknownAPIPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "API endpoint not found")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *spaFileHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Try to open the requested path
	path := r.URL.Path
	if path == "/" {
		path = "/index.html"
	}

	f, err := h.root.Open(path)
	if err != nil {
		// If not found, serve index.html for SPA routing
		f, err = h.root.Open("/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		r.URL.Path = "/index.html"
	}
	f.Close()

	http.FileServer(h.root).ServeHTTP(w, r)
}
