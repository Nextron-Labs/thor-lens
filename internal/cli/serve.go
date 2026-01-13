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
	serveCase       string
	servePort       int
	serveWebDir     string
	serveMCPStdio   bool
	serveMCPPort    int
	serveScenarioDir string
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
  - Annotation controls (tags, comments, bookmarks)
  - MCP server for Claude Code integration (optional)

MCP Server Modes:
  - --mcp-stdio: Enable MCP server over stdio (no HTTP server, MCP only)
  - --mcp-port: Control MCP HTTP/SSE port (default=same as HTTP port, 0=disabled, N=specific port)
  
When MCP is enabled, both HTTP transport (at /mcp) and SSE transport (at /mcp/sse) are available.`,
	Example: `  thorlens serve --case ./cases/demo
  thorlens serve --case ./cases/demo --port 9090
  thorlens serve --case ./cases/demo --mcp-stdio
  thorlens serve --case ./cases/demo --mcp-port 0
  thorlens serve --case ./cases/demo --port 8080 --mcp-port 9091`,
	RunE: runServe,
}

func init() {
	serveCmd.Flags().StringVarP(&serveCase, "case", "c", "", "Path to case directory (required)")
	serveCmd.Flags().IntVarP(&servePort, "port", "p", 8080, "HTTP server port")
	serveCmd.Flags().StringVar(&serveWebDir, "web-dir", "", "Path to web frontend directory (for development)")
	serveCmd.Flags().BoolVar(&serveMCPStdio, "mcp-stdio", false, "Enable MCP server over stdio (for Claude Code integration). When enabled, only MCP is available, no HTTP server.")
	serveCmd.Flags().IntVar(&serveMCPPort, "mcp-port", -1, "MCP SSE port for HTTP integration (default=same as HTTP port, 0=disabled, N=specific port). Available at http://127.0.0.1:<port>/mcp/sse")
	serveCmd.Flags().StringVar(&serveScenarioDir, "scenario-dir", "", "Path to scenarios directory (default: ./scenarios)")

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
		CaseDir:     serveCase,
		Port:        servePort,
		WebDir:      serveWebDir,
		MCPStdio:    serveMCPStdio,
		MCPPort:     serveMCPPort,
		ScenarioDir: serveScenarioDir,
	}

	if serveMCPStdio {
		fmt.Fprintf(os.Stderr, "\n🔍 THOR Lens MCP Server (stdio)\n")
		fmt.Fprintf(os.Stderr, "   Case: %s\n\n", serveCase)
	} else {
		fmt.Printf("\n🔍 THOR Lens Server\n")
		fmt.Printf("   Case: %s\n", serveCase)
		fmt.Printf("   URL:  http://127.0.0.1:%d\n", servePort)
		if serveMCPPort != 0 {
			if serveMCPPort < 0 {
				// Default: same port as HTTP
				fmt.Printf("   MCP:  http://127.0.0.1:%d/mcp/sse\n", servePort)
			} else {
				// Specific port
				fmt.Printf("   MCP:  http://127.0.0.1:%d/mcp/sse\n", serveMCPPort)
			}
		}
		fmt.Println()
	}

	return server.Run(cfg)
}

