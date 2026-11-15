package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	liveRebuildJournalVersion = 1
	liveRebuildJournalName    = "rebuild.json"
	liveRebuildStageName      = "rebuild-stage"
	liveRebuildBackupName     = "rebuild-backup-batches"
)

type liveRebuildJournal struct {
	Version   int      `json:"version"`
	SessionID string   `json:"session_id"`
	CaseName  string   `json:"case_name"`
	BatchIDs  []string `json:"batch_ids"`
}

// Rebuild replaces the queryable evidence of an open live case with a fresh
// projection of an exact, filtered receiver checkpoint. The checkpoint must
// omit one or more sources which have already been projected. Retained source
// prefixes are parsed again from byte zero, so their deterministic event IDs
// and annotation linkage remain unchanged.
//
// The replacement is staged outside the DuckDB events glob and then swaps the
// immutable batches directory under a durable journal. Callers with an active
// query engine must invoke Rebuild inside their query-generation publication
// gate, just like Apply. A later Apply may catch up from a newer checkpoint.
func (l *LiveCase) Rebuild(ctx context.Context, checkpoint LiveCheckpoint) (LiveSnapshot, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return LiveSnapshot{}, ErrLiveProjectionFail
	}
	if l.state.Lifecycle == "published" {
		return l.snapshotLocked(l.caughtUp), ErrLiveCasePublished
	}
	checkpoint = cloneLiveCheckpoint(checkpoint)
	if err := l.validateRebuildCheckpoint(checkpoint); err != nil {
		return LiveSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return LiveSnapshot{}, err
	}

	next, journal, err := l.stageLiveRebuild(ctx, checkpoint)
	if err != nil {
		return LiveSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		stageRoot, _, _ := liveRebuildPaths(l.cfg.CaseDir)
		if cleanupErr := discardOrphanLiveRebuildStage(stageRoot); cleanupErr != nil {
			return LiveSnapshot{}, fmt.Errorf("%w (discard staged live rebuild: %v)", err, cleanupErr)
		}
		return LiveSnapshot{}, err
	}
	if err := l.publishLiveRebuild(next, journal, nil); err != nil {
		l.failed = true
		return LiveSnapshot{}, fmt.Errorf("%w: replace live projection: %v", ErrLiveProjectionFail, err)
	}
	l.state = next
	l.caughtUp = true
	return l.snapshotLocked(true), nil
}

func cloneLiveCheckpoint(checkpoint LiveCheckpoint) LiveCheckpoint {
	return LiveCheckpoint{
		SessionID: checkpoint.SessionID,
		Sources:   append([]LiveSource(nil), checkpoint.Sources...),
		Ingestion: timeline.CloneIngestionMeta(checkpoint.Ingestion),
	}
}

func (l *LiveCase) validateRebuildCheckpoint(checkpoint LiveCheckpoint) error {
	if l.state.Revision == 0 || checkpoint.SessionID != l.cfg.SessionID || checkpoint.Ingestion == nil ||
		(checkpoint.Ingestion.SessionID != "" && checkpoint.Ingestion.SessionID != l.cfg.SessionID) {
		return ErrLiveCaseConflict
	}
	if !strings.EqualFold(l.state.Lifecycle, "open") || !strings.EqualFold(checkpoint.Ingestion.Lifecycle, "open") {
		return ErrLiveRebuildInvalid
	}
	byName := make(map[string]LiveSource, len(checkpoint.Sources))
	for _, source := range checkpoint.Sources {
		if err := validateLiveSource(source); err != nil {
			return err
		}
		if _, duplicate := byName[source.Name]; duplicate {
			return fmt.Errorf("%w: duplicate source name", ErrLiveSourceChanged)
		}
		byName[source.Name] = source
	}
	missing := 0
	for name, cursor := range l.state.Sources {
		source, retained := byName[name]
		if !retained {
			missing++
			continue
		}
		if source.Fallback != cursor.Fallback || source.CommittedBytes < cursor.Bytes ||
			source.CommittedRecords < cursor.ReceiverRecords {
			return fmt.Errorf("%w: retained source %q moved backwards or changed format", ErrLiveSourceChanged, name)
		}
	}
	if missing < 1 {
		return fmt.Errorf("%w: checkpoint must omit at least one projected source", ErrLiveRebuildInvalid)
	}
	return nil
}

func (l *LiveCase) stageLiveRebuild(ctx context.Context, checkpoint LiveCheckpoint) (liveProjectionState, liveRebuildJournal, error) {
	stageRoot, backupDir, journalPath := liveRebuildPaths(l.cfg.CaseDir)
	if err := requireAbsentLiveRebuildPath(stageRoot); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	if err := requireAbsentLiveRebuildPath(backupDir); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	if err := requireAbsentLiveRebuildPath(journalPath); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	if err := os.Mkdir(stageRoot, 0o700); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, fmt.Errorf("create live rebuild stage: %w", err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stageRoot)
		}
	}()

	ingestion, err := encodeLiveIngestion(checkpoint.Ingestion)
	if err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	builder := &LiveCase{
		cfg: l.cfg, location: l.location,
		state: newLiveProjectionState(l.cfg, l.state.ImportTime),
	}
	stageEvents := filepath.Join(stageRoot, "events")
	stageBatchWork := filepath.Join(stageRoot, "batch-staging")
	wroteBatch := false
	for {
		if err := ctx.Err(); err != nil {
			return liveProjectionState{}, liveRebuildJournal{}, err
		}
		planned, caughtUp, err := builder.planRanges(checkpoint)
		if err != nil {
			return liveProjectionState{}, liveRebuildJournal{}, err
		}
		if len(planned) == 0 {
			if !caughtUp {
				return liveProjectionState{}, liveRebuildJournal{}, ErrLiveStateCorrupt
			}
			if !wroteBatch {
				if err := builder.writeStagedRebuildBatch(ctx, stageEvents, stageBatchWork, ingestion, nil); err != nil {
					return liveProjectionState{}, liveRebuildJournal{}, err
				}
				wroteBatch = true
			}
			break
		}
		if err := builder.writeStagedRebuildBatch(ctx, stageEvents, stageBatchWork, ingestion, planned); err != nil {
			return liveProjectionState{}, liveRebuildJournal{}, err
		}
		wroteBatch = true
		if caughtUp {
			break
		}
	}

	batches, err := storage.ListLiveBatches(stageEvents)
	if err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, fmt.Errorf("validate live rebuild batches: %w", err)
	}
	if len(batches) == 0 {
		return liveProjectionState{}, liveRebuildJournal{}, fmt.Errorf("validate live rebuild batches: no committed batch")
	}
	batchIDs := make([]string, 0, len(batches))
	for _, batch := range batches {
		batchIDs = append(batchIDs, batch.ID)
	}
	sort.Strings(batchIDs)
	// The replacement's batches name this copy, and the journal that commits
	// them is written after it. The current generation does not need the copy
	// it replaces: its state.json holds the newest batch.
	if err := ingestion.write(l.cfg.CaseDir); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	journal := liveRebuildJournal{
		Version: liveRebuildJournalVersion, SessionID: l.cfg.SessionID,
		CaseName: l.cfg.CaseName, BatchIDs: batchIDs,
	}
	if err := syncLiveImportDirectory(stageRoot); err != nil {
		return liveProjectionState{}, liveRebuildJournal{}, err
	}
	removeStage = false
	return builder.state, journal, nil
}

func (l *LiveCase) writeStagedRebuildBatch(
	ctx context.Context,
	eventsDir string,
	stagingDir string,
	ingestion liveIngestion,
	planned []plannedLiveRange,
) error {
	events, delta, diagnostics, ranges, err := l.normalizeRanges(ctx, planned)
	if err != nil {
		return err
	}
	metadata := liveBatchMetadata{
		Version: liveBatchMetadataVersion, SchemaVersion: liveSchemaVersion,
		SessionID: l.state.SessionID, CaseName: l.state.CaseName,
		PreviousRevision: l.state.Revision, Revision: l.state.Revision + 1,
		ImportTime: l.state.ImportTime, LogTimezone: l.state.LogTimezone,
		Ranges: ranges, Delta: delta, IngestionSHA256: ingestion.sha256,
	}
	metadata.BatchID, err = liveBatchID(metadata)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	var artifacts map[string][]byte
	if len(diagnostics) > 0 {
		artifacts = map[string][]byte{"diagnostics.jsonl": diagnostics}
	}
	if _, err := storage.WriteLiveBatch(eventsDir, stagingDir, metadata.BatchID, encoded, events, artifacts); err != nil {
		return err
	}
	if err := applyLiveBatchMetadata(&l.state, metadata); err != nil {
		return err
	}
	l.state.Ingestion = timeline.CloneIngestionMeta(ingestion.meta)
	return nil
}

// publishLiveRebuild verifies the staged batches before the swap and lists
// and verifies them again after it, which reads and hashes all of them twice.
// A caller that verified them without the query gate passes them as verified
// instead (LiveCompaction).
func (l *LiveCase) publishLiveRebuild(next liveProjectionState, journal liveRebuildJournal, verified []storage.LiveBatch) error {
	stageRoot, backupDir, journalPath := liveRebuildPaths(l.cfg.CaseDir)
	eventsDir := filepath.Join(l.cfg.CaseDir, "events")
	currentBatches := filepath.Join(eventsDir, "batches")
	replacementBatches := filepath.Join(stageRoot, "events", "batches")
	if verified == nil {
		if matches, exists, err := liveBatchTreeMatches(filepath.Join(stageRoot, "events"), journal.BatchIDs); err != nil || !exists || !matches {
			return fmt.Errorf("staged live rebuild is invalid")
		}
	}
	if err := writeAtomicJSON(journalPath, journal, 0o600); err != nil {
		return err
	}
	if err := os.Rename(currentBatches, backupDir); err != nil {
		_ = os.Remove(journalPath)
		return fmt.Errorf("retain previous live generation: %w", err)
	}
	if err := syncLiveImportDirectory(eventsDir); err != nil {
		return err
	}
	if err := syncLiveImportDirectory(filepath.Dir(backupDir)); err != nil {
		return err
	}
	if err := os.Rename(replacementBatches, currentBatches); err != nil {
		return fmt.Errorf("publish replacement live generation: %w", err)
	}
	if err := syncLiveImportDirectory(eventsDir); err != nil {
		return err
	}
	batches := verified
	if batches == nil {
		var err error
		if batches, err = storage.ListLiveBatches(eventsDir); err != nil {
			return ErrLiveStateCorrupt
		}
	}
	if !liveBatchIDsEqual(batches, journal.BatchIDs) {
		return ErrLiveStateCorrupt
	}
	if err := materializeLiveProjection(l.cfg.CaseDir, next, batches); err != nil {
		return err
	}
	return finishLiveRebuild(l.cfg.CaseDir)
}

// recoverInterruptedLiveRebuild makes the journaled batch swap whole. It
// intentionally leaves a committed journal in place until recoverExistingState
// has derived and durably materialized matching state and case metadata.
func recoverInterruptedLiveRebuild(caseDir, sessionID, caseName string) (bool, error) {
	stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
	data, err := os.ReadFile(journalPath)
	if os.IsNotExist(err) {
		if err := discardOrphanLiveRebuildStage(stageRoot); err != nil {
			return false, err
		}
		if _, backupErr := os.Lstat(backupDir); backupErr == nil || !os.IsNotExist(backupErr) {
			return false, ErrLiveStateCorrupt
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, statErr := os.Lstat(journalPath)
	if statErr != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false, ErrLiveStateCorrupt
	}
	var journal liveRebuildJournal
	if json.Unmarshal(data, &journal) != nil || journal.Version != liveRebuildJournalVersion ||
		journal.SessionID != sessionID || journal.CaseName != caseName || len(journal.BatchIDs) == 0 ||
		!sort.StringsAreSorted(journal.BatchIDs) {
		return false, ErrLiveStateCorrupt
	}
	for index, id := range journal.BatchIDs {
		if id == "" || (index > 0 && journal.BatchIDs[index-1] == id) {
			return false, ErrLiveStateCorrupt
		}
	}

	eventsDir := filepath.Join(caseDir, "events")
	currentBatches := filepath.Join(eventsDir, "batches")
	currentMatches, currentExists, err := liveBatchTreeMatches(eventsDir, journal.BatchIDs)
	if err != nil {
		return false, err
	}
	if currentMatches {
		return true, nil
	}
	stageEvents := filepath.Join(stageRoot, "events")
	stageMatches, stageExists, err := liveBatchTreeMatches(stageEvents, journal.BatchIDs)
	if err != nil {
		return false, err
	}
	backupExists, err := regularLiveDirectoryExists(backupDir)
	if err != nil {
		return false, err
	}
	if stageMatches {
		if currentExists {
			if backupExists {
				return false, ErrLiveStateCorrupt
			}
			if err := os.Rename(currentBatches, backupDir); err != nil {
				return false, err
			}
			if err := syncLiveImportDirectory(filepath.Dir(backupDir)); err != nil {
				return false, err
			}
		} else if !backupExists {
			return false, ErrLiveStateCorrupt
		}
		if err := os.Rename(filepath.Join(stageEvents, "batches"), currentBatches); err != nil {
			return false, err
		}
		if err := syncLiveImportDirectory(eventsDir); err != nil {
			return false, err
		}
		return true, nil
	}
	if stageExists {
		return false, ErrLiveStateCorrupt
	}

	// No replacement tree remains. If the old tree is still current, or can be
	// restored from the backup, the swap never committed and is rolled back.
	if currentExists {
		if backupExists {
			return false, ErrLiveStateCorrupt
		}
		if err := removeLiveRebuildJournalAndStage(caseDir); err != nil {
			return false, err
		}
		return false, nil
	}
	if !backupExists {
		return false, ErrLiveStateCorrupt
	}
	if err := os.Rename(backupDir, currentBatches); err != nil {
		return false, err
	}
	if err := syncLiveImportDirectory(eventsDir); err != nil {
		return false, err
	}
	if err := removeLiveRebuildJournalAndStage(caseDir); err != nil {
		return false, err
	}
	return false, nil
}

func liveRebuildPaths(caseDir string) (stageRoot, backupDir, journalPath string) {
	liveDir := filepath.Join(caseDir, ".live")
	return filepath.Join(liveDir, liveRebuildStageName),
		filepath.Join(liveDir, liveRebuildBackupName),
		filepath.Join(liveDir, liveRebuildJournalName)
}

func liveBatchTreeMatches(eventsDir string, expected []string) (matches, exists bool, err error) {
	batchesDir := filepath.Join(eventsDir, "batches")
	exists, err = regularLiveDirectoryExists(batchesDir)
	if err != nil || !exists {
		return false, exists, err
	}
	batches, err := storage.ListLiveBatches(eventsDir)
	if err != nil {
		return false, true, err
	}
	return liveBatchIDsEqual(batches, expected), true, nil
}

func liveBatchIDsEqual(batches []storage.LiveBatch, expected []string) bool {
	if len(batches) != len(expected) {
		return false
	}
	actual := make([]string, 0, len(batches))
	for _, batch := range batches {
		actual = append(actual, batch.ID)
	}
	sort.Strings(actual)
	for index := range actual {
		if actual[index] != expected[index] {
			return false
		}
	}
	return true
}

func regularLiveDirectoryExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, ErrLiveStateCorrupt
	}
	return true, nil
}

func requireAbsentLiveRebuildPath(path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return ErrLiveProjectionFail
}

func discardOrphanLiveRebuildStage(stageRoot string) error {
	exists, err := regularLiveDirectoryExists(stageRoot)
	if err != nil || !exists {
		return err
	}
	if err := os.RemoveAll(stageRoot); err != nil {
		return err
	}
	return syncLiveImportDirectory(filepath.Dir(stageRoot))
}

func finishLiveRebuild(caseDir string) error {
	stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
	backupExists, err := regularLiveDirectoryExists(backupDir)
	if err != nil {
		return err
	}
	if backupExists {
		if err := os.RemoveAll(backupDir); err != nil {
			return err
		}
	}
	stageExists, err := regularLiveDirectoryExists(stageRoot)
	if err != nil {
		return err
	}
	if stageExists {
		if err := os.RemoveAll(stageRoot); err != nil {
			return err
		}
	}
	if err := syncLiveImportDirectory(filepath.Join(caseDir, ".live")); err != nil {
		return err
	}
	if err := os.Remove(journalPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncLiveImportDirectory(filepath.Join(caseDir, ".live"))
}

func removeLiveRebuildJournalAndStage(caseDir string) error {
	stageRoot, _, journalPath := liveRebuildPaths(caseDir)
	if err := discardOrphanLiveRebuildStage(stageRoot); err != nil {
		return err
	}
	if err := os.Remove(journalPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return syncLiveImportDirectory(filepath.Join(caseDir, ".live"))
}
