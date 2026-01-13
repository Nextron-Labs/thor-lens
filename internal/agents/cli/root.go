package cli

import (
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "thorlens-agents",
	Short: "THOR Lens Agents - Execute investigation scenarios",
	Long: `THOR Lens Agents executes investigation scenarios defined in YAML against a running THOR Lens MCP server.

Scenarios can query events, analyze them with LLMs, and apply tags/comments/bookmarks to aid analysts.

Workflow:
  1. Start THOR Lens server: thorlens serve --case ./cases/<name> --port 8080
  2. Run scenario: thorlens-agents run --server http://127.0.0.1:8080/sse --scenario ./scenarios/high-score.yaml
  3. View results in web UI`,
}

func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.AddCommand(validateCmd)
	rootCmd.AddCommand(listCmd)
	rootCmd.AddCommand(runCmd)
	rootCmd.Version = version.Version
}
