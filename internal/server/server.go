package server

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

//go:embed static
var staticFS embed.FS

// Config holds server configuration
type Config struct {
	CaseDir  string
	Port     int
	WebDir   string // Optional: path to web/dist for development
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

	// Create API handlers
	api := NewAPIHandler(queryEngine, annotations, cfg.CaseDir)

	// Setup routes
	mux := http.NewServeMux()

	// API routes
	mux.HandleFunc("GET /api/meta", api.HandleMeta)
	mux.HandleFunc("GET /api/buckets", api.HandleBuckets)
	mux.HandleFunc("GET /api/buckets-by-type", api.HandleBucketsByType)
	mux.HandleFunc("GET /api/buckets-by-score", api.HandleBucketsByScore)
	mux.HandleFunc("GET /api/tags", api.HandleListAllTags)
	mux.HandleFunc("GET /api/time-kinds", api.HandleTimeKinds)
	mux.HandleFunc("GET /api/filtered-counts", api.HandleFilteredCounts)
	mux.HandleFunc("GET /api/config", api.HandleGetConfig)
	mux.HandleFunc("POST /api/config", api.HandleSetConfig)
	mux.HandleFunc("GET /api/events", api.HandleEvents)
	mux.HandleFunc("GET /api/event/{id}", api.HandleEventDetail)

	// Annotation routes
	mux.HandleFunc("GET /api/event/{id}/tags", api.HandleGetTags)
	mux.HandleFunc("POST /api/event/{id}/tags", api.HandleAddTag)
	mux.HandleFunc("DELETE /api/event/{id}/tags/{tag}", api.HandleDeleteTag)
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

	// Static files (web UI)
	staticHandler, err := getStaticHandler(cfg.WebDir)
	if err != nil {
		return fmt.Errorf("failed to setup static file handler: %w", err)
	}
	mux.Handle("/", staticHandler)

	// Start server
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	log.Info().Str("addr", addr).Msg("Server listening")

	return http.ListenAndServe(addr, mux)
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
