package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

const maxIngestionFinalizeBody = 64 << 10

const maxFinalizeCleanupScans = 256

const liveProjectionPollInterval = 250 * time.Millisecond

// The projection loop coalesces what the receiver commits. Every projection
// step writes and syncs one Parquet file per month its records touch and
// publishes them under the query lock, and every query reads every file, so
// a step per tick turned a trickle of records into thousands of small files
// (a seal compacts them, see compactForSealLocked). A tick leaves
// committed records for a later tick until they amount to
// liveProjectionBacklogBytes or liveProjectionBacklogDelay has passed since a
// tick first left them: records become queryable up to that delay later. The
// first batch of a case, the first tick after a start and the ticks while the
// projection retries a failure do not wait. A seal projects every committed
// record, as before; a scan removal preview and Close project the records
// held back first.
const (
	liveProjectionBacklogBytes = 4 << 20

	// A case that receives for hours still collects thousands of batches:
	// one every liveProjectionBacklogDelay while records trickle in. A seal
	// compacts them, but until then every query opens every file. The
	// projection loop therefore compacts an open case as well, once it has
	// liveCompactionBatches batches more than a compaction leaves.
	//
	// A compaction projects the whole receive session again, so its cost
	// grows with the case. The next one waits liveCompactionCostFactor times
	// as long as the last one took, and liveCompactionMinInterval at least,
	// which bounds the share of time the loop spends compacting to about a
	// tenth. While a compaction is staged, queries go on and records are
	// received; the records received meanwhile become queryable after it.
	liveCompactionBatches      = 64
	liveCompactionMinInterval  = time.Minute
	liveCompactionCostFactor   = 10
	liveProjectionBacklogDelay = 5 * time.Second
	// liveProjectionShutdownTimeout bounds how long Close projects them.
	liveProjectionShutdownTimeout = 10 * time.Second
)

const liveProjectionRetryMessage = "THOR Lens could not prepare newly received records for analysis yet; it will retry automatically"

// liveRetryMaxDelay caps how long a failing projection, and a failing
// automatic activation of the receiver case, wait before they retry (see
// liveRetryDelay).
const liveRetryMaxDelay = 30 * time.Second

// liveRetryDelay is how long a projection or an automatic receiver case
// activation waits after its failures-th consecutive failure: one poll
// interval after the first, twice the previous delay after each further one,
// and at most liveRetryMaxDelay. A failing projection used to retry, and
// re-verify the whole case, at every tick.
func liveRetryDelay(failures int) time.Duration {
	delay := liveProjectionPollInterval
	for range failures - 1 {
		if delay >= liveRetryMaxDelay {
			break
		}
		delay *= 2
	}
	return min(delay, liveRetryMaxDelay)
}

var (
	errIngestionSetupConflict = errors.New("case setup is busy")
	errIngestionCaseExists    = errors.New("ingestion case already exists")
	errIngestionSourceChanged = errors.New("received source changed before finalization")
	errIngestionImportFailed  = errors.New("received logs could not be imported")
)

// networkIngestionReceiver is the durable receiver behind a live ingestion
// service, *ingest.Receiver: its committed checkpoint feeds the projection,
// and scan removal and pre-seal cleanup mutate it.
type networkIngestionReceiver interface {
	Serve(context.Context) error
	Close() error
	Snapshot() ingest.Snapshot
	Finalize(context.Context, bool) error
	CheckFinalize(bool, []ingest.ScanRemoval) error
	PauseReceipt() func()
	CommittedCheckpoint() (ingest.Checkpoint, error)
	PreviewScanRemoval(string) (ingest.ScanRemoval, error)
	RemoveScansIfUnchanged([]ingest.ScanRemoval) ([]ingest.ScanRemoval, error)
	RestoreScans([]ingest.ScanRemoval) error
	DiscardRemovedScanSources([]string) error
	DiscardPendingRemovedScanSources() error
	StopReceipt() error
}

// generationNetworkIngestionReceiver tells an idle projection tick that the
// committed checkpoint has not changed since it last read it.
type generationNetworkIngestionReceiver interface {
	CommittedGeneration() uint64
}

type ingestionService struct {
	receiver      networkIngestionReceiver
	host          *caseHost
	caseName      string
	caseDir       string
	listenAddress string
	senderAddress string
	transport     string
	liveConfig    importer.LiveConfig

	projectionMu     sync.Mutex
	live             *importer.LiveCase
	statusMu         sync.RWMutex
	liveSnapshot     importer.LiveSnapshot
	checkpointID     string
	projectionStatus string
	projectionError  string
	// Guarded by statusMu: how many projection ticks failed in a row, when
	// the next tick may retry, and the error of the last one.
	projectionFailures int
	projectionRetryAt  time.Time
	projectionRetryErr error
	mutationMu         sync.Mutex

	// Guarded by projectionMu: a tick last found the projection current with
	// checkpoint identity idleCheckpointID at receiver generation
	// idleGeneration. While both still hold, a tick does not read the
	// checkpoint again.
	idleGeneration   uint64
	idleCheckpointID string
	// Guarded by projectionMu: when a tick first left committed records for
	// a later tick (zero while none are held back), and the receiver
	// generation of the last tick that left them.
	heldSince      time.Time
	heldGeneration uint64
	// Guarded by projectionMu: the tick of the last compaction of the open
	// case and how long it took, and how many batches beyond a compaction's
	// start the next one (liveCompactionBatches; tests lower it).
	compactedAt       time.Time
	compactionTook    time.Duration
	compactionBatches int64

	scanRemovalTokensMu sync.Mutex
	scanRemovalTokens   map[string]scanRemovalToken

	runMu     sync.Mutex
	runCancel context.CancelFunc
	runDone   chan struct{}
	closeOnce sync.Once
	closeErr  error
}

type ingestionSnapshotDTO struct {
	ingest.Snapshot
	CaseAvailable       bool   `json:"case_available"`
	DataRevision        int64  `json:"data_revision"`
	MaterializedRecords int64  `json:"materialized_records"`
	ProjectionStatus    string `json:"projection_status,omitempty"`
	ProjectionError     string `json:"projection_error,omitempty"`
	// ProjectionFailures counts the projection ticks that failed in a row,
	// and ProjectionRetryAt is when the projection retries; both are absent
	// while it does not fail.
	ProjectionFailures int        `json:"projection_failures,omitempty"`
	ProjectionRetryAt  *time.Time `json:"projection_retry_at,omitempty"`
}

type ingestionServiceDTO struct {
	Enabled            bool                  `json:"enabled"`
	Accepting          bool                  `json:"accepting"`
	CaseAutomatic      bool                  `json:"case_automatic,omitempty"`
	SessionResumed     bool                  `json:"session_resumed,omitempty"`
	CaseName           string                `json:"case_name,omitempty"`
	Transport          string                `json:"transport,omitempty"`
	ListenAddress      string                `json:"listen_address,omitempty"`
	SenderAddress      string                `json:"sender_address,omitempty"`
	DisplayAddress     string                `json:"display_address,omitempty"`
	AllowedSenderCIDRs []string              `json:"allowed_sender_cidrs,omitempty"`
	LogTimezone        string                `json:"log_timezone,omitempty"`
	MaxConnections     int                   `json:"max_connections,omitempty"`
	Session            *ingestionSnapshotDTO `json:"session,omitempty"`
}

type finalizeIngestionRequest struct {
	AllowPartial *bool                        `json:"allow_partial"`
	CleanupScans []finalizeScanCleanupRequest `json:"cleanup_scans,omitempty"`
}

type finalizeScanCleanupRequest struct {
	ScanRef           string `json:"scan_ref"`
	ConfirmationToken string `json:"confirmation_token"`
}

func newIngestionService(
	host *caseHost,
	receiver networkIngestionReceiver,
	caseName, listenAddress, senderAddress, transport string,
) (*ingestionService, error) {
	caseDir, err := host.caseDirForName(caseName)
	if err != nil {
		return nil, fmt.Errorf("resolve live ingestion case: %w", err)
	}
	snapshot := receiver.Snapshot()
	config := importer.LiveConfig{
		CaseName: caseName, CaseDir: caseDir, SessionID: snapshot.SessionID,
		LogTimezone: host.cfg.IngestLogTimezone,
	}
	service := &ingestionService{
		receiver: receiver, host: host, caseName: caseName, caseDir: caseDir,
		listenAddress: listenAddress, senderAddress: senderAddress,
		transport: transport, liveConfig: config,
		projectionStatus:  "waiting",
		compactionBatches: liveCompactionBatches,
	}
	live, err := importer.OpenLive(config)
	if err != nil {
		// Older completed receiver cases predate the append-only live state. They
		// remain readable, but there is no open projection to recover.
		if snapshot.Lifecycle == ingest.LifecyclePublished {
			meta, metaErr := timeline.LoadCaseMeta(caseDir)
			if metaErr == nil && meta.Ingestion != nil && meta.Ingestion.SessionID == snapshot.SessionID {
				service.projectionStatus = "complete"
				return service, nil
			}
		}
		service.setProjectionFailure()
		log.Warn().Err(err).Str("case", caseName).Msg("Live ingestion projection will retry during service operation")
		return service, nil
	}
	service.live = live
	service.liveSnapshot = live.Snapshot()
	if service.liveSnapshot.Materialized {
		service.projectionStatus = "current"
	}
	return service, nil
}

func (s *ingestionService) startProjection(parent context.Context) {
	if s == nil || !s.hasLiveProjection(s.liveConfig.SessionID, s.caseName) {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.runCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.runCancel = cancel
	s.runDone = make(chan struct{})
	go func() {
		defer close(s.runDone)
		s.superviseProjection(ctx)
	}()
}

func (s *ingestionService) projectionLoop(ctx context.Context) {
	ticker := time.NewTicker(liveProjectionPollInterval)
	defer ticker.Stop()
	var lastFailureLog time.Time
	// The first tick projects at once what the receiver committed before this
	// start, as recovery always has; later ticks coalesce.
	err := s.projectCommittedAndMaybeActivate(ctx)
	for {
		if err != nil && ctx.Err() == nil {
			if lastFailureLog.IsZero() || time.Since(lastFailureLog) >= 10*time.Second {
				log.Warn().Err(err).Str("case", s.caseName).Msg("Live ingestion projection will retry")
				lastFailureLog = time.Now()
			}
		} else if err == nil {
			lastFailureLog = time.Time{}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err = s.projectDueAndMaybeActivate(ctx, time.Now())
	}
}

// projectCommittedAndMaybeActivate is projectDueAndMaybeActivate projecting
// every committed record at once.
func (s *ingestionService) projectCommittedAndMaybeActivate(ctx context.Context) error {
	return s.projectDueAndMaybeActivate(ctx, time.Time{})
}

// projectDueAndMaybeActivate keeps receiver-case activation outside the
// projection critical section. This preserves the global admission lock order
// used by finalization and manual case lifecycle operations (see serviceCase).
func (s *ingestionService) projectDueAndMaybeActivate(ctx context.Context, now time.Time) error {
	err := s.projectDue(ctx, now)
	if s.host != nil && ctx.Err() == nil {
		s.host.maybeActivateReceiverCase()
	}
	return err
}

// projectCommitted projects every record the receiver has committed.
func (s *ingestionService) projectCommitted(ctx context.Context) error {
	return s.projectDue(ctx, time.Time{})
}

// projectDue is a projection tick at now: it projects the committed records
// once they are due (see liveProjectionBacklogBytes) and leaves them for a
// later tick until then. A zero now projects them at once.
func (s *ingestionService) projectDue(ctx context.Context, now time.Time) error {
	// Scan removal and pre-seal cleanup change the receiver checkpoint and
	// rebuild the projection under projectionMu. Read the checkpoint only
	// after taking it: a tick that waited behind a removal must not apply the
	// checkpoint from before it. CommittedCheckpoint takes no receiver lock.
	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()
	if err := s.projectionRetryPending(now); err != nil {
		return err
	}
	err := s.projectDueLocked(ctx, now)
	s.recordProjectionTick(now, err)
	return err
}

// projectionRetryPending returns the error of the last failed tick while a
// tick at now comes before the retry that failure scheduled. A zero now, a
// projection that an operation asks for, never waits.
func (s *ingestionService) projectionRetryPending(now time.Time) error {
	if now.IsZero() {
		return nil
	}
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	if s.projectionFailures > 0 && now.Before(s.projectionRetryAt) {
		return s.projectionRetryErr
	}
	return nil
}

// recordProjectionTick schedules the retry of a failed tick at now
// (liveRetryDelay), and a successful tick resets the delay. A tick that a
// close cancelled is neither.
func (s *ingestionService) recordProjectionTick(now time.Time, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if err == nil {
		s.projectionFailures, s.projectionRetryAt, s.projectionRetryErr = 0, time.Time{}, nil
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	s.projectionFailures++
	s.projectionRetryAt = now.Add(liveRetryDelay(s.projectionFailures))
	s.projectionRetryErr = err
}

// projectDueLocked is projectDue under projectionMu.
func (s *ingestionService) projectDueLocked(ctx context.Context, now time.Time) error {
	// A published live case accepts no further checkpoint.
	if s.live != nil && s.live.Lifecycle() == string(ingest.LifecyclePublished) {
		return nil
	}
	// Read the generation before the checkpoint: a manifest published after
	// this point changes it, so the next tick reads the checkpoint again.
	generations, tracked := s.receiver.(generationNetworkIngestionReceiver)
	var generation uint64
	if tracked {
		generation = generations.CommittedGeneration()
		if s.checkpointUnchangedLocked(generation) || s.heldBackLocked(generation, now) {
			return nil
		}
	}
	checkpoint, err := s.receiver.CommittedCheckpoint()
	if err != nil {
		s.setProjectionFailure()
		return err
	}
	checkpointID, err := liveCheckpointIdentity(checkpoint)
	if err != nil {
		s.setProjectionFailure()
		return err
	}
	if err := s.ensureLiveProjectionLocked(); err != nil {
		s.setProjectionFailure()
		return err
	}
	if s.live.Lifecycle() == string(ingest.LifecyclePublished) {
		return nil
	}
	s.statusMu.RLock()
	currentID := s.checkpointID
	alreadyCurrent := checkpointID == currentID && s.liveSnapshot.CaughtUp
	s.statusMu.RUnlock()
	if alreadyCurrent {
		s.heldSince = time.Time{}
		if tracked {
			// Keep the projected identity, not the equal one just encoded:
			// checkpointUnchangedLocked then compares a string with itself,
			// which takes constant time.
			s.idleGeneration, s.idleCheckpointID = generation, currentID
		}
		return nil
	}

	liveCheckpoint := liveCheckpointFromReceiver(checkpoint, s.transport == "tls")
	if projectionHoldsRemovedSource(s.live.Snapshot(), checkpoint) {
		return s.finishInterruptedScanRemovalLocked(ctx, liveCheckpoint, checkpointID)
	}
	if !now.IsZero() && !s.backlogDueLocked(checkpoint, generation, now) {
		return nil
	}
	s.heldSince = time.Time{}
	if err := s.applyCheckpointLocked(ctx, liveCheckpoint, checkpointID); err != nil {
		return err
	}
	// Only the loop's own ticks compact: a seal compacts itself, and a
	// removal preview or Close must not wait for a compaction.
	if !now.IsZero() {
		s.compactWhileOpenLocked(ctx, liveCheckpoint, now)
	}
	return nil
}

// applyCheckpointLocked projects checkpoint, one batch at a time, until the
// projection has caught up with it. Call only under projectionMu.
func (s *ingestionService) applyCheckpointLocked(ctx context.Context, checkpoint importer.LiveCheckpoint, checkpointID string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		next, err := s.applyStagedLocked(ctx, checkpoint)
		if err != nil {
			return err
		}
		s.statusMu.Lock()
		s.liveSnapshot = next
		s.projectionStatus = "processing"
		s.projectionError = ""
		s.statusMu.Unlock()
		if next.CaughtUp {
			s.statusMu.Lock()
			s.checkpointID = checkpointID
			s.projectionStatus = "current"
			s.statusMu.Unlock()
			return nil
		}
	}
}

// applyStagedLocked is one projection step. It stages the batch without the
// query gate: it parses, encodes, writes, syncs and hashes the batch while
// API and MCP queries go on (importer.LiveStage), and takes the gate only to
// publish the staged batch, which is a rename and the state swap.
//
// projectionMu, held from the stage to the commit, keeps a scan removal and
// a seal from changing the case in between; they wait for the step, as they
// waited for a whole Apply before. A close that cancels ctx while the batch
// is staged publishes nothing: the staged batch is discarded, and the next
// start stages it again from the receiver's spools. Call only under
// projectionMu.
func (s *ingestionService) applyStagedLocked(ctx context.Context, checkpoint importer.LiveCheckpoint) (importer.LiveSnapshot, error) {
	if s.live.Failed() {
		// A publication failed, and so did the recovery that followed it.
		s.setProjectionFailure()
		if err := s.recoverProjectionLocked(); err != nil {
			return importer.LiveSnapshot{}, err
		}
	}
	stage, err := s.live.Stage(ctx, checkpoint)
	if err != nil {
		if ctx.Err() == nil {
			s.setProjectionFailure()
		}
		return importer.LiveSnapshot{}, err
	}
	defer func() {
		if err := stage.Discard(); err != nil {
			log.Warn().Err(err).Str("case", s.caseName).Msg("A staged live batch could not be removed; it is removed when the case is opened again")
		}
	}()
	if !stage.Publishes() {
		return stage.Commit()
	}
	var next importer.LiveSnapshot
	err = s.publishRecovering(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var commitErr error
		next, commitErr = stage.Commit()
		return commitErr
	})
	return next, err
}

// checkpointUnchangedLocked reports whether the projection is still current
// with the checkpoint a tick read at this receiver generation: no manifest
// was published since, and no scan removal or cleanup has replaced the
// projected checkpoint. Call only under projectionMu.
func (s *ingestionService) checkpointUnchangedLocked(generation uint64) bool {
	if s.live == nil || s.idleCheckpointID == "" || generation != s.idleGeneration {
		return false
	}
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	return s.idleCheckpointID == s.checkpointID && s.liveSnapshot.CaughtUp
}

// heldBackLocked reports whether a tick at now still leaves the records that
// an earlier tick left for later: no manifest was published since, so they
// have not grown, they are not due yet, and the projection is not retrying a
// failure. Call only under projectionMu.
func (s *ingestionService) heldBackLocked(generation uint64, now time.Time) bool {
	if now.IsZero() || s.heldSince.IsZero() || generation != s.heldGeneration ||
		!now.Before(s.heldSince.Add(liveProjectionBacklogDelay)) {
		return false
	}
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	return s.projectionStatus != "retrying"
}

// backlogDueLocked reports whether a tick at now projects the committed
// records of checkpoint that the projection does not hold yet: once they
// amount to liveProjectionBacklogBytes or liveProjectionBacklogDelay after a
// tick first left them, and at once while the case has no batch or the
// projection retries a failure. Otherwise it notes that this tick left them.
// Call only under projectionMu.
func (s *ingestionService) backlogDueLocked(checkpoint ingest.Checkpoint, generation uint64, now time.Time) bool {
	since := s.heldSince
	if since.IsZero() {
		since = now
	}
	s.statusMu.RLock()
	due := !s.liveSnapshot.Materialized || s.projectionStatus == "retrying" ||
		!now.Before(since.Add(liveProjectionBacklogDelay)) ||
		unprojectedBytes(s.liveSnapshot, checkpoint) >= liveProjectionBacklogBytes
	s.statusMu.RUnlock()
	if !due {
		s.heldSince, s.heldGeneration = since, generation
	}
	return due
}

// unprojectedBytes is how many committed source bytes of checkpoint the
// projection does not hold yet.
func unprojectedBytes(projected importer.LiveSnapshot, checkpoint ingest.Checkpoint) int64 {
	cursors := make(map[string]int64, len(projected.Sources))
	for _, source := range projected.Sources {
		cursors[source.Name] = source.Bytes
	}
	var pending int64
	for _, source := range checkpoint.Sources {
		if bytes := source.Bytes - cursors[source.Name]; bytes > 0 {
			pending += bytes
		}
	}
	return pending
}

// projectionHoldsRemovedSource reports whether the projection still holds a
// source that the receiver checkpoint no longer lists. Only a scan removal
// takes a source out of the checkpoint, and Apply can never catch up with
// such a checkpoint.
func projectionHoldsRemovedSource(projected importer.LiveSnapshot, checkpoint ingest.Checkpoint) bool {
	committed := make(map[string]struct{}, len(checkpoint.Sources))
	for _, source := range checkpoint.Sources {
		committed[source.Name] = struct{}{}
	}
	for _, source := range projected.Sources {
		if _, ok := committed[source.Name]; !ok {
			return true
		}
	}
	return false
}

// finishInterruptedScanRemovalLocked rebuilds the projection from a checkpoint
// that omits a projected source. A scan removal makes its receiver tombstone
// durable before it publishes the rebuilt projection; this state remains when
// the process stopped in between, or when the rebuild failed and the receiver
// refused the rollback. Call only under projectionMu.
func (s *ingestionService) finishInterruptedScanRemovalLocked(
	ctx context.Context, checkpoint importer.LiveCheckpoint, checkpointID string,
) error {
	var next importer.LiveSnapshot
	if err := s.publishRecovering(func() error {
		var rebuildErr error
		next, rebuildErr = s.live.Rebuild(ctx, checkpoint)
		return rebuildErr
	}); err != nil {
		return err
	}
	s.statusMu.Lock()
	s.liveSnapshot = next
	s.checkpointID = checkpointID
	s.projectionStatus = "current"
	s.projectionError = ""
	s.statusMu.Unlock()
	log.Info().Str("case", s.caseName).Int64("records", next.ProjectedRecords).
		Msg("Live case rebuilt to finish an interrupted scan removal")
	// The removal never reached the discard of its scans' spools.
	if err := s.receiver.DiscardPendingRemovedScanSources(); err != nil {
		log.Warn().Err(err).Str("case", s.caseName).
			Msg("Removed scan spools could not all be discarded automatically; the next removal or start tries again")
	}
	return nil
}

func (s *ingestionService) hasLiveProjection(sessionID, caseName string) bool {
	if s == nil || sessionID == "" || !strings.EqualFold(caseName, s.caseName) {
		return false
	}
	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()
	s.statusMu.RLock()
	completeWithoutLiveState := s.live == nil && s.projectionStatus == "complete"
	s.statusMu.RUnlock()
	return !completeWithoutLiveState && s.liveConfig.SessionID == sessionID
}

func (s *ingestionService) ensureLiveProjectionLocked() error {
	if s.live != nil {
		return nil
	}
	live, err := importer.OpenLive(s.liveConfig)
	if err != nil {
		return err
	}
	s.live = live
	s.statusMu.Lock()
	s.liveSnapshot = live.Snapshot()
	s.statusMu.Unlock()
	return nil
}

func liveCheckpointIdentity(checkpoint ingest.Checkpoint) (string, error) {
	encoded, err := json.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func liveCheckpointFromReceiver(checkpoint ingest.Checkpoint, tlsEnabled bool) importer.LiveCheckpoint {
	sources := make([]importer.LiveSource, 0, len(checkpoint.Sources))
	for _, source := range checkpoint.Sources {
		sources = append(sources, importer.LiveSource{
			Name: source.Name, Path: source.Path, CommittedBytes: source.Bytes,
			CommittedRecords: source.Records, Fallback: source.Fallback,
		})
	}
	return importer.LiveCheckpoint{
		SessionID: checkpoint.Summary.SessionID,
		Sources:   sources,
		Ingestion: ingestionMetaFromSummary(checkpoint.Summary, tlsEnabled),
	}
}

func (s *ingestionService) publish(update func() error) error {
	if s.host == nil {
		return update()
	}
	return s.host.commitCaseData(s.caseDir, update)
}

// publishRecovering keeps adoption of a possibly committed live batch in the
// same publication critical section as the failed attempt. A live batch is
// renamed into the queryable events tree before its redundant state and case
// metadata are materialized, so an error can mean "committed evidence needs
// adoption" rather than "nothing changed". Returning nil to commitCaseData
// after recovery makes an active query engine advance its generation; the
// original error is still returned to the projection loop for retry/reporting.
// An update cancelled before it changed anything, such as a staged batch
// that a close cancelled while it waited for the gate, keeps the generation
// and needs no recovery: its context error leaves the live case usable
// (importer.LiveCase.Failed).
func (s *ingestionService) publishRecovering(update func() error) error {
	var updateErr error
	cancelled := false
	commitErr := s.publish(func() error {
		updateErr = update()
		if updateErr == nil {
			return nil
		}
		if (errors.Is(updateErr, context.Canceled) || errors.Is(updateErr, context.DeadlineExceeded)) && !s.live.Failed() {
			cancelled = true
			return updateErr
		}
		if recoveryErr := s.recoverProjectionAfterFailureLocked(); recoveryErr != nil {
			updateErr = errors.Join(updateErr, recoveryErr)
		}
		// The failed update may already have changed the Parquet glob, live state,
		// or metadata. Treat the attempt as a new visible generation even when
		// recovery itself could not finish; a later retry remains fail-closed.
		return nil
	})
	if cancelled {
		return updateErr
	}
	if commitErr != nil {
		if updateErr != nil {
			return errors.Join(updateErr, commitErr)
		}
		return commitErr
	}
	return updateErr
}

// recoverProjectionLocked replaces a failed live projection with one
// recovered from the case on disk, like recoverProjectionAfterFailureLocked,
// but it reads and hashes every committed batch without the query gate
// (importer.PrepareLiveRecovery) and takes the gate only to write the state
// and case metadata that recovery derives. publishRecovering recovers a
// failed publication in its own critical section instead, so that no query
// sees what the failure left; this one recovers a projection whose earlier
// recovery failed too, which every retry did under the gate before. Call
// only under projectionMu, which keeps every other writer of the case out.
func (s *ingestionService) recoverProjectionLocked() error {
	recovery, err := importer.PrepareLiveRecovery(s.liveConfig)
	if err != nil {
		return err
	}
	var recovered *importer.LiveCase
	var openErr error
	// A failed Open may still have replaced the case metadata: advance the
	// generation either way, as publishRecovering does.
	if err := s.publish(func() error {
		recovered, openErr = recovery.Open()
		return nil
	}); err != nil {
		return errors.Join(openErr, err)
	}
	if openErr != nil {
		return openErr
	}
	s.live = recovered
	s.statusMu.Lock()
	s.liveSnapshot = recovered.Snapshot()
	s.statusMu.Unlock()
	return nil
}

func (s *ingestionService) recoverProjectionAfterFailureLocked() error {
	s.setProjectionFailure()
	recovered, err := importer.OpenLive(s.liveConfig)
	if err != nil {
		return err
	}
	s.live = recovered
	s.statusMu.Lock()
	s.liveSnapshot = recovered.Snapshot()
	s.statusMu.Unlock()
	return nil
}

func (s *ingestionService) setProjectionFailure() {
	s.statusMu.Lock()
	s.projectionStatus = "retrying"
	s.projectionError = liveProjectionRetryMessage
	s.statusMu.Unlock()
}

func (s *ingestionService) Close() error {
	if s == nil || s.receiver == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.runMu.Lock()
		cancel, done := s.runCancel, s.runDone
		s.runMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			<-done
		}
		s.projectHeldBack()
		s.projectionMu.Lock()
		if s.live != nil {
			_ = s.live.Close()
		}
		s.projectionMu.Unlock()
		s.closeErr = s.receiver.Close()
	})
	return s.closeErr
}

// projectHeldBack projects every committed record when the projection loop
// has left some for a later tick, so that the case keeps them while the
// service is down. Records committed after the last tick are projected after
// the next start, as before. Close calls it once the loop has stopped.
func (s *ingestionService) projectHeldBack() {
	s.projectionMu.Lock()
	heldBack := !s.heldSince.IsZero()
	s.projectionMu.Unlock()
	if !heldBack {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveProjectionShutdownTimeout)
	defer cancel()
	if err := s.projectCommitted(ctx); err != nil {
		log.Warn().Err(err).Str("case", s.caseName).
			Msg("Live ingestion could not project held-back records before stopping; they are projected after the next start")
	}
}

// caseAvailable reports what state reports as the session's CaseAvailable.
// Once the live case is materialized it answers without a receiver snapshot,
// which copies every scan under the receiver lock; the projection loop asks
// after every tick.
func (s *ingestionService) caseAvailable() bool {
	if s == nil || s.receiver == nil {
		return false
	}
	s.statusMu.RLock()
	materialized := s.liveSnapshot.Materialized
	s.statusMu.RUnlock()
	if materialized {
		return true
	}
	session := s.state().Session
	return session != nil && session.CaseAvailable
}

func (s *ingestionService) state() ingestionServiceDTO {
	if s == nil || s.receiver == nil {
		return ingestionServiceDTO{Enabled: false}
	}
	snapshot := s.receiver.Snapshot()
	s.statusMu.RLock()
	liveSnapshot := s.liveSnapshot
	projectionStatus := s.projectionStatus
	projectionError := s.projectionError
	projectionFailures := s.projectionFailures
	var projectionRetryAt *time.Time
	if projectionFailures > 0 {
		retryAt := s.projectionRetryAt.UTC()
		projectionRetryAt = &retryAt
	}
	s.statusMu.RUnlock()
	caseAvailable := liveSnapshot.Materialized
	if !caseAvailable && snapshot.Lifecycle == ingest.LifecyclePublished {
		if meta, err := timeline.LoadCaseMeta(s.caseDir); err == nil && meta.Ingestion != nil &&
			meta.Ingestion.SessionID == snapshot.SessionID {
			caseAvailable = true
			if liveSnapshot.Revision == 0 {
				liveSnapshot.Revision = meta.Ingestion.DataRevision
				liveSnapshot.ProjectedRecords = meta.Ingestion.MaterializedRecords
			}
		}
	}
	listenAddress := snapshot.ListenAddress
	if strings.TrimSpace(listenAddress) == "" {
		listenAddress = s.listenAddress
	}
	senderAddress := strings.TrimSpace(s.senderAddress)
	if senderAddress == "" {
		senderAddress = listenAddress
	}
	var allowedSenderCIDRs []string
	var logTimezone string
	var maxConnections int
	if s.host != nil {
		allowedSenderCIDRs = append([]string(nil), s.host.cfg.IngestAllowCIDRs...)
		logTimezone = s.host.cfg.IngestLogTimezone
		maxConnections = s.host.cfg.IngestMaxConnections
	}
	session := &ingestionSnapshotDTO{
		Snapshot: snapshot, CaseAvailable: caseAvailable,
		DataRevision: liveSnapshot.Revision, MaterializedRecords: liveSnapshot.ProjectedRecords,
		ProjectionStatus: projectionStatus, ProjectionError: projectionError,
		ProjectionFailures: projectionFailures, ProjectionRetryAt: projectionRetryAt,
	}
	return ingestionServiceDTO{
		Enabled:            true,
		Accepting:          snapshot.Lifecycle == ingest.LifecycleOpen && snapshot.Transport != ingest.TransportClosed,
		CaseAutomatic:      snapshot.AutoManaged,
		SessionResumed:     snapshot.Resumed,
		CaseName:           s.caseName,
		Transport:          s.transport,
		ListenAddress:      listenAddress,
		SenderAddress:      senderAddress,
		DisplayAddress:     s.transport + "://" + senderAddress,
		AllowedSenderCIDRs: allowedSenderCIDRs,
		LogTimezone:        logTimezone,
		MaxConnections:     maxConnections,
		Session:            session,
	}
}

func (h *caseHost) commitCaseData(caseDir string, update func() error) error {
	return h.commitCaseDataWithLease(caseDir, func(_ *caseRuntime, _ *storage.QueryGenerationLease) error {
		return update()
	})
}

func (h *caseHost) commitCaseDataWithLease(caseDir string, update func(*caseRuntime, *storage.QueryGenerationLease) error) error {
	// Keep activation from constructing a runtime from a half-published case.
	// When the destination already has a runtime, take a lifecycle reference and
	// release the host locks before waiting for query readers. That lets
	// deactivateCase cancel a long-running reader while Runtime.Close waits for
	// this publication to finish, rather than forming a lock cycle. serviceCase
	// documents the lock order.
	h.activationMu.Lock()
	h.runtimeMu.RLock()
	runtime := h.runtime
	if runtime == nil || runtime.query == nil || !sameCaseDirectory(runtime.caseDir, caseDir) {
		h.runtimeMu.RUnlock()
		defer h.activationMu.Unlock()
		return update(nil, nil)
	}
	releaseRuntime, acquired := runtime.acquireOperation()
	h.runtimeMu.RUnlock()
	if !acquired {
		defer h.activationMu.Unlock()
		// A closing runtime can still have requests or workers writing saved
		// references. Drain them before an unbound destructive publication.
		runtime.Close()
		return update(nil, nil)
	}
	h.activationMu.Unlock()
	defer releaseRuntime()

	_, err := runtime.query.CommitQueryGenerationWithLease(func(lease *storage.QueryGenerationLease) error {
		return update(runtime, lease)
	})
	return err
}

func sameCaseDirectory(left, right string) bool {
	leftAbsolute, leftErr := filepath.Abs(left)
	rightAbsolute, rightErr := filepath.Abs(right)
	return leftErr == nil && rightErr == nil && filepath.Clean(leftAbsolute) == filepath.Clean(rightAbsolute)
}

func (h *caseHost) ingestionState() ingestionServiceDTO {
	if h == nil || h.ingestion == nil {
		return ingestionServiceDTO{Enabled: false}
	}
	return h.ingestion.state()
}

func (h *caseHost) reservesIngestionCase(name string) bool {
	return h != nil && h.ingestion != nil && h.ingestion.receiver != nil &&
		strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(h.ingestion.caseName))
}

// handleIngestionState answers GET /api/ingest. With thousands of scans the
// status is megabytes, and the Receiver panel polls it every few seconds: an
// unchanged status answers 304 to the ETag of the previous answer.
func (h *caseHost) handleIngestionState(w http.ResponseWriter, r *http.Request) {
	writeJSONWithETag(w, r, h.ingestionState())
}

func (h *caseHost) handleFinalizeIngestion(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	if h.ingestion == nil || h.ingestion.receiver == nil {
		writeError(w, http.StatusNotFound, "network ingestion is not enabled")
		return
	}

	var request finalizeIngestionRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxIngestionFinalizeBody+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "request body must be a JSON object containing allow_partial and optional cleanup_scans")
		return
	}
	if request.AllowPartial == nil {
		writeError(w, http.StatusBadRequest, "request body must be a JSON object containing allow_partial")
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "request body must contain exactly one JSON object")
		return
	}

	if len(request.CleanupScans) > maxFinalizeCleanupScans {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("cleanup_scans must contain at most %d entries", maxFinalizeCleanupScans))
		return
	}

	// Sealing stops receipt before it publishes the case. Finish the seal even
	// if the browser tab reloads, which would otherwise fail it halfway, with
	// the bound a scan removal has (a seal can include cleanup removals).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), scanRemovalTimeout)
	defer cancel()
	err := h.ingestion.cleanupAndFinalize(ctx, *request.AllowPartial, request.CleanupScans)
	if err != nil {
		switch {
		case errors.Is(err, errFinalizeCleanupInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, ingest.ErrScanNotFound), errors.Is(err, ingest.ErrScanRemoved):
			writeError(w, http.StatusConflict, scanCleanupConflictMessage(err, "the selected scan is no longer available; reopen the seal review and try again"))
		case errors.Is(err, ingest.ErrScanConnected):
			writeError(w, http.StatusConflict, scanCleanupConflictMessage(err, "a selected scan has an active sender connection; disconnect it before sealing"))
		case errors.Is(err, ingest.ErrScanRemovalConflict), errors.Is(err, errScanRemovalTokenChanged):
			writeError(w, http.StatusPreconditionFailed, scanCleanupConflictMessage(err, "a selected scan changed after the cleanup review; reopen the review and confirm again"))
		case errors.Is(err, errScanRemovalTokenRequired):
			writeError(w, http.StatusPreconditionRequired, scanCleanupConflictMessage(err, "every cleanup scan requires a current confirmation token"))
		case errors.Is(err, errScanRemovalBlocked):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, ingest.ErrIncomplete):
			writeError(w, http.StatusConflict, "THOR completion or report-count coverage is incomplete; review the receiver state or explicitly allow partial finalization")
		case errors.Is(err, ingest.ErrNoRecords):
			writeError(w, http.StatusConflict, "no received THOR records are available to finalize")
		case errors.Is(err, ingest.ErrAlreadyFinalized):
			writeError(w, http.StatusConflict, "the received case has already been finalized")
		case errors.Is(err, ingest.ErrFinalizing):
			writeError(w, http.StatusConflict, "the received case is already being finalized")
		case errors.Is(err, ingest.ErrReceiveFailed):
			writeError(w, http.StatusConflict, "receiving stopped because received data could not be stored or verified; fix the cause and restart THOR Lens to continue this case from the last checkpoint")
		case errors.Is(err, ingest.ErrActiveConnections):
			writeError(w, http.StatusConflict, activeConnectionsMessage(err))
		case errors.Is(err, ingest.ErrCaseConflict):
			writeError(w, http.StatusConflict, "the destination case does not belong to this ingestion session")
		case errors.Is(err, ingest.ErrClosed):
			writeError(w, http.StatusConflict, "the network ingestion service is closed")
		case errors.Is(err, errIngestionSetupConflict), errors.Is(err, errIngestionCaseExists):
			writeError(w, http.StatusConflict, err.Error())
		default:
			log.Error().Err(err).Str("case", h.ingestion.caseName).Msg("Network ingestion finalization failed")
			writeError(w, http.StatusInternalServerError, "network ingestion could not be finalized")
		}
		return
	}
	writeJSON(w, h.ingestionState())
}

func (s *ingestionService) finalizeLive(ctx context.Context, request ingest.FinalizeRequest) error {
	if s == nil || request.IngestionSummary.SessionID != s.liveConfig.SessionID ||
		!strings.EqualFold(request.CaseName, s.caseName) {
		return importer.ErrLiveCaseConflict
	}
	checkpoint := liveCheckpointFromReceiver(ingest.Checkpoint{
		Summary: request.IngestionSummary, Sources: request.Sources,
	}, s.transport == "tls")
	checkpointID, err := liveCheckpointIdentity(ingest.Checkpoint{
		Summary: request.IngestionSummary, Sources: request.Sources,
	})
	if err != nil {
		return err
	}

	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()
	if err := s.ensureLiveProjectionLocked(); err != nil {
		s.setProjectionFailure()
		return err
	}
	// Project the records left first, staging each batch without the query
	// gate, and compact the case, so that Finalize only seals the metadata
	// under it.
	if s.live.Lifecycle() != string(ingest.LifecyclePublished) {
		if err := s.applyCheckpointLocked(ctx, checkpoint, checkpointID); err != nil {
			return err
		}
		if err := s.compactForSealLocked(ctx, checkpoint); err != nil {
			log.Warn().Err(err).Str("case", s.caseName).
				Msg("The live case could not be compacted for its seal; it is sealed with the batches it has")
		}
	}
	var result *importer.Result
	err = s.publishRecovering(func() error {
		var finalizeErr error
		result, finalizeErr = s.live.Finalize(ctx, checkpoint)
		return finalizeErr
	})
	if err != nil {
		return err
	}
	_ = result
	snapshot := s.live.Snapshot()
	s.statusMu.Lock()
	s.liveSnapshot = snapshot
	s.checkpointID = checkpointID
	s.projectionStatus = "complete"
	s.projectionError = ""
	s.statusMu.Unlock()
	return nil
}

// compactWhileOpenLocked compacts the open case when it has collected enough
// batches and the last compaction is long enough ago (see
// liveCompactionBatches). The case has just caught up with checkpoint. A
// compaction that fails, for example for lack of disk space, leaves the case
// as it is and is tried again after the same wait. Call only under
// projectionMu.
func (s *ingestionService) compactWhileOpenLocked(ctx context.Context, checkpoint importer.LiveCheckpoint, now time.Time) {
	if s.live.ExcessBatches() < s.compactionBatches {
		return
	}
	wait := max(liveCompactionMinInterval, liveCompactionCostFactor*s.compactionTook)
	if !s.compactedAt.IsZero() && now.Sub(s.compactedAt) < wait {
		return
	}
	started := time.Now()
	err := s.compactLocked(ctx, checkpoint, "Live case compacted while it receives")
	s.compactedAt, s.compactionTook = now, time.Since(started)
	if err != nil && ctx.Err() == nil {
		log.Warn().Err(err).Str("case", s.caseName).Dur("retry_after", max(liveCompactionMinInterval, liveCompactionCostFactor*s.compactionTook)).
			Msg("The live case could not be compacted while it receives; queries read its many small batches until a later attempt or the seal")
	}
}

// compactForSealLocked replaces the many small batches of a long receipt
// with as few as a fresh projection of the case writes, before the seal
// publishes it (importer.LiveCompaction). The compaction is staged without
// the query gate and takes the gate only to swap the batch trees. One that
// cannot be staged leaves the case as it is, and the seal goes ahead; a swap
// that fails is recovered like any failed publication (publishRecovering).
// Call only under projectionMu.
func (s *ingestionService) compactForSealLocked(ctx context.Context, checkpoint importer.LiveCheckpoint) error {
	return s.compactLocked(ctx, checkpoint, "Live case compacted for its seal")
}

// compactLocked is the compaction of compactForSealLocked and
// compactWhileOpenLocked; done is what the log says once it has happened.
func (s *ingestionService) compactLocked(ctx context.Context, checkpoint importer.LiveCheckpoint, done string) error {
	before := s.live.Snapshot().Revision
	compaction, err := s.live.StageCompaction(ctx, checkpoint)
	if err != nil || compaction == nil {
		return err
	}
	defer func() { _ = compaction.Discard() }()
	if err := s.publishRecovering(compaction.Commit); err != nil {
		return err
	}
	snapshot := s.live.Snapshot()
	s.statusMu.Lock()
	s.liveSnapshot = snapshot
	s.statusMu.Unlock()
	log.Info().Str("case", s.caseName).Int64("batches_before", before).Int64("batches_after", snapshot.Revision).
		Msg(done)
	return nil
}

// sealTarget is where finalizeReceivedCase publishes a sealed receive session.
type sealTarget struct {
	caseDir string
	// published is set when the session's case is already published.
	published bool
	// live is set when the live projection publishes the case.
	live bool
}

// checkSealTarget returns where the host publishes the case of the receive
// session sessionID, or the error it refuses that seal with. The caller holds
// importAdmission, so that no browser import or case activation changes the
// answer until the seal has ended.
func (h *caseHost) checkSealTarget(caseName, sessionID string) (sealTarget, error) {
	if caseName != h.cfg.IngestCase {
		return sealTarget{}, fmt.Errorf("%w: configured ingestion case does not match", errIngestionSetupConflict)
	}
	if h.hasActiveImport() {
		return sealTarget{}, fmt.Errorf("%w: wait for the browser import", errIngestionSetupConflict)
	}
	liveService := h.ingestion
	useLive := liveService != nil && liveService.hasLiveProjection(sessionID, caseName)

	caseDir, err := h.caseDirForName(caseName)
	if err != nil {
		return sealTarget{}, fmt.Errorf("%w: invalid ingestion case name", errIngestionSetupConflict)
	}
	if info, err := os.Lstat(caseDir); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return sealTarget{}, fmt.Errorf("%w: a case with this name already exists", errIngestionCaseExists)
		}
		publishedMeta, loadErr := timeline.LoadCaseMeta(caseDir)
		sameSession := loadErr == nil && publishedMeta.Ingestion != nil &&
			publishedMeta.Ingestion.SessionID == sessionID
		if sameSession && (strings.EqualFold(publishedMeta.Ingestion.Lifecycle, string(ingest.LifecyclePublished)) ||
			strings.EqualFold(publishedMeta.Ingestion.Finalization.Status, string(ingest.LifecyclePublished))) {
			return sealTarget{caseDir: caseDir, published: true, live: useLive}, nil
		}
		if !useLive || !sameSession {
			return sealTarget{}, fmt.Errorf("%w: a case with this name already exists", errIngestionCaseExists)
		}
	} else if !os.IsNotExist(err) {
		return sealTarget{}, fmt.Errorf("%w: destination case could not be inspected", errIngestionSetupConflict)
	}
	if !useLive {
		h.runtimeMu.RLock()
		hasRuntime := h.runtime != nil
		h.runtimeMu.RUnlock()
		if hasRuntime {
			return sealTarget{}, fmt.Errorf("%w: close the active case", errIngestionSetupConflict)
		}
	}
	return sealTarget{caseDir: caseDir, live: useLive}, nil
}

// finalizeReceivedCase publishes the case of a seal once Receiver.Finalize
// has stopped receipt. The seal (cleanupAndFinalize) holds importAdmission
// across it and has already called checkSealTarget, so that the host does not
// refuse a seal only after receipt has stopped.
func (h *caseHost) finalizeReceivedCase(ctx context.Context, request ingest.FinalizeRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := h.checkSealTarget(request.CaseName, request.IngestionSummary.SessionID)
	if err != nil {
		return err
	}
	if target.published {
		log.Info().Str("case", request.CaseName).Msg("Network-received case was already published for this ingestion session")
		return nil
	}
	if len(request.Sources) == 0 {
		return ingest.ErrNoRecords
	}

	paths := make([]string, 0, len(request.Sources))
	seenPaths := make(map[string]struct{}, len(request.Sources))
	for _, source := range request.Sources {
		cleanPath := filepath.Clean(source.Path)
		if !filepath.IsAbs(cleanPath) || filepath.Base(cleanPath) != source.Name {
			return errIngestionSourceChanged
		}
		if _, duplicate := seenPaths[cleanPath]; duplicate {
			return errIngestionSourceChanged
		}
		info, err := os.Lstat(cleanPath)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != source.Bytes {
			return errIngestionSourceChanged
		}
		seenPaths[cleanPath] = struct{}{}
		paths = append(paths, cleanPath)
	}
	if target.live {
		if err := h.ingestion.finalizeLive(ctx, request); err != nil {
			log.Error().Err(err).Str("case", request.CaseName).Msg("Live network ingestion finalization failed")
			return errIngestionImportFailed
		}
		log.Info().Str("case", request.CaseName).Int("sources", len(paths)).Msg("Live network-received case sealed")
		return nil
	}

	ingestionMeta := ingestionMetaFromSummary(request.IngestionSummary, h.cfg.IngestTLSCert != "")
	ingestionMeta.Lifecycle = string(ingest.LifecyclePublished)
	ingestionMeta.Finalization.Status = string(ingest.LifecyclePublished)
	_, err = importer.Run(importer.Config{
		LogPaths:    paths,
		CaseName:    request.CaseName,
		CaseDir:     target.caseDir,
		EventsDir:   filepath.Join(target.caseDir, "events"),
		Workers:     4,
		Replace:     false,
		LogTimezone: h.cfg.IngestLogTimezone,
		Ingestion:   ingestionMeta,
	})
	if err != nil {
		log.Error().Err(err).Str("case", request.CaseName).Int("sources", len(paths)).Msg("Received THOR logs could not be imported")
		if errors.Is(err, importer.ErrCaseExists) {
			return fmt.Errorf("%w: a case with this name already exists", errIngestionCaseExists)
		}
		return errIngestionImportFailed
	}
	log.Info().Str("case", request.CaseName).Int("sources", len(paths)).Msg("Network-received case published")
	return nil
}

func ingestionMetaFromSummary(summary ingest.Summary, tlsEnabled bool) *timeline.IngestionMeta {
	transport := "tcp"
	if tlsEnabled {
		transport = "tls"
	}
	lifecycle := summary.Lifecycle
	if lifecycle == "" {
		lifecycle = ingest.LifecyclePublished
	}
	var finalizedAt time.Time
	if summary.FinalizedAt != nil {
		finalizedAt = summary.FinalizedAt.UTC()
	}
	meta := &timeline.IngestionMeta{
		NetworkReceived:         true,
		Transport:               transport,
		SessionID:               summary.SessionID,
		Sessions:                summary.Sessions,
		ConnectionsAccepted:     summary.ConnectionsAccepted,
		DeniedConnections:       summary.DeniedConnections,
		TransportErrors:         summary.TransportErrors,
		Lifecycle:               string(lifecycle),
		Health:                  string(summary.Health),
		Completeness:            string(summary.Completeness),
		Coverage:                string(summary.Coverage),
		Records:                 summary.Records,
		Bytes:                   summary.Bytes,
		Rejected:                summary.Rejected,
		Diagnostics:             summary.Diagnostics,
		IdentifiedScans:         summary.IdentifiedScans,
		ReportedCompleteScans:   summary.ReportedCompleteScans,
		PopulationEligibleScans: summary.PopulationEligibleScans,
		UnidentifiedRecords:     summary.UnidentifiedRecords,
		FirstReceivedAt:         cloneIngestionTime(summary.FirstReceivedAt),
		LastReceivedAt:          cloneIngestionTime(summary.LastReceivedAt),
		Finalization: timeline.IngestionFinalizationMeta{
			Status:       string(lifecycle),
			FinalizedAt:  finalizedAt,
			AllowPartial: summary.AllowPartial,
		},
		UnattributedFrames:     summary.UnattributedFrames,
		HealthCauses:           cloneHealthCauses(summary.HealthCauses),
		HealthAcknowledgements: timeline.CloneHealthAcknowledgements(summary.HealthAcknowledgements),
	}
	meta.Sources = make([]timeline.IngestionSourceMeta, 0, len(summary.Sources))
	for _, source := range summary.Sources {
		meta.Sources = append(meta.Sources, timeline.IngestionSourceMeta{SourceEvidence: source.SourceEvidence})
	}
	meta.Scans = make([]timeline.IngestionScanMeta, 0, len(summary.Scans))
	populationEligibleScans := 0
	for _, scan := range summary.Scans {
		if scan.PopulationEligible {
			populationEligibleScans++
		}
		meta.Scans = append(meta.Scans, timeline.IngestionScanMeta{
			ScanRef: scan.ScanRef, ScanEvidence: scan.ScanEvidence.CloneUTC(),
			Coverage: string(scan.Coverage), PopulationEligible: scan.PopulationEligible,
		})
	}
	// The receiver's per-scan verdict is the only source of eligibility. Count
	// the verdicts persisted here instead of trusting the summary's own
	// aggregate counter, so the two cannot diverge.
	meta.PopulationEligibleScans = populationEligibleScans
	return meta
}

func cloneIngestionTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	clone := value.UTC()
	return &clone
}
