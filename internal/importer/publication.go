package importer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

var ErrCaseExists = errors.New("case already exists")

const DefaultLogTimezone = "Local"

// ValidateLogTimezone applies the same location rules used by Run without
// starting an import. An empty value resolves to DefaultLogTimezone.
func ValidateLogTimezone(name string) error {
	_, _, err := resolveLogTimezone(name)
	return err
}

// Run imports all configured files into a private staging directory and only
// publishes the case after every event, diagnostic, and metadata write has
// completed successfully. With Config.Replace, an existing case is moved to a
// hidden sibling directory and kept, unless Config.DiscardPrevious deletes it.
func Run(cfg Config) (*Result, error) {
	return runWithWriterFactory(cfg, func(eventsDir string) (eventWriter, error) {
		return storage.NewParquetWriter(eventsDir)
	})
}

func runWithWriterFactory(cfg Config, writerFactory eventWriterFactory) (*Result, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	// Receiver metadata describes the exact finalized spool snapshot. Take an
	// immutable copy before import work starts so concurrent service snapshots
	// cannot alter the case metadata being staged for publication.
	cfg.Ingestion = timeline.CloneIngestionMeta(cfg.Ingestion)
	progress := newProgressReporter(cfg.Progress, cfg.LogPaths)
	cfg.progressReporter = progress
	progress.report(Progress{
		Phase:     ProgressPhaseStarting,
		FileCount: len(cfg.LogPaths),
	}, true)

	caseDir := filepath.Clean(cfg.CaseDir)
	parentDir := filepath.Dir(caseDir)
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		return nil, fmt.Errorf("create case parent directory: %w", err)
	}

	caseExists, err := pathExists(caseDir)
	if err != nil {
		return nil, fmt.Errorf("inspect case directory: %w", err)
	}
	if caseExists && !cfg.Replace {
		return nil, fmt.Errorf("%w: %s (use --replace to replace it)", ErrCaseExists, caseDir)
	}

	stageDir, err := os.MkdirTemp(parentDir, "."+filepath.Base(caseDir)+".import-*")
	if err != nil {
		return nil, fmt.Errorf("create import staging directory: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stageDir)
		}
	}()

	stageCfg := cfg
	stageCfg.CaseDir = stageDir
	stageCfg.EventsDir = filepath.Join(stageDir, "events")
	stageCfg.Replace = false

	result, err := runIntoCase(stageCfg, writerFactory)
	if err != nil {
		return nil, err
	}

	progress.report(Progress{
		Phase:                         ProgressPhasePublishing,
		FileCount:                     len(cfg.LogPaths),
		ProcessedBytes:                result.InputBytes,
		InputLines:                    result.InputLines,
		TimelineRows:                  result.TimelineRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		Diagnostics:                   result.Diagnostics,
	}, true)
	keptDir, err := publishStagedCase(stageDir, caseDir, caseExists, cfg.DiscardPrevious)
	if err != nil {
		return nil, err
	}
	if keptDir != "" {
		log.Info().Str("previous_case_dir", keptDir).Msg("Previous case kept")
		if cfg.OnPreviousCaseKept != nil {
			cfg.OnPreviousCaseKept(keptDir)
		}
	}
	published = true
	progress.report(Progress{
		Phase:                         ProgressPhaseCompleted,
		FileCount:                     len(cfg.LogPaths),
		ProcessedBytes:                result.InputBytes,
		InputLines:                    result.InputLines,
		TimelineRows:                  result.TimelineRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		Diagnostics:                   result.Diagnostics,
	}, true)
	return result, nil
}

func validateConfig(cfg Config) error {
	if len(cfg.LogPaths) == 0 {
		return fmt.Errorf("no log files configured")
	}
	if strings.TrimSpace(cfg.CaseName) == "" {
		return fmt.Errorf("case name is required")
	}
	if strings.TrimSpace(cfg.CaseDir) == "" {
		return fmt.Errorf("case directory is required")
	}
	if cfg.Workers < 1 {
		return fmt.Errorf("workers must be at least 1")
	}
	if cfg.EventsDir != "" {
		wantEventsDir := filepath.Clean(filepath.Join(cfg.CaseDir, "events"))
		if filepath.Clean(cfg.EventsDir) != wantEventsDir {
			return fmt.Errorf("events directory must be %s", wantEventsDir)
		}
	}
	if _, _, err := resolveLogTimezone(cfg.LogTimezone); err != nil {
		return err
	}
	return nil
}

func resolveLogTimezone(name string) (*time.Location, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultLogTimezone
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, "", fmt.Errorf("load log timezone %q: %w", name, err)
	}
	return location, name, nil
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return true, nil
	case os.IsNotExist(err):
		return false, nil
	default:
		return false, err
	}
}

// previousCaseTimeLayout formats the UTC time in the name of a kept case. It
// has no colons, which Windows does not allow in file names.
const previousCaseTimeLayout = "20060102T150405Z"

// maxPreviousCaseNames bounds the numeric suffixes tried when the name of a
// kept case is taken.
const maxPreviousCaseNames = 1000

// previousCasePath returns where a replaced case is kept: the hidden sibling
// .replaced-<case>-<UTC time> of caseDir, with -2, -3, ... appended while that
// name is taken. The leading dot keeps the directory out of the case list, like
// the .<case>.import-* staging directories.
func previousCasePath(caseDir string, at time.Time) (string, error) {
	base := filepath.Join(filepath.Dir(caseDir),
		".replaced-"+filepath.Base(caseDir)+"-"+at.UTC().Format(previousCaseTimeLayout))
	for attempt := 1; attempt <= maxPreviousCaseNames; attempt++ {
		candidate := base
		if attempt > 1 {
			candidate = base + "-" + strconv.Itoa(attempt)
		}
		exists, err := pathExists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("all %d names for the previous case are taken: %s", maxPreviousCaseNames, base)
}

// publishStagedCase moves the staged import to caseDir. When caseDir exists
// (replacing), the existing case is first renamed, not copied, to the hidden
// sibling chosen by previousCasePath, and renamed back if the staged case
// cannot be moved into place, so a failure leaves the previous case as it was.
// After a successful replacement the previous case stays in that sibling, whose
// path is returned, unless discardPrevious deletes it.
func publishStagedCase(stageDir, caseDir string, replacing, discardPrevious bool) (string, error) {
	if !replacing {
		if err := os.Rename(stageDir, caseDir); err != nil {
			return "", fmt.Errorf("publish imported case: %w", err)
		}
		return "", nil
	}

	previousDir, err := previousCasePath(caseDir, time.Now())
	if err != nil {
		return "", fmt.Errorf("name the previous case for replacement: %w", err)
	}
	if err := os.Rename(caseDir, previousDir); err != nil {
		return "", fmt.Errorf("stage existing case for replacement: %w", err)
	}

	if err := os.Rename(stageDir, caseDir); err != nil {
		if restoreErr := os.Rename(previousDir, caseDir); restoreErr != nil {
			return "", fmt.Errorf("publish replacement: %w; restore previous case: %v", err, restoreErr)
		}
		return "", fmt.Errorf("publish replacement: %w", err)
	}

	if !discardPrevious {
		return previousDir, nil
	}
	if err := os.RemoveAll(previousDir); err != nil {
		log.Warn().Err(err).Str("backup_dir", previousDir).Msg("Imported case published but old case backup could not be removed")
	}
	return "", nil
}
