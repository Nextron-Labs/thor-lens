package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	importLogPath string
	importCase    string
	importWorkers int
)

var importCmd = &cobra.Command{
	Use:   "import",
	Short: "Import THOR audit trail JSONL into a case",
	Long: `Import reads a THOR v11 audit trail JSONL file and produces
a case folder with normalized timeline events in Parquet format.

Each input record may produce multiple timeline events (one per timestamp).
The imported data is immutable - annotations are stored separately.

Supports both uncompressed (.log) and gzipped (.log.gz) files.`,
	Example: `  thorlens import --log ./audit.json --case demo
  thorlens import --log ./audit.json --case demo --workers 8
  thorlens import --log ./audit.log.gz --case demo`,
	RunE: runImport,
}

func init() {
	importCmd.Flags().StringVarP(&importLogPath, "log", "l", "", "Path to THOR audit trail JSONL file (.log or .log.gz) (required)")
	importCmd.Flags().StringVarP(&importCase, "case", "c", "", "Case name (required)")
	importCmd.Flags().IntVarP(&importWorkers, "workers", "w", 4, "Number of parallel workers")

	importCmd.MarkFlagRequired("log")
	importCmd.MarkFlagRequired("case")
}

func runImport(cmd *cobra.Command, args []string) error {
	startTime := time.Now()

	// Validate log file exists
	if _, err := os.Stat(importLogPath); os.IsNotExist(err) {
		return fmt.Errorf("log file not found: %s", importLogPath)
	}

	// Create case directory
	caseDir := filepath.Join("cases", importCase)
	eventsDir := filepath.Join(caseDir, "events")

	if err := os.MkdirAll(eventsDir, 0755); err != nil {
		return fmt.Errorf("failed to create case directory: %w", err)
	}

	log.Info().
		Str("log", importLogPath).
		Str("case", importCase).
		Str("case_dir", caseDir).
		Int("workers", importWorkers).
		Msg("Starting import")

	// Run the importer
	cfg := importer.Config{
		LogPath:   importLogPath,
		CaseName:  importCase,
		CaseDir:   caseDir,
		EventsDir: eventsDir,
		Workers:   importWorkers,
	}

	result, err := importer.Run(cfg)
	if err != nil {
		return fmt.Errorf("import failed: %w", err)
	}

	duration := time.Since(startTime)

	log.Info().
		Int64("input_lines", result.InputLines).
		Int64("timeline_rows", result.TimelineRows).
		Int64("parse_errors", result.ParseErrors).
		Dur("duration", duration).
		Msg("Import complete")

	fmt.Printf("\nImport Summary:\n")
	fmt.Printf("  Case:          %s\n", importCase)
	fmt.Printf("  Input lines:   %d\n", result.InputLines)
	fmt.Printf("  Timeline rows: %d\n", result.TimelineRows)
	fmt.Printf("  Parse errors:  %d\n", result.ParseErrors)
	fmt.Printf("  Duration:      %s\n", duration.Round(time.Millisecond))
	fmt.Printf("  Output:        %s\n", caseDir)

	return nil
}

