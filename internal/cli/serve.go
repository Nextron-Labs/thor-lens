package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	serveCase   string
	servePort   int
	serveWebDir string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the web interface for a case",
	Long: `Serve starts a local web server for exploring and annotating
timeline events in an imported case.

The server provides:
  - Timeline histogram with bucketed aggregations
  - Paged event list with filtering
  - Event detail view with JSON tree
  - Annotation controls (tags, comments, bookmarks)`,
	Example: `  thorlens serve --case ./cases/demo
  thorlens serve --case ./cases/demo --port 9090`,
	RunE: runServe,
}

func init() {
	serveCmd.Flags().StringVarP(&serveCase, "case", "c", "", "Path to case directory (required)")
	serveCmd.Flags().IntVarP(&servePort, "port", "p", 8080, "HTTP server port")
	serveCmd.Flags().StringVar(&serveWebDir, "web-dir", "", "Path to web frontend directory (for development)")

	serveCmd.MarkFlagRequired("case")
}

func runServe(cmd *cobra.Command, args []string) error {
	// Validate case directory exists
	metaPath := filepath.Join(serveCase, "meta.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing meta.json)", serveCase)
	}

	eventsDir := filepath.Join(serveCase, "events")
	if _, err := os.Stat(eventsDir); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing events/)", serveCase)
	}

	log.Info().
		Str("case", serveCase).
		Int("port", servePort).
		Msg("Starting server")

	cfg := server.Config{
		CaseDir: serveCase,
		Port:    servePort,
		WebDir:  serveWebDir,
	}

	fmt.Printf("\n🔍 THOR Lens Server\n")
	fmt.Printf("   Case: %s\n", serveCase)
	fmt.Printf("   URL:  http://127.0.0.1:%d\n\n", servePort)

	return server.Run(cfg)
}

