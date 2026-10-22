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
// completed successfully.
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
	if err := publishStagedCase(stageDir, caseDir, caseExists); err != nil {
		return nil, err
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
	for _, path := range cfg.LogPaths {
		// Format detection and the import each open the input, and detection
		// buffers up to 1 MiB, so a stream that cannot be read twice loses the
		// part detection consumed. A missing file is reported by that open.
		if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file (pipes and devices are not supported)", path)
		}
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

func publishStagedCase(stageDir, caseDir string, replacing bool) error {
	if !replacing {
		if err := os.Rename(stageDir, caseDir); err != nil {
			return fmt.Errorf("publish imported case: %w", err)
		}
		return nil
	}

	backupDir := caseDir + ".backup-" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
	if err := os.Rename(caseDir, backupDir); err != nil {
		return fmt.Errorf("stage existing case for replacement: %w", err)
	}

	if err := os.Rename(stageDir, caseDir); err != nil {
		if restoreErr := os.Rename(backupDir, caseDir); restoreErr != nil {
			return fmt.Errorf("publish replacement: %w; restore previous case: %v", err, restoreErr)
		}
		return fmt.Errorf("publish replacement: %w", err)
	}

	if err := os.RemoveAll(backupDir); err != nil {
		log.Warn().Err(err).Str("backup_dir", backupDir).Msg("Imported case published but old case backup could not be removed")
	}
	return nil
}
