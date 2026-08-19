package cli

import (
	"os"

	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

const defaultCasesDir = "./cases"

var debugMode bool

var rootCmd = &cobra.Command{
	Use:   "thorlens",
	Short: "THOR Lens - Forensic Timeline Viewer",
	Long: `THOR Lens is a local forensic timeline viewer for THOR v11 audit trail JSONL files.

It provides:
  - Import: Transform audit trail JSONL into normalized timeline events (Parquet)
  - Serve: Local web interface for exploring and annotating events

Quick start:
  thorlens serve

This opens the browser-based case importer and case selection. The existing
command-line workflow remains available:
  1. thorlens import --log <audit.json> --case <name>
  2. thorlens serve --case ./cases/<name>`,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Configure logging based on debug flag
		if debugMode {
			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
			log.Debug().Msg("Debug logging enabled")
		} else {
			zerolog.SetGlobalLevel(zerolog.InfoLevel)
			log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: "3:04PM"})
		}
	},
}

func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().BoolVar(&debugMode, "debug", false, "Enable debug logging")
	rootCmd.AddCommand(importCmd)
	rootCmd.AddCommand(serveCmd)
	rootCmd.Version = version.Version
}
