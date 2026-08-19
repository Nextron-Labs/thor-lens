package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	serveCase        string
	serveCasesDir    string
	servePort        int
	serveWebDir      string
	serveMCPStdio    bool
	serveMCPPort     int
	serveScenarioDir string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the web interface",
	Long: `Serve starts a local web server. Without --case, the web interface
lets you import an audit trail log or open an existing case. With --case, the
specified case opens immediately for exploring and annotating timeline events.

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
	Example: `  thorlens serve
  thorlens serve --cases-dir ./investigations
  thorlens serve --case ./cases/demo
  thorlens serve --case ./cases/demo --port 9090
  thorlens serve --case ./cases/demo --mcp-stdio
  thorlens serve --case ./cases/demo --mcp-port 0
  thorlens serve --case ./cases/demo --port 8080 --mcp-port 9091`,
	RunE: runServe,
}

func init() {
	serveCmd.Flags().StringVarP(&serveCase, "case", "c", "", "Path to a case directory to open immediately")
	serveCmd.Flags().StringVar(&serveCasesDir, "cases-dir", defaultCasesDir, "Directory containing cases and receiving browser imports")
	serveCmd.Flags().IntVarP(&servePort, "port", "p", 8080, "HTTP server port")
	serveCmd.Flags().StringVar(&serveWebDir, "web-dir", "", "Path to web frontend directory (for development)")
	serveCmd.Flags().BoolVar(&serveMCPStdio, "mcp-stdio", false, "Enable MCP server over stdio (for Claude Code integration). When enabled, only MCP is available, no HTTP server.")
	serveCmd.Flags().IntVar(&serveMCPPort, "mcp-port", -1, "MCP SSE port for HTTP integration (default=same as HTTP port, 0=disabled, N=specific port). Available at http://127.0.0.1:<port>/mcp/sse")
	serveCmd.Flags().StringVar(&serveScenarioDir, "scenario-dir", "", "Path to scenarios directory (default: ./scenarios)")
}

func runServe(cmd *cobra.Command, args []string) error {
	if err := validateServeOptions(serveCase, serveMCPStdio); err != nil {
		return err
	}

	logEvent := log.Info().
		Str("cases_dir", serveCasesDir).
		Int("port", servePort).
		Bool("mcp_stdio", serveMCPStdio)
	if serveCase != "" {
		logEvent = logEvent.Str("case", serveCase)
	}
	logEvent.Msg("Starting server")

	cfg := buildServerConfig()
	printServeBanner(cmd.OutOrStdout(), cmd.ErrOrStderr(), cfg)

	return server.Run(cfg)
}

func validateServeOptions(caseDir string, mcpStdio bool) error {
	if caseDir == "" {
		if mcpStdio {
			return fmt.Errorf("--case is required when --mcp-stdio is used")
		}
		return nil
	}

	metaPath := filepath.Join(caseDir, "meta.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing meta.json)", caseDir)
	}

	eventsDir := filepath.Join(caseDir, "events")
	if _, err := os.Stat(eventsDir); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing events/)", caseDir)
	}

	return nil
}

func buildServerConfig() server.Config {
	return server.Config{
		CaseDir:     serveCase,
		CasesDir:    serveCasesDir,
		Port:        servePort,
		WebDir:      serveWebDir,
		MCPStdio:    serveMCPStdio,
		MCPPort:     serveMCPPort,
		ScenarioDir: serveScenarioDir,
	}
}

func printServeBanner(stdout, stderr io.Writer, cfg server.Config) {
	if cfg.MCPStdio {
		fmt.Fprintln(stderr, "\n🔍 THOR Lens MCP Server (stdio)")
		fmt.Fprintf(stderr, "   Case: %s\n\n", cfg.CaseDir)
		return
	}

	fmt.Fprintln(stdout, "\n🔍 THOR Lens Server")
	if cfg.CaseDir != "" {
		fmt.Fprintf(stdout, "   Case: %s\n", cfg.CaseDir)
	} else {
		fmt.Fprintf(stdout, "   Cases: %s\n", cfg.CasesDir)
	}
	fmt.Fprintf(stdout, "   URL:  http://127.0.0.1:%d\n", cfg.Port)
	if cfg.CaseDir == "" {
		fmt.Fprintln(stdout, "   Open the URL to import an audit trail log or open an existing case.")
	}
	if cfg.MCPPort != 0 {
		suffix := ""
		if cfg.CaseDir == "" {
			suffix = " (available after a case is opened)"
		}
		if cfg.MCPPort < 0 {
			// Default: same port as HTTP
			fmt.Fprintf(stdout, "   MCP:  http://127.0.0.1:%d/mcp/sse%s\n", cfg.Port, suffix)
		} else {
			// Specific port
			fmt.Fprintf(stdout, "   MCP:  http://127.0.0.1:%d/mcp/sse%s\n", cfg.MCPPort, suffix)
		}
	}
	fmt.Fprintln(stdout)
}
