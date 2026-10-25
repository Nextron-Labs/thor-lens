package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	importLogPaths        []string
	importLogDir          string
	importCase            string
	importCasesDir        string
	importWorkers         int
	importReplace         bool
	importDiscardPrevious bool
	importLogTimezone     string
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
Supports uncompressed (.jsonl, .json, .log), Gzip (.gz), and Zstandard (.zst, .zstd) files.

Imports are staged and published only after all evidence and diagnostics are
written successfully and synced to disk. Ctrl-C or SIGTERM stops an import and
deletes what it staged; nothing is published. Existing cases are rejected
unless --replace is used, and --replace refuses a case that a THOR Lens service
has open.

--replace keeps the previous case, with its tags, comments, bookmarks, and agent
runs, in a hidden .replaced-<case>-<time> directory next to the new case. It is
renamed, not copied, and still takes up its disk space: delete it when you no
longer need it. Add --discard-previous to delete the previous case right after
the new one is published instead.`,
	Example: `  thorlens import --log ./audit.jsonl --case demo
  thorlens import --log ./audit.jsonl --case demo --cases-dir ./investigations
  thorlens import --log ./host1.json --log ./host2.json --case multi-host
  thorlens import --log-dir ./scan-outputs/ --case campaign
  thorlens import --log ./audit.log.gz --case demo --workers 8
  thorlens import --log ./audit.jsonl.zst --case demo
  thorlens import --log ./audit.jsonl --case demo --replace
  thorlens import --log ./audit.jsonl --case demo --replace --discard-previous`,
	Args: noArguments("pass each log file with its own --log, or use --log-dir"),
	RunE: runImport,
}

func init() {
	importCmd.Flags().StringArrayVarP(&importLogPaths, "log", "l", nil, "Path to a THOR log file; repeat --log for each file (a comma is part of the path)")
	importCmd.Flags().StringVar(&importLogDir, "log-dir", "", "Import all log files from a directory")
	importCmd.Flags().StringVarP(&importCase, "case", "c", "", "Case name (required)")
	importCmd.Flags().StringVar(&importCasesDir, "cases-dir", defaultCasesDir, "Directory in which to create the case")
	importCmd.Flags().IntVarP(&importWorkers, "workers", "w", 4, fmt.Sprintf("Number of parallel workers (1-%d)", importer.MaxWorkers))
	importCmd.Flags().BoolVar(&importReplace, "replace", false, "Replace an existing case after a successful staged import; the previous case is kept in a hidden sibling directory")
	importCmd.Flags().BoolVar(&importDiscardPrevious, "discard-previous", false, "With --replace, delete the previous case, including its tags and comments, after the new case is published")
	importCmd.Flags().StringVar(&importLogTimezone, "log-timezone", importer.DefaultLogTimezone, "Timezone for zone-less timestamps extracted from log lines (IANA name or Local)")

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
			name := strings.ToLower(importer.StripCompressionSuffix(entry.Name()))
			if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json") ||
				strings.HasSuffix(name, ".log") {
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
		logicalPath := importer.StripCompressionSuffix(cleanPath)
		if _, ok := seen[logicalPath]; ok {
			continue
		}
		if logicalPath != cleanPath {
			if _, ok := present[logicalPath]; ok {
				continue
			}
		}
		seen[logicalPath] = struct{}{}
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
		return usageErrorf("no log files specified; use --log or --log-dir")
	}
	if importWorkers < 1 || importWorkers > importer.MaxWorkers {
		return usageErrorf("--workers must be between 1 and %d", importer.MaxWorkers)
	}
	if err := timeline.ValidateCaseName(importCase); err != nil {
		return usageErrorf("invalid --case: %w", err)
	}
	caseDir := filepath.Join(importCasesDir, importCase)
	if _, err := os.Lstat(caseDir); os.IsNotExist(err) {
		// A new case must also be a valid Windows folder name, as for a
		// browser import. An existing case keeps its name, so --replace still
		// works for one that an older version created.
		if err := timeline.ValidateNewCaseName(importCase); err != nil {
			return usageErrorf("invalid --case: %w", err)
		}
	}
	if importDiscardPrevious && !importReplace {
		return usageErrorf("--discard-previous requires --replace")
	}
	if err := importer.ValidateLogTimezone(importLogTimezone); err != nil {
		return usageErrorf("invalid --log-timezone: %w", err)
	}

	// Validate all files exist
	for _, p := range paths {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if strings.Contains(p, ",") {
				// Before --log took one path per value, a comma separated paths.
				return fmt.Errorf("log file not found: %s (--log takes one path; repeat --log for each file)", p)
			}
			return fmt.Errorf("log file not found: %s", p)
		}
	}

	eventsDir := filepath.Join(caseDir, "events")

	log.Info().
		Int("files", len(paths)).
		Str("case", importCase).
		Str("case_dir", caseDir).
		Int("workers", importWorkers).
		Str("log_timezone", importLogTimezone).
		Msg("Starting import")

	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stopInterrupts := interruptContext(parent)
	defer stopInterrupts()

	// Run the importer
	var previousCaseDir string
	cfg := importer.Config{
		LogPaths:           paths,
		CaseName:           importCase,
		CaseDir:            caseDir,
		EventsDir:          eventsDir,
		Workers:            importWorkers,
		Replace:            importReplace,
		DiscardPrevious:    importDiscardPrevious,
		LogTimezone:        importLogTimezone,
		OnPreviousCaseKept: func(dir string) { previousCaseDir = dir },
		Context:            ctx,
	}

	result, err := importer.Run(cfg)
	if err != nil {
		return fmt.Errorf("import failed: %w", err)
	}

	duration := time.Since(startTime)

	log.Info().
		Int64("input_lines", result.InputLines).
		Int64("blank_lines", result.BlankLines).
		Int64("normalized_lines", result.NormalizedLines).
		Int64("fallback_lines", result.FallbackLines).
		Int64("timeline_rows", result.TimelineRows).
		Int64("timeline_timed_rows", result.TimelineTimedRows).
		Int64("observation_only_rows", result.ObservationOnlyRows).
		Int64("fully_untimed_rows", result.FullyUntimedRows).
		Int64("assessment_source_records", result.AssessmentSourceRecords).
		Int64("timed_assessment_records", result.TimedAssessmentRecords).
		Int64("detection_bearing_source_records", result.DetectionBearingSourceRecords).
		Int64("untimed_rows", result.UntimedRows).
		Int64("parse_errors", result.ParseErrors).
		Str("duration", duration.Round(time.Millisecond).String()).
		Msg("Import complete")

	// Keep warning-bearing summaries on stderr with the import log so stream
	// buffering cannot hide or reorder them. Clean summaries remain on stdout.
	summaryWriter := cmd.OutOrStdout()
	counts := calculateImportOutcomeCounts(result)
	if counts.NeedsReview > 0 || counts.Unparsed > 0 || counts.Lost > 0 {
		summaryWriter = cmd.ErrOrStderr()
	}
	printImportSummary(summaryWriter, importCase, caseDir, paths, importLogTimezone, duration, result)
	printPreviousCaseKept(summaryWriter, previousCaseDir)

	return nil
}

// interruptContext returns a context that the first SIGINT or SIGTERM cancels,
// which makes the importer stop and remove what it has staged, and a function
// that ends the signal handling. The first signal also ends it, so a second
// signal stops the process at once, as it would without the handling. A
// signal that the process was started with ignored (SIGINT for a background
// job of a script, for example) stays ignored.
func interruptContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	signals := make(chan os.Signal, 1)
	for _, interrupt := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(interrupt) {
			signal.Notify(signals, interrupt)
		}
	}
	go func() {
		select {
		case received := <-signals:
			signal.Stop(signals)
			log.Warn().Str("signal", received.String()).
				Msg("Interrupted: stopping the import and removing what it has written; interrupt again to exit at once")
			cancel(fmt.Errorf("interrupted by signal: %v", received))
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(signals)
		cancel(nil)
	}
}

type importOutcomeCounts = importer.OutcomeSummary

func calculateImportOutcomeCounts(result *importer.Result) importOutcomeCounts {
	return importer.CalculateOutcomeCounts(result)
}

func printImportSummary(
	w io.Writer,
	caseName string,
	caseDir string,
	paths []string,
	logTimezone string,
	duration time.Duration,
	result *importer.Result,
) {
	counts := calculateImportOutcomeCounts(result)
	sourceRecords := result.SourceRecords
	if sourceRecords == 0 && result.InputLines > 0 {
		sourceRecords = result.InputLines - result.BlankLines
	}
	timelineTimedRows := result.TimelineTimedRows
	fullyUntimedRows := result.FullyUntimedRows
	if timelineTimedRows == 0 && result.ObservationOnlyRows == 0 && fullyUntimedRows == 0 && result.TimelineRows > 0 {
		timelineTimedRows = result.TimelineRows - result.UntimedRows
		fullyUntimedRows = result.UntimedRows
	}
	heading := "IMPORT COMPLETED SUCCESSFULLY"
	if counts.NeedsReview > 0 || counts.Unparsed > 0 || counts.Lost > 0 {
		heading = "IMPORT COMPLETED WITH WARNINGS"
	}

	fmt.Fprintf(w, "\n%s\n\n", heading)
	fmt.Fprintf(w, "  Case:                           %s\n", caseName)
	fmt.Fprintf(w, "  Files processed:                %d\n", len(paths))
	for _, fr := range result.FileResults {
		var suffixes []string
		if fr.TimelineTimedRows > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d timeline points", fr.TimelineTimedRows))
		}
		if fr.ObservationOnlyRows > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d observation-only", fr.ObservationOnlyRows))
		}
		if fr.FullyUntimedRows > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d without timeline time", fr.FullyUntimedRows))
		} else if fr.UntimedRows > 0 && fr.ObservationOnlyRows == 0 {
			// Compatibility for callers constructing pre-semantic FileResults.
			suffixes = append(suffixes, fmt.Sprintf("%d without timeline time", fr.UntimedRows))
		}
		if fr.FallbackLines > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d unparsed", fr.FallbackLines))
		}
		if fr.BlankLines > 0 {
			suffixes = append(suffixes, fmt.Sprintf("%d blank lines skipped", fr.BlankLines))
		}
		suffix := ""
		if len(suffixes) > 0 {
			suffix = " (" + strings.Join(suffixes, ", ") + ")"
		}
		fmt.Fprintf(w, "    %-40s  %s  %d source records -> %d stored rows%s\n",
			filepath.Base(fr.Path), fr.Format.String(), fr.InputLines-fr.BlankLines, fr.TimelineRows, suffix)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  Source records read:             %d\n", sourceRecords)
	if result.BlankLines > 0 {
		fmt.Fprintf(w, "  Blank lines skipped:             %d\n", result.BlankLines)
	}
	fmt.Fprintf(w, "  Records imported normally:       %d\n", counts.ImportedNormally)
	fmt.Fprintf(w, "  Records imported with warnings:  %d\n", counts.ImportedWithWarnings)
	fmt.Fprintf(w, "  Records that could not be parsed: %d\n", counts.Unparsed)
	if counts.Unparsed > 0 {
		fmt.Fprintln(w, "    Raw content preserved:          Yes")
	}
	fmt.Fprintf(w, "  Records lost:                     %d\n", counts.Lost)
	fmt.Fprintf(w, "  Total records needing review:     %d\n", counts.NeedsReview)
	fmt.Fprintf(w, "  Persisted event rows:             %d\n", result.TimelineRows)
	fmt.Fprintf(w, "  Timeline points:                  %d\n", timelineTimedRows)
	if result.ObservationOnlyRows > 0 {
		fmt.Fprintf(w, "  Observation-only scan rows:       %d\n", result.ObservationOnlyRows)
	}
	if fullyUntimedRows > 0 {
		fmt.Fprintf(w, "  Evidence without timeline time:   %d\n", fullyUntimedRows)
	}
	if result.AssessmentSourceRecords > 0 {
		fmt.Fprintf(w, "  Assessment source records:        %d\n", result.AssessmentSourceRecords)
		fmt.Fprintf(w, "  Assessments with timeline time:   %d\n", result.TimedAssessmentRecords)
		fmt.Fprintf(w, "  Assessments with detections:      %d\n", result.DetectionBearingSourceRecords)
	}
	if result.ExtractedLogTimes > 0 {
		fmt.Fprintf(w, "  Extracted log times:              %d\n", result.ExtractedLogTimes)
	}
	fmt.Fprintf(w, "  Log timezone:                    %s\n", logTimezone)
	if result.Diagnostics > 0 && result.ParseErrorReport != "" {
		fmt.Fprintf(w, "  Review details:                  %s\n", filepath.Join(caseDir, result.ParseErrorReport))
	}
	if len(result.SkippedFiles) > 0 {
		fmt.Fprintf(w, "  Files not processed:             %d\n", len(result.SkippedFiles))
		for _, skipped := range result.SkippedFiles {
			fmt.Fprintf(w, "    %s\n", skipped)
		}
	}
	if counts.Lost == 0 {
		fmt.Fprintln(w, "\n  No source records were discarded.")
	}
	if counts.Unparsed > 0 {
		fmt.Fprintln(w, "  Records that could not be parsed remain searchable in THOR Lens")
		fmt.Fprintln(w, "  as \"Unparsed input records\".")
	}
	fmt.Fprintf(w, "\n  Duration:                       %s\n", duration.Round(time.Millisecond))
	fmt.Fprintf(w, "  Output:                         %s\n", caseDir)
}

// printPreviousCaseKept tells where import --replace left the previous case. It
// prints nothing when no case was kept.
func printPreviousCaseKept(w io.Writer, previousCaseDir string) {
	if previousCaseDir == "" {
		return
	}
	fmt.Fprintf(w, "\n  Previous case kept:             %s\n", previousCaseDir)
	fmt.Fprintln(w, "    It holds the old tags, comments, and event files; delete it when you no longer need them.")
}
