package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	importLogPaths    []string
	importLogDir      string
	importCase        string
	importWorkers     int
	importReplace     bool
	importLogTimezone string
)

var importCmd = &cobra.Command{
	Use:   "import",
	Short: "Import THOR logs into a case",
	Long: `Import reads THOR log files and produces a case folder with normalized
timeline events in Parquet format.

Supports two formats (auto-detected):
  - Audit trail JSONL (THOR v11 audit trail with id, object, timestamps)
  - Standard THOR JSON logs (v1/v2/v3 with time, hostname, level, module)

Multiple files can be imported into a single case, enabling cross-host analysis.
Supports both uncompressed (.jsonl, .json) and gzipped (.gz) files.

Imports are staged and published only after all evidence and diagnostics are
written successfully. Existing cases are rejected unless --replace is used.`,
	Example: `  thorlens import --log ./audit.jsonl --case demo
  thorlens import --log ./host1.json --log ./host2.json --case multi-host
  thorlens import --log-dir ./scan-outputs/ --case campaign
  thorlens import --log ./audit.log.gz --case demo --workers 8
  thorlens import --log ./audit.jsonl --case demo --replace`,
	RunE: runImport,
}

func init() {
	importCmd.Flags().StringSliceVarP(&importLogPaths, "log", "l", nil, "Path to THOR log file(s) - can be specified multiple times")
	importCmd.Flags().StringVar(&importLogDir, "log-dir", "", "Import all log files from a directory")
	importCmd.Flags().StringVarP(&importCase, "case", "c", "", "Case name (required)")
	importCmd.Flags().IntVarP(&importWorkers, "workers", "w", 4, "Number of parallel workers")
	importCmd.Flags().BoolVar(&importReplace, "replace", false, "Replace an existing case after a successful staged import")
	importCmd.Flags().StringVar(&importLogTimezone, "log-timezone", importer.DefaultLogTimezone, "Timezone for log timestamps without an offset (IANA name or Local)")

	importCmd.MarkFlagRequired("case")
}

// collectLogPaths gathers all log file paths from --log and --log-dir flags
func collectLogPaths() ([]string, error) {
	var paths []string

	// Add explicit --log paths
	paths = append(paths, importLogPaths...)

	// Add files from --log-dir
	if importLogDir != "" {
		entries, err := os.ReadDir(importLogDir)
		if err != nil {
			return nil, fmt.Errorf("failed to read log directory: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := strings.ToLower(entry.Name())
			if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json") ||
				strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".jsonl.gz") ||
				strings.HasSuffix(name, ".json.gz") || strings.HasSuffix(name, ".log.gz") {
				paths = append(paths, filepath.Join(importLogDir, entry.Name()))
			}
		}
	}

	return dedupeCompressedLogPairs(paths), nil
}

func dedupeCompressedLogPairs(paths []string) []string {
	present := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		present[filepath.Clean(path)] = struct{}{}
	}

	seen := make(map[string]struct{}, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		cleanPath := filepath.Clean(path)
		if _, ok := seen[cleanPath]; ok {
			continue
		}
		if strings.HasSuffix(strings.ToLower(cleanPath), ".gz") {
			uncompressedPath := strings.TrimSuffix(cleanPath, ".gz")
			if _, ok := present[uncompressedPath]; ok {
				continue
			}
		}
		seen[cleanPath] = struct{}{}
		result = append(result, path)
	}

	return result
}

func runImport(cmd *cobra.Command, args []string) error {
	startTime := time.Now()

	paths, err := collectLogPaths()
	if err != nil {
		return err
	}

	if len(paths) == 0 {
		return fmt.Errorf("no log files specified; use --log or --log-dir")
	}
	if importWorkers < 1 {
		return fmt.Errorf("workers must be at least 1")
	}
	if err := validateCaseName(importCase); err != nil {
		return err
	}

	// Validate all files exist
	for _, p := range paths {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return fmt.Errorf("log file not found: %s", p)
		}
	}

	caseDir := filepath.Join("cases", importCase)
	eventsDir := filepath.Join(caseDir, "events")

	log.Info().
		Int("files", len(paths)).
		Str("case", importCase).
		Str("case_dir", caseDir).
		Int("workers", importWorkers).
		Str("log_timezone", importLogTimezone).
		Msg("Starting import")

	// Run the importer
	cfg := importer.Config{
		LogPaths:    paths,
		CaseName:    importCase,
		CaseDir:     caseDir,
		EventsDir:   eventsDir,
		Workers:     importWorkers,
		Replace:     importReplace,
		LogTimezone: importLogTimezone,
	}

	result, err := importer.Run(cfg)
	if err != nil {
		return fmt.Errorf("import failed: %w", err)
	}

	duration := time.Since(startTime)

	log.Info().
		Int64("input_lines", result.InputLines).
		Int64("normalized_lines", result.NormalizedLines).
		Int64("fallback_lines", result.FallbackLines).
		Int64("timeline_rows", result.TimelineRows).
		Int64("untimed_rows", result.UntimedRows).
		Int64("parse_errors", result.ParseErrors).
		Dur("duration", duration).
		Msg("Import complete")

	fmt.Printf("\nImport Summary:\n")
	fmt.Printf("  Case:          %s\n", importCase)
	fmt.Printf("  Files:         %d\n", len(paths))
	for _, fr := range result.FileResults {
		var suffixes []string
		if fr.UntimedRows > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d untimed", fr.UntimedRows))
		}
		if fr.FallbackLines > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d fallback", fr.FallbackLines))
		}
		suffix := ""
		if len(suffixes) > 0 {
			suffix = " (" + strings.Join(suffixes, ", ") + ")"
		}
		fmt.Printf("    %-40s  %s  %d lines -> %d events%s\n",
			filepath.Base(fr.Path), fr.Format.String(), fr.InputLines, fr.TimelineRows, suffix)
	}
	fmt.Printf("  Total lines:   %d\n", result.InputLines)
	fmt.Printf("  Normalized:    %d\n", result.NormalizedLines)
	fmt.Printf("  Fallback:      %d\n", result.FallbackLines)
	fmt.Printf("  Timeline rows: %d\n", result.TimelineRows)
	if result.UntimedRows > 0 {
		fmt.Printf("  Untimed rows:  %d\n", result.UntimedRows)
	}
	if result.ExtractedLogTimes > 0 {
		fmt.Printf("  Extracted log times: %d\n", result.ExtractedLogTimes)
	}
	fmt.Printf("  Log timezone: %s\n", importLogTimezone)
	fmt.Printf("  Diagnostics:   %d\n", result.Diagnostics)
	if result.Diagnostics > 0 && result.ParseErrorReport != "" {
		fmt.Printf("  Diagnostic report: %s\n", filepath.Join(caseDir, result.ParseErrorReport))
	}
	if len(result.SkippedFiles) > 0 {
		fmt.Printf("  Skipped files:  %d\n", len(result.SkippedFiles))
		for _, skipped := range result.SkippedFiles {
			fmt.Printf("    %s\n", skipped)
		}
	}
	fmt.Printf("  Duration:      %s\n", duration.Round(time.Millisecond))
	fmt.Printf("  Output:        %s\n", caseDir)

	return nil
}

func validateCaseName(name string) error {
	clean := filepath.Clean(name)
	if strings.TrimSpace(name) == "" || clean == "." {
		return fmt.Errorf("case name is required")
	}
	if filepath.IsAbs(name) || clean != filepath.Base(clean) || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("case name must not contain path separators")
	}
	return nil
}
