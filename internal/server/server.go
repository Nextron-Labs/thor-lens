package server

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"os"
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
	CasesDir    string // Root used by the no-case launcher for imports and saved cases (default: ./cases)
	Port        int
	WebDir      string // Optional: path to built frontend assets for development
	MCPStdio    bool   // Enable MCP over stdio
	MCPPort     int    // MCP SSE port (-1=default same as HTTP, 0=disabled, N=specific port)
	ScenarioDir string // Optional: path to scenarios directory (default: ./scenarios in current working directory)
}

// Run starts the HTTP server
func Run(cfg Config) error {
	// Stdio has no browser in which a case can be selected or imported, so it
	// intentionally keeps the historical requirement for an explicit case.
	if cfg.MCPStdio {
		if strings.TrimSpace(cfg.CaseDir) == "" {
			return fmt.Errorf("--mcp-stdio requires --case")
		}
		queryEngine, err := storage.NewDuckDBEngine(cfg.CaseDir)
		if err != nil {
			return fmt.Errorf("failed to initialize query engine: %w", err)
		}
		defer queryEngine.Close()

		annotations, err := storage.NewAnnotationsStore(cfg.CaseDir)
		if err != nil {
			return fmt.Errorf("failed to initialize annotations store: %w", err)
		}
		defer annotations.Close()
		return mcp.RunStdio(queryEngine, annotations, cfg.CaseDir)
	}

	if strings.TrimSpace(cfg.CasesDir) == "" {
		cfg.CasesDir = "cases"
	}
	host, err := newCaseHost(cfg)
	if err != nil {
		return err
	}
	defer host.Close()

	if strings.TrimSpace(cfg.CaseDir) != "" {
		if err := host.activateCase(cfg.CaseDir); err != nil {
			return err
		}
	}

	mux := http.NewServeMux()
	host.registerRoutes(mux)

	// Start server
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	log.Info().Str("addr", addr).Msg("Server listening")

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	return server.ListenAndServe()
}

// getStaticHandler returns a handler for static files. An explicit directory
// can override the UI during development; release binaries use the React build
// embedded from internal/server/static.
func getStaticHandler(webDir string) (http.Handler, error) {
	// Check for explicit web directory
	if webDir != "" {
		if info, err := os.Stat(webDir); err == nil && info.IsDir() {
			log.Info().Str("dir", webDir).Msg("Serving frontend from local directory")
			return spaHandler(http.Dir(webDir)), nil
		}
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
