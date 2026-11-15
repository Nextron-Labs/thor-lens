package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// OpenLive opens or recovers one append-only network case. It deliberately
// does not create the destination directory until the first non-empty batch is
// fully materialized and can be published atomically.
func OpenLive(cfg LiveConfig) (*LiveCase, error) {
	normalized, location, err := validateLiveConfig(cfg)
	if err != nil {
		return nil, err
	}
	live := &LiveCase{
		cfg: normalized, location: location,
		state: newLiveProjectionState(normalized, time.Now().UTC()),
	}
	if _, err := live.recoverExistingState(); err != nil {
		return nil, err
	}
	return live, nil
}

func validateLiveConfig(cfg LiveConfig) (LiveConfig, *time.Location, error) {
	if timeline.ValidateCaseName(cfg.CaseName) != nil {
		return LiveConfig{}, nil, fmt.Errorf("live case name is invalid")
	}
	if cfg.SessionID == "" || len(cfg.SessionID) > 128 {
		return LiveConfig{}, nil, fmt.Errorf("live session identity is invalid")
	}
	if strings.TrimSpace(cfg.CaseDir) == "" {
		return LiveConfig{}, nil, fmt.Errorf("live case directory is required")
	}
	absoluteCaseDir, err := filepath.Abs(cfg.CaseDir)
	if err != nil || filepath.Base(absoluteCaseDir) != cfg.CaseName {
		return LiveConfig{}, nil, fmt.Errorf("live case directory does not match the case name")
	}
	cfg.CaseDir = absoluteCaseDir
	if cfg.MaxBatchBytes == 0 {
		cfg.MaxBatchBytes = defaultLiveBatchBytes
	}
	if cfg.MaxBatchBytes < 1024 || cfg.MaxBatchBytes > 1<<30 {
		return LiveConfig{}, nil, fmt.Errorf("live batch byte limit must be between 1024 and 1073741824")
	}
	if cfg.MaxRecordBytes == 0 {
		cfg.MaxRecordBytes = defaultLiveRecordSize
	}
	if cfg.MaxRecordBytes < 1024 || cfg.MaxRecordBytes > 64<<20 {
		return LiveConfig{}, nil, fmt.Errorf("live record byte limit must be between 1024 and 67108864")
	}
	if cfg.Workers == 0 {
		cfg.Workers = defaultLiveWorkers
	}
	if cfg.Workers < 1 || cfg.Workers > MaxWorkers {
		return LiveConfig{}, nil, fmt.Errorf("live workers must be between 1 and %d", MaxWorkers)
	}
	location, timezone, err := resolveLogTimezone(cfg.LogTimezone)
	if err != nil {
		return LiveConfig{}, nil, err
	}
	cfg.LogTimezone = timezone
	return cfg, location, nil
}

// Apply projects at most one bounded, deterministic batch from an exact
// receiver checkpoint. Callers may immediately call again with the same or a
// newer checkpoint while CaughtUp is false. It is Stage and Commit in one
// step; a caller with query readers stages without its query gate and
// commits under it.
func (l *LiveCase) Apply(ctx context.Context, checkpoint LiveCheckpoint) (LiveSnapshot, error) {
	stage, err := l.Stage(ctx, checkpoint)
	if err == ErrLiveCasePublished {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.snapshotLocked(true), err
	}
	if err != nil {
		return LiveSnapshot{}, err
	}
	defer func() { _ = stage.Discard() }()
	return stage.Commit()
}

// ErrLiveStageStale is Commit's answer for a stage that the case has moved
// past since it was staged.
var ErrLiveStageStale = errors.New("live case changed after the batch was staged")

// liveBatchStagePrefix names the directories in .live where Stage prepares
// the batches after the first. A directory left by a stopped process is
// removed when the case is opened again.
const liveBatchStagePrefix = "batch-stage-"

// LiveStage is one projection step that Stage has prepared and Commit
// publishes. Staging does the work: it parses and normalizes the records,
// encodes and writes the Parquet segments, syncs and hashes them, and writes
// the receiver metadata copy (.live/ingestion.json) that recovery reads
// before the batch is committed. All of it happens outside the events tree
// that queries read: in a staged case directory beside the case for the
// first batch, and in a .live/batch-stage-* directory for every later one.
// Commit then only renames the staged batch into the events tree and writes
// the projection state and case metadata (the first batch: renames the whole
// staged case into place), which is what a query must not see half done.
//
// A stage holds no lock between Stage and Commit, and does not reserve the
// case: the caller serializes both with every other change of the case, as
// the server's projectionMu does with scan removal and sealing. Commit
// refuses a stage that the case has moved past (a scan removal, a seal or
// another batch committed in between), with ErrLiveStageStale, and discards
// it. Discard removes a staged batch that is not committed; a stage that a
// stopped process leaves is never visible and is removed at the next open.
type LiveStage struct {
	live     *LiveCase
	revision int64
	base     string
	caughtUp bool
	// next is the state after the step; nil when the step changes nothing.
	next  *liveProjectionState
	first bool
	batch storage.LiveBatch
	// dir is the staged directory that Discard removes ("" once it is
	// committed or removed); events is the staged events tree below it.
	dir       string
	events    string
	committed bool
}

// Publishes reports whether Commit changes the case on disk, and so needs
// the caller's query gate. A step that only reports the caught-up state does
// not.
func (s *LiveStage) Publishes() bool { return s != nil && s.next != nil }

// Stage prepares the next projection step of checkpoint for Commit. It
// fails without changing the case; the state is the same as before.
func (l *LiveCase) Stage(ctx context.Context, checkpoint LiveCheckpoint) (*LiveStage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return nil, ErrLiveProjectionFail
	}
	if l.state.Lifecycle == "published" {
		return nil, ErrLiveCasePublished
	}
	planned, caughtUp, err := l.planRanges(checkpoint)
	if err != nil {
		return nil, err
	}
	stage := &LiveStage{live: l, revision: l.state.Revision, base: l.newestBatchLocked(), caughtUp: caughtUp}
	if len(planned) == 0 {
		if l.state.Revision == 0 || liveIngestionEqual(l.state.Ingestion, checkpoint.Ingestion) {
			return stage, nil
		}
		next, err := cloneLiveProjectionState(l.state)
		if err != nil {
			return nil, err
		}
		next.Ingestion = timeline.CloneIngestionMeta(checkpoint.Ingestion)
		// No batch is committed, so the diagnostics report stays as it is.
		stage.next = &next
		return stage, nil
	}

	events, delta, diagnostics, ranges, err := l.normalizeRanges(ctx, planned)
	if err != nil {
		return nil, err
	}
	ingestion, err := encodeLiveIngestion(checkpoint.Ingestion)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	encodedMetadata, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	artifacts := map[string][]byte(nil)
	if len(diagnostics) > 0 {
		artifacts = map[string][]byte{"diagnostics.jsonl": diagnostics}
	}
	next, err := cloneLiveProjectionState(l.state)
	if err != nil {
		return nil, err
	}
	if err := applyLiveBatchMetadata(&next, metadata); err != nil {
		return nil, err
	}
	next.Ingestion = timeline.CloneIngestionMeta(ingestion.meta)
	stage.next = &next
	if l.state.Revision == 0 {
		err = l.stageFirstBatch(stage, metadata, encodedMetadata, ingestion, events, artifacts)
	} else {
		err = l.stageNextBatch(stage, metadata, encodedMetadata, ingestion, events, artifacts)
	}
	if err != nil {
		return nil, stage.discardAfter(err)
	}
	return stage, nil
}

// newestBatchLocked names the newest committed batch, "" before the first.
func (l *LiveCase) newestBatchLocked() string {
	if len(l.state.Batches) == 0 {
		return ""
	}
	return l.state.Batches[len(l.state.Batches)-1]
}

// stageFirstBatch stages a whole case beside the destination, which Commit
// renames into place.
func (l *LiveCase) stageFirstBatch(stage *LiveStage, metadata liveBatchMetadata, encodedMetadata []byte, ingestion liveIngestion, events []timeline.Event, artifacts map[string][]byte) error {
	parent := filepath.Dir(l.cfg.CaseDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create live case parent: %w", err)
	}
	if _, err := os.Lstat(l.cfg.CaseDir); err == nil {
		return ErrLiveCaseConflict
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect live case destination: %w", err)
	}
	stageDir, err := os.MkdirTemp(parent, "."+filepath.Base(l.cfg.CaseDir)+".live-*")
	if err != nil {
		return fmt.Errorf("create initial live case stage: %w", err)
	}
	stage.dir, stage.first = stageDir, true
	if err := ingestion.write(stageDir); err != nil {
		return err
	}
	written, err := storage.WriteLiveBatch(
		filepath.Join(stageDir, "events"), filepath.Join(stageDir, ".live", "staging"),
		metadata.BatchID, encodedMetadata, events, artifacts,
	)
	if err != nil {
		return err
	}
	if err := materializeLiveProjection(stageDir, *stage.next, []storage.LiveBatch{written}); err != nil {
		return err
	}
	return syncLiveImportDirectory(stageDir)
}

// stageNextBatch writes the batch into a private events tree below .live,
// with the layout of the case's own, so that Commit moves it with one
// rename. The receiver metadata copy that the batch names is written now:
// recovery reads it only while state.json lacks the newest batch, which
// Commit has not added yet.
func (l *LiveCase) stageNextBatch(stage *LiveStage, metadata liveBatchMetadata, encodedMetadata []byte, ingestion liveIngestion, events []timeline.Event, artifacts map[string][]byte) error {
	if err := ingestion.write(l.cfg.CaseDir); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(filepath.Join(l.cfg.CaseDir, ".live"), liveBatchStagePrefix)
	if err != nil {
		return fmt.Errorf("create live batch stage: %w", err)
	}
	stage.dir, stage.events = stageDir, filepath.Join(stageDir, "events")
	written, err := storage.WriteLiveBatch(
		stage.events, filepath.Join(stageDir, "staging"),
		metadata.BatchID, encodedMetadata, events, artifacts,
	)
	if err != nil {
		return err
	}
	stage.batch = written
	return nil
}

// Commit publishes the staged step. It reads only the batch it publishes:
// the earlier batches are immutable and were verified when the case was
// opened or rebuilt; listing and hashing them again would make every step
// slower as the case grows. A failure after Commit may have changed the case
// leaves the live case failed until it is reopened.
func (s *LiveStage) Commit() (LiveSnapshot, error) {
	l := s.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.committed {
		return LiveSnapshot{}, fmt.Errorf("live stage is already committed")
	}
	if l.failed {
		return LiveSnapshot{}, s.discardAfter(ErrLiveProjectionFail)
	}
	if l.state.Lifecycle == "published" || l.state.Revision != s.revision || l.newestBatchLocked() != s.base {
		return LiveSnapshot{}, s.discardAfter(ErrLiveStageStale)
	}
	s.committed = true
	var err error
	switch {
	case s.next == nil:
	case s.first:
		err = s.commitFirstBatch()
	case s.events == "":
		if err = writeLiveProjectionState(l.cfg.CaseDir, *s.next); err != nil {
			l.failed = true
			err = fmt.Errorf("%w: persist live metadata checkpoint", ErrLiveProjectionFail)
		}
	default:
		err = s.commitNextBatch()
	}
	if err != nil {
		return LiveSnapshot{}, err
	}
	if s.next != nil {
		l.state = *s.next
	}
	l.caughtUp = s.caughtUp
	return l.snapshotLocked(s.caughtUp), nil
}

func (s *LiveStage) commitFirstBatch() error {
	l := s.live
	if _, err := os.Lstat(l.cfg.CaseDir); err == nil {
		return s.discardAfter(ErrLiveCaseConflict)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect live case destination: %w", err)
	}
	if err := os.Rename(s.dir, l.cfg.CaseDir); err != nil {
		return fmt.Errorf("publish initial live case: %w", err)
	}
	s.dir = ""
	if err := syncLiveImportDirectory(filepath.Dir(l.cfg.CaseDir)); err != nil {
		l.failed = true
		return fmt.Errorf("sync initial live case publication: %w", err)
	}
	l.reportBytes = liveDiagnosticsReportSize(l.cfg.CaseDir)
	return nil
}

func (s *LiveStage) commitNextBatch() error {
	l := s.live
	if err := storage.PublishStagedLiveBatch(s.events, filepath.Join(l.cfg.CaseDir, "events"), s.batch); err != nil {
		l.failed = true
		return err
	}
	// The stage is empty now; a directory left behind is removed at the next
	// open.
	_ = s.Discard()
	if err := l.appendLiveDiagnostics(s.batch); err != nil {
		l.failed = true
		return fmt.Errorf("%w: commit live projection state", ErrLiveProjectionFail)
	}
	if err := writeLiveProjectionState(l.cfg.CaseDir, *s.next); err != nil {
		l.failed = true
		return fmt.Errorf("%w: commit live projection state", ErrLiveProjectionFail)
	}
	return nil
}

// Discard removes what the stage wrote, unless Commit has published it. It
// may be called more than once, and after Commit.
func (s *LiveStage) Discard() error {
	if s == nil || s.dir == "" {
		return nil
	}
	dir := s.dir
	s.dir = ""
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("discard staged live batch: %w", err)
	}
	return nil
}

// discardAfter discards the stage after err and returns err, joined with a
// failure to discard.
func (s *LiveStage) discardAfter(err error) error {
	if discardErr := s.Discard(); discardErr != nil {
		return errors.Join(err, discardErr)
	}
	return err
}

// discardLiveBatchStages removes the batch stages a stopped process left in
// .live. Nothing refers to them: a batch is committed only by the rename
// that moves it out.
func discardLiveBatchStages(caseDir string) error {
	stages, err := filepath.Glob(filepath.Join(caseDir, ".live", liveBatchStagePrefix+"*"))
	if err != nil {
		return err
	}
	for _, stage := range stages {
		if err := os.RemoveAll(stage); err != nil {
			return fmt.Errorf("discard interrupted live batch stage: %w", err)
		}
	}
	return nil
}

// Failed reports whether a publication failed after it may have changed the
// case on disk. A failed live case accepts nothing until it is reopened
// (OpenLive or PrepareLiveRecovery).
func (l *LiveCase) Failed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failed
}

// Finalize projects every remaining committed prefix and seals metadata only;
// it never reimports or rewrites already visible Parquet evidence.
func (l *LiveCase) Finalize(ctx context.Context, checkpoint LiveCheckpoint) (*Result, error) {
	for {
		snapshot, err := l.Apply(ctx, checkpoint)
		if err != nil && err != ErrLiveCasePublished {
			return nil, err
		}
		if err == ErrLiveCasePublished {
			result := snapshot.Result
			return &result, nil
		}
		if snapshot.CaughtUp {
			break
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return nil, ErrLiveProjectionFail
	}
	if err := l.validateFinalCheckpoint(checkpoint); err != nil {
		return nil, err
	}
	next, err := cloneLiveProjectionState(l.state)
	if err != nil {
		return nil, err
	}
	next.Lifecycle = "published"
	next.Ingestion = timeline.CloneIngestionMeta(checkpoint.Ingestion)
	if next.Ingestion != nil {
		next.Ingestion.Lifecycle = "published"
		next.Ingestion.Finalization.Status = "published"
		if next.Ingestion.Finalization.FinalizedAt.IsZero() {
			next.Ingestion.Finalization.FinalizedAt = time.Now().UTC()
		}
	}
	batches, err := storage.ListLiveBatches(filepath.Join(l.cfg.CaseDir, "events"))
	if err != nil {
		return nil, err
	}
	if next.Result.Diagnostics > 0 {
		if err := materializeLiveDiagnostics(l.cfg.CaseDir, batches); err != nil {
			return nil, err
		}
	}
	// Publishing meta first makes receiver recovery able to adopt a completed
	// case even if power is lost before the redundant live state catches up.
	if err := writeAtomicJSON(filepath.Join(l.cfg.CaseDir, "meta.json"), liveMetaFromState(next), 0o644); err != nil {
		return nil, err
	}
	if err := writeAtomicJSON(filepath.Join(l.cfg.CaseDir, ".live", liveStateFileName), next, 0o600); err != nil {
		l.failed = true
		return nil, fmt.Errorf("%w: published metadata but could not seal live state", ErrLiveProjectionFail)
	}
	l.state = next
	l.caughtUp = true
	result := l.snapshotLocked(true).Result
	return &result, nil
}

func (l *LiveCase) validateFinalCheckpoint(checkpoint LiveCheckpoint) error {
	if checkpoint.SessionID != l.state.SessionID || checkpoint.Ingestion == nil {
		return ErrLiveCaseConflict
	}
	seen := make(map[string]struct{}, len(checkpoint.Sources))
	for _, source := range checkpoint.Sources {
		cursor, exists := l.state.Sources[source.Name]
		if !exists || cursor.Bytes != source.CommittedBytes || cursor.Fallback != source.Fallback {
			return ErrLiveSourceChanged
		}
		seen[source.Name] = struct{}{}
	}
	if len(seen) != len(l.state.Sources) {
		return ErrLiveSourceChanged
	}
	return nil
}

func (l *LiveCase) Snapshot() LiveSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapshotLocked(l.caughtUp)
}

// Lifecycle returns the projection lifecycle ("open" or "published") without
// the copy of the whole projection state that Snapshot makes.
func (l *LiveCase) Lifecycle() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.Lifecycle
}

func (l *LiveCase) snapshotLocked(caughtUp bool) LiveSnapshot {
	state, err := cloneLiveProjectionState(l.state)
	if err != nil {
		state = l.state
	}
	sources := make([]LiveSourceCursor, 0, len(state.Sources))
	for _, source := range state.Sources {
		sources = append(sources, LiveSourceCursor{
			Name: source.Name, Bytes: source.Bytes, Lines: source.Lines,
			ReceiverRecords: source.ReceiverRecords, Fallback: source.Fallback,
		})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })
	materialized := state.Revision > 0
	var meta *timeline.CaseMeta
	if materialized {
		meta = liveMetaFromState(state)
	}
	return LiveSnapshot{
		SessionID: state.SessionID, CaseName: state.CaseName, Lifecycle: state.Lifecycle,
		Revision: state.Revision, Materialized: materialized, CaughtUp: caughtUp,
		ProjectedBytes: state.Result.InputBytes, ProjectedRecords: state.Result.SourceRecords,
		Sources: sources, Result: state.Result, Meta: meta,
	}
}

// Close releases no filesystem ownership; the receiver's session lock is the
// single-writer authority. It exists to keep orchestration symmetric.
func (l *LiveCase) Close() error { return nil }
