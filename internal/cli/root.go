package cli

import (
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "thorlens",
	Short: "THOR Lens - Forensic Timeline Viewer",
	Long: `THOR Lens is a local forensic timeline viewer for THOR v11 audit trail JSONL files.

It provides:
  - Import: Transform audit trail JSONL into normalized timeline events (Parquet)
  - Serve: Local web interface for exploring and annotating events

Workflow:
  1. thorlens import --log <audit.json> --case <name>
  2. thorlens serve --case ./cases/<name>`,
}

func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.AddCommand(importCmd)
	rootCmd.AddCommand(serveCmd)
	rootCmd.Version = version.Version
}

