package importer

import (
	"context"
	"encoding/json"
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
// newer checkpoint while CaughtUp is false.
func (l *LiveCase) Apply(ctx context.Context, checkpoint LiveCheckpoint) (LiveSnapshot, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return LiveSnapshot{}, ErrLiveProjectionFail
	}
	if l.state.Lifecycle == "published" {
		return l.snapshotLocked(true), ErrLiveCasePublished
	}
	planned, caughtUp, err := l.planRanges(checkpoint)
	if err != nil {
		return LiveSnapshot{}, err
	}
	if len(planned) == 0 {
		l.caughtUp = caughtUp
		if l.state.Revision == 0 || liveIngestionEqual(l.state.Ingestion, checkpoint.Ingestion) {
			return l.snapshotLocked(caughtUp), nil
		}
		next, err := cloneLiveProjectionState(l.state)
		if err != nil {
			return LiveSnapshot{}, err
		}
		next.Ingestion = timeline.CloneIngestionMeta(checkpoint.Ingestion)
		// No batch was committed, so the diagnostics report stays as it is.
		if err := writeLiveProjectionState(l.cfg.CaseDir, next); err != nil {
			l.failed = true
			return LiveSnapshot{}, fmt.Errorf("%w: persist live metadata checkpoint", ErrLiveProjectionFail)
		}
		l.state = next
		return l.snapshotLocked(caughtUp), nil
	}

	events, delta, diagnostics, ranges, err := l.normalizeRanges(ctx, planned)
	if err != nil {
		return LiveSnapshot{}, err
	}
	ingestion, err := encodeLiveIngestion(checkpoint.Ingestion)
	if err != nil {
		return LiveSnapshot{}, err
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
		return LiveSnapshot{}, err
	}
	encodedMetadata, err := json.Marshal(metadata)
	if err != nil {
		return LiveSnapshot{}, err
	}
	artifacts := map[string][]byte(nil)
	if len(diagnostics) > 0 {
		artifacts = map[string][]byte{"diagnostics.jsonl": diagnostics}
	}
	if l.state.Revision == 0 {
		if err := l.publishFirstBatch(metadata, encodedMetadata, ingestion, events, artifacts); err != nil {
			return LiveSnapshot{}, err
		}
	} else {
		if err := l.publishNextBatch(metadata, encodedMetadata, ingestion, events, artifacts); err != nil {
			l.failed = true
			return LiveSnapshot{}, err
		}
	}
	l.caughtUp = caughtUp
	return l.snapshotLocked(caughtUp), nil
}

func (l *LiveCase) publishFirstBatch(metadata liveBatchMetadata, encodedMetadata []byte, ingestion liveIngestion, events []timeline.Event, artifacts map[string][]byte) error {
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
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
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
	next, err := cloneLiveProjectionState(l.state)
	if err != nil {
		return err
	}
	if err := applyLiveBatchMetadata(&next, metadata); err != nil {
		return err
	}
	next.Ingestion = timeline.CloneIngestionMeta(ingestion.meta)
	if err := materializeLiveProjection(stageDir, next, []storage.LiveBatch{written}); err != nil {
		return err
	}
	if err := syncLiveImportDirectory(stageDir); err != nil {
		return err
	}
	if err := os.Rename(stageDir, l.cfg.CaseDir); err != nil {
		return fmt.Errorf("publish initial live case: %w", err)
	}
	removeStage = false
	if err := syncLiveImportDirectory(parent); err != nil {
		l.failed = true
		return fmt.Errorf("sync initial live case publication: %w", err)
	}
	l.state = next
	l.reportBytes = liveDiagnosticsReportSize(l.cfg.CaseDir)
	return nil
}

// publishNextBatch reads only the batch it publishes. The earlier batches are
// immutable and were verified when the case was opened or rebuilt; listing
// and hashing them again would make every Apply slower as the case grows.
func (l *LiveCase) publishNextBatch(metadata liveBatchMetadata, encodedMetadata []byte, ingestion liveIngestion, events []timeline.Event, artifacts map[string][]byte) error {
	if err := ingestion.write(l.cfg.CaseDir); err != nil {
		return err
	}
	written, err := storage.WriteLiveBatch(
		filepath.Join(l.cfg.CaseDir, "events"), filepath.Join(l.cfg.CaseDir, ".live", "staging"),
		metadata.BatchID, encodedMetadata, events, artifacts,
	)
	if err != nil {
		return err
	}
	next, err := cloneLiveProjectionState(l.state)
	if err != nil {
		return err
	}
	if err := applyLiveBatchMetadata(&next, metadata); err != nil {
		return err
	}
	next.Ingestion = timeline.CloneIngestionMeta(ingestion.meta)
	if err := l.appendLiveDiagnostics(written); err != nil {
		return fmt.Errorf("%w: commit live projection state", ErrLiveProjectionFail)
	}
	if err := writeLiveProjectionState(l.cfg.CaseDir, next); err != nil {
		return fmt.Errorf("%w: commit live projection state", ErrLiveProjectionFail)
	}
	l.state = next
	return nil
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
