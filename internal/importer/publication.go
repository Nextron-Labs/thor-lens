package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

var ErrCaseExists = errors.New("case already exists")

const DefaultLogTimezone = "Local"

// MaxWorkers is the largest Config.Workers. Every worker gets 100 lines of
// channel buffer up front, and the single collector that writes the events
// limits the throughput long before.
const MaxWorkers = 64

// ValidateLogTimezone applies the same location rules used by Run without
// starting an import. An empty value resolves to DefaultLogTimezone.
func ValidateLogTimezone(name string) error {
	_, _, err := resolveLogTimezone(name)
	return err
}

// Run imports all configured files into a private staging directory and only
// publishes the case after every event, diagnostic, and metadata write has
// completed successfully and been synced to disk. With Config.Replace, an
// existing case is moved to a hidden sibling directory and kept, unless
// Config.DiscardPrevious deletes it; a case that another THOR Lens process has
// open is refused before the import starts. Anything at the case path that is
// not a THOR Lens case (see requireCase) is refused with or without
// Config.Replace and left alone. When Config.Context is cancelled
// before the case is published, Run removes the staging and publishes nothing.
func Run(cfg Config) (*Result, error) {
	return runWithWriterFactory(cfg, func(eventsDir string) (eventWriter, error) {
		return storage.NewParquetWriter(eventsDir)
	})
}

func runWithWriterFactory(cfg Config, writerFactory eventWriterFactory) (*Result, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	if err := importCancelled(cfg.Context); err != nil {
		return nil, err
	}
	// Receiver metadata describes the exact finalized spool snapshot. Take an
	// immutable copy before import work starts so concurrent service snapshots
	// cannot alter the case metadata being staged for publication.
	cfg.Ingestion = timeline.CloneIngestionMeta(cfg.Ingestion)
	progress := newProgressReporter(cfg.Progress, cfg.LogPaths)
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
	if caseExists {
		if err := requireCase(caseDir); err != nil {
			return nil, err
		}
	}
	if caseExists && !cfg.Replace {
		return nil, fmt.Errorf("%w: %s (use --replace to replace it)", ErrCaseExists, caseDir)
	}
	var replacedCaseLocks caseReplacementLocks
	if caseExists {
		replacedCaseLocks, err = lockCaseForReplacement(caseDir)
		if err != nil {
			return nil, err
		}
		defer replacedCaseLocks.Close()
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
	// Released before the staging is removed: Windows cannot delete the open
	// lock file.
	stagingLock := LockStaging(stageDir)
	defer stagingLock.Close()

	stageCfg := cfg
	stageCfg.CaseDir = stageDir
	stageCfg.EventsDir = filepath.Join(stageDir, "events")
	stageCfg.Replace = false

	result, err := runIntoCase(stageCfg, writerFactory, progress)
	if err != nil {
		return nil, err
	}
	if err := syncStagedCase(cfg.Context, stageDir); err != nil {
		return nil, fmt.Errorf("sync imported case to disk: %w", err)
	}
	// Publishing is the commit point: a cancellation after it is ignored.
	if err := importCancelled(cfg.Context); err != nil {
		return nil, err
	}
	releaseStagingLock(stagingLock, stageDir)

	progress.report(result.progress(ProgressPhasePublishing, len(cfg.LogPaths)), true)
	if releaseCaseLocksBeforeRename {
		replacedCaseLocks.Close()
	}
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
	progress.report(result.progress(ProgressPhaseCompleted, len(cfg.LogPaths)), true)
	return result, nil
}

func validateConfig(cfg Config) error {
	if len(cfg.LogPaths) == 0 {
		return fmt.Errorf("no log files configured")
	}
	if err := timeline.ValidateCaseName(cfg.CaseName); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.CaseDir) == "" {
		return fmt.Errorf("case directory is required")
	}
	if cfg.Workers < 1 || cfg.Workers > MaxWorkers {
		return fmt.Errorf("workers must be between 1 and %d", MaxWorkers)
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

// notACaseError reports that the case path is taken by something that is not
// a THOR Lens case. Run never moves or deletes it, with or without
// Config.Replace, so the message does not suggest --replace. It matches
// ErrCaseExists, as the case name is taken all the same.
type notACaseError struct {
	path   string
	reason string
}

func (e *notACaseError) Error() string {
	return fmt.Sprintf("%s already exists and is not a THOR Lens case (%s); choose another case name, or move it away yourself", e.path, e.reason)
}

func (e *notACaseError) Is(target error) bool { return target == ErrCaseExists }

// requireCase returns a *notACaseError unless caseDir is a THOR Lens case: a
// directory, not a link, that holds the meta.json file and the events folder
// that every import and every live case write. Neither is followed if it is a
// link. A directory that has only one of them is refused too: an import that
// fails leaves nothing at the case path, as it publishes the case by renaming
// its staging, so such a directory is not one of the cases that THOR Lens
// writes. meta.json is not parsed: a case whose metadata is damaged can still
// be replaced.
func requireCase(caseDir string) error {
	info, err := os.Lstat(caseDir)
	switch {
	case err != nil:
		return fmt.Errorf("inspect case directory: %w", err)
	case info.Mode()&os.ModeSymlink != 0:
		return &notACaseError{path: caseDir, reason: "it is a link"}
	case !info.IsDir():
		return &notACaseError{path: caseDir, reason: "it is not a folder"}
	}
	for _, part := range []struct {
		name   string
		folder bool
	}{{name: "meta.json"}, {name: "events", folder: true}} {
		info, err := os.Lstat(filepath.Join(caseDir, part.name))
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("inspect case directory: %w", err)
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.IsDir() != part.folder ||
			(!part.folder && !info.Mode().IsRegular()) {
			what := "meta.json file"
			if part.folder {
				what = "events folder"
			}
			return &notACaseError{path: caseDir, reason: "it has no " + what}
		}
	}
	return nil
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
		syncPublication(filepath.Dir(caseDir))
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
	syncPublication(filepath.Dir(caseDir))

	if !discardPrevious {
		return previousDir, nil
	}
	if err := os.RemoveAll(previousDir); err != nil {
		log.Warn().Err(err).Str("backup_dir", previousDir).Msg("Imported case published but old case backup could not be removed")
	}
	return "", nil
}

// caseLockFileName is the lock that a THOR Lens service holds in a case
// directory for as long as it has the case open (see lockCase in
// internal/server).
const caseLockFileName = ".thorlens.lock"

// sharedCaseLockFileName is the lock that an MCP stdio session holds shared in
// a case directory for as long as it has the case open (see lockCaseShared in
// internal/server).
const sharedCaseLockFileName = ".thorlens.shared.lock"

// releaseCaseLocksBeforeRename is set where a directory cannot be renamed
// while a file in it is open: Windows. There the replacing import lets go of
// the case locks right before it renames the case away, and a process that
// opens the case in that moment holds files in it, so Windows refuses the
// rename and the case stays as it was. Elsewhere the locks are held until the
// new case is in place.
const releaseCaseLocksBeforeRename = runtime.GOOS == "windows"

// caseReplacementLocks are the locks that a replacing import holds on the case
// it renames away. Close releases them and is safe to call more than once.
type caseReplacementLocks []*filelock.Lock

func (locks caseReplacementLocks) Close() {
	for _, lock := range locks {
		_ = lock.Close()
	}
}

// lockCaseForReplacement takes, without waiting and exclusively, the case
// lock and the shared case lock of the case that a replacing import is going
// to rename away. A case that a service or an MCP stdio session has open is
// refused before anything is imported: either would go on with the evidence of
// the new case and the annotation stores of the old one. The caller holds the
// locks while it imports and, except on Windows (see
// releaseCaseLocksBeforeRename), until the new case is in place, so nothing
// opens the case meanwhile. Like the service's lockCase, it goes on without a
// lock that cannot be taken for another reason, and logs that.
func lockCaseForReplacement(caseDir string) (caseReplacementLocks, error) {
	var locks caseReplacementLocks
	for _, holder := range []struct {
		file, refusal, unseen string
	}{
		{
			file:    caseLockFileName,
			refusal: "case %s is open in another THOR Lens process; close the case there or stop that process before replacing it",
			unseen:  "a THOR Lens process that has the case open",
		},
		{
			file:    sharedCaseLockFileName,
			refusal: "case %s is open in an MCP stdio session (thorlens serve --mcp-stdio); end that session before replacing it",
			unseen:  "an MCP stdio session that has the case open",
		},
	} {
		lockPath := filepath.Join(caseDir, holder.file)
		lock, err := filelock.Acquire(lockPath)
		switch {
		case err == nil:
			locks = append(locks, lock)
		case errors.Is(err, filelock.ErrLocked):
			locks.Close()
			return nil, fmt.Errorf(holder.refusal, caseDir)
		default:
			log.Warn().Err(err).Str("lock_file", lockPath).
				Msg("Could not take a case lock; " + holder.unseen + " is not detected")
		}
	}
	return locks, nil
}

// syncStagedCase flushes every file and directory of the staged case to disk
// before the case is published. The Parquet files, meta.json and the import
// diagnostics are written without a sync, and a crash soon after the
// publishing rename could otherwise leave a published case with empty or
// truncated files. Directories are synced where the platform supports it (see
// syncLiveImportDirectory). This can take as long as the rest of a small
// import, so a cancelled ctx stops it before the next file.
func syncStagedCase(ctx context.Context, stageDir string) error {
	return filepath.WalkDir(stageDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := importCancelled(ctx); err != nil {
			return err
		}
		switch {
		case walkErr != nil:
			return walkErr
		case entry.IsDir():
			return syncLiveImportDirectory(path)
		case entry.Type().IsRegular():
			return syncFile(path)
		default:
			return nil
		}
	})
}

// syncFile flushes the file at path to disk. It opens the file for writing
// because Windows flushes only files opened that way.
func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// syncPublication makes the renames that published a case durable by syncing
// parentDir, the directory that holds the case. The case is published at that
// point either way, so a failure is logged rather than returned.
func syncPublication(parentDir string) {
	if err := syncLiveImportDirectory(parentDir); err != nil {
		log.Warn().Err(err).Str("dir", parentDir).
			Msg("Imported case published, but the directory that holds it could not be synced to disk")
	}
}
