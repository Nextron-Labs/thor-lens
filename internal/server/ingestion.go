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

const liveProjectionRetryMessage = "THOR Lens could not prepare newly received records for analysis yet; it will retry automatically"

var (
	errIngestionSetupConflict = errors.New("case setup is busy")
	errIngestionCaseExists    = errors.New("ingestion case already exists")
	errIngestionSourceChanged = errors.New("received source changed before finalization")
	errIngestionImportFailed  = errors.New("received logs could not be imported")
)

type networkIngestionReceiver interface {
	Serve(context.Context) error
	Close() error
	Snapshot() ingest.Snapshot
	Finalize(context.Context, bool) error
}

type checkpointNetworkIngestionReceiver interface {
	CommittedCheckpoint() (ingest.Checkpoint, error)
}

// generationNetworkIngestionReceiver tells an idle projection tick that the
// committed checkpoint has not changed since it last read it.
type generationNetworkIngestionReceiver interface {
	CommittedGeneration() uint64
}

type mutableNetworkIngestionReceiver interface {
	PreviewScanRemoval(string) (ingest.ScanRemoval, error)
	RemoveScan(string) (ingest.ScanRemoval, error)
	RestoreScan(ingest.ScanRemoval) error
	DiscardRemovedScanSource(string) error
}

type batchMutableNetworkIngestionReceiver interface {
	mutableNetworkIngestionReceiver
	RemoveScansIfUnchanged([]ingest.ScanRemoval) ([]ingest.ScanRemoval, error)
	RestoreScans([]ingest.ScanRemoval) error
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
	mutationMu       sync.Mutex

	// Guarded by projectionMu: a tick last found the projection current with
	// checkpoint identity idleCheckpointID at receiver generation
	// idleGeneration. While both still hold, a tick does not read the
	// checkpoint again.
	idleGeneration   uint64
	idleCheckpointID string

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
	if _, ok := receiver.(checkpointNetworkIngestionReceiver); !ok {
		return nil, fmt.Errorf("network ingestion receiver does not support durable checkpoints")
	}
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
		projectionStatus: "waiting",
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
		s.projectionLoop(ctx)
	}()
}

func (s *ingestionService) projectionLoop(ctx context.Context) {
	ticker := time.NewTicker(liveProjectionPollInterval)
	defer ticker.Stop()
	var lastFailureLog time.Time
	for {
		if err := s.projectCommittedAndMaybeActivate(ctx); err != nil && ctx.Err() == nil {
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
	}
}

// projectCommittedAndMaybeActivate keeps receiver-case activation outside the
// projection critical section. This preserves the global admission lock order
// used by finalization and manual case lifecycle operations.
func (s *ingestionService) projectCommittedAndMaybeActivate(ctx context.Context) error {
	err := s.projectCommitted(ctx)
	if s.host != nil && ctx.Err() == nil {
		s.host.maybeActivateReceiverCase()
	}
	return err
}

func (s *ingestionService) projectCommitted(ctx context.Context) error {
	receiver, ok := s.receiver.(checkpointNetworkIngestionReceiver)
	if !ok {
		return nil
	}
	// Scan removal and pre-seal cleanup change the receiver checkpoint and
	// rebuild the projection under projectionMu. Read the checkpoint only
	// after taking it: a tick that waited behind a removal must not apply the
	// checkpoint from before it. CommittedCheckpoint takes no receiver lock.
	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()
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
		if s.checkpointUnchangedLocked(generation) {
			return nil
		}
	}
	checkpoint, err := receiver.CommittedCheckpoint()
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
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var next importer.LiveSnapshot
		applyErr := s.publishRecovering(func() error {
			var innerErr error
			next, innerErr = s.live.Apply(ctx, liveCheckpoint)
			return innerErr
		})
		if applyErr != nil {
			return applyErr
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
func (s *ingestionService) publishRecovering(update func() error) error {
	var updateErr error
	commitErr := s.publish(func() error {
		updateErr = update()
		if updateErr == nil {
			return nil
		}
		if recoveryErr := s.recoverProjectionAfterFailureLocked(); recoveryErr != nil {
			updateErr = errors.Join(updateErr, recoveryErr)
		}
		// The failed update may already have changed the Parquet glob, live state,
		// or metadata. Treat the attempt as a new visible generation even when
		// recovery itself could not finish; a later retry remains fail-closed.
		return nil
	})
	if commitErr != nil {
		if updateErr != nil {
			return errors.Join(updateErr, commitErr)
		}
		return commitErr
	}
	return updateErr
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
		s.projectionMu.Lock()
		if s.live != nil {
			_ = s.live.Close()
		}
		s.projectionMu.Unlock()
		s.closeErr = s.receiver.Close()
	})
	return s.closeErr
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
	// this publication to finish, rather than forming a lock cycle.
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

func (h *caseHost) handleIngestionState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, h.ingestionState())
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
			writeError(w, http.StatusConflict, "one or more THOR senders are still connected; wait for them to disconnect and retry")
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

func (h *caseHost) finalizeReceivedCase(ctx context.Context, request ingest.FinalizeRequest) error {
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if request.CaseName != h.cfg.IngestCase {
		return fmt.Errorf("%w: configured ingestion case does not match", errIngestionSetupConflict)
	}
	if h.hasActiveImport() {
		return fmt.Errorf("%w: wait for the browser import", errIngestionSetupConflict)
	}
	liveService := h.ingestion
	useLive := liveService != nil && liveService.hasLiveProjection(
		request.IngestionSummary.SessionID, request.CaseName,
	)

	caseDir, err := h.caseDirForName(request.CaseName)
	if err != nil {
		return fmt.Errorf("%w: invalid ingestion case name", errIngestionSetupConflict)
	}
	if info, err := os.Lstat(caseDir); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: a case with this name already exists", errIngestionCaseExists)
		}
		publishedMeta, loadErr := timeline.LoadCaseMeta(caseDir)
		sameSession := loadErr == nil && publishedMeta.Ingestion != nil &&
			publishedMeta.Ingestion.SessionID == request.IngestionSummary.SessionID
		if sameSession && (strings.EqualFold(publishedMeta.Ingestion.Lifecycle, string(ingest.LifecyclePublished)) ||
			strings.EqualFold(publishedMeta.Ingestion.Finalization.Status, string(ingest.LifecyclePublished))) {
			log.Info().Str("case", request.CaseName).Msg("Network-received case was already published for this ingestion session")
			return nil
		}
		if !useLive || !sameSession {
			return fmt.Errorf("%w: a case with this name already exists", errIngestionCaseExists)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("%w: destination case could not be inspected", errIngestionSetupConflict)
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
	if useLive {
		if err := liveService.finalizeLive(ctx, request); err != nil {
			log.Error().Err(err).Str("case", request.CaseName).Msg("Live network ingestion finalization failed")
			return errIngestionImportFailed
		}
		log.Info().Str("case", request.CaseName).Int("sources", len(paths)).Msg("Live network-received case sealed")
		return nil
	}

	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		return fmt.Errorf("%w: close the active case", errIngestionSetupConflict)
	}

	ingestionMeta := ingestionMetaFromSummary(request.IngestionSummary, h.cfg.IngestTLSCert != "")
	ingestionMeta.Lifecycle = string(ingest.LifecyclePublished)
	ingestionMeta.Finalization.Status = string(ingest.LifecyclePublished)
	_, err = importer.Run(importer.Config{
		LogPaths:    paths,
		CaseName:    request.CaseName,
		CaseDir:     caseDir,
		EventsDir:   filepath.Join(caseDir, "events"),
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
	}
	meta.Sources = make([]timeline.IngestionSourceMeta, 0, len(summary.Sources))
	for _, source := range summary.Sources {
		meta.Sources = append(meta.Sources, timeline.IngestionSourceMeta{
			Name: source.Name, Hostname: source.Hostname, ScanID: source.ScanID,
			Records: source.Records, Bytes: source.Bytes, Diagnostics: source.Diagnostics, Fallback: source.Fallback,
		})
	}
	meta.Scans = make([]timeline.IngestionScanMeta, 0, len(summary.Scans))
	populationEligibleScans := 0
	for _, scan := range summary.Scans {
		if scan.PopulationEligible {
			populationEligibleScans++
		}
		meta.Scans = append(meta.Scans, timeline.IngestionScanMeta{
			ScanRef: scan.ScanRef, Hostname: scan.Hostname, ScanID: scan.ScanID, Records: scan.Records,
			FirstReceivedAt:    cloneIngestionTime(scan.FirstReceivedAt),
			LastReceivedAt:     cloneIngestionTime(scan.LastReceivedAt),
			StartupObservedAt:  cloneIngestionTime(scan.StartupObservedAt),
			StartupTimeBasis:   scan.StartupTimeBasis,
			LastErrorMessage:   scan.LastErrorMessage,
			LastErrorAt:        cloneIngestionTime(scan.LastErrorAt),
			LastErrorTimeBasis: scan.LastErrorTimeBasis,
			Assessments:        cloneIngestionCounts(scan.Assessments), Messages: cloneIngestionCounts(scan.Messages),
			ReportedAssessments: cloneIngestionCounts(scan.ReportedAssessments),
			ReportedMessages:    cloneIngestionCounts(scan.ReportedMessages),
			FinishObserved:      scan.FinishObserved, CompletionMarkerCount: scan.CompletionMarkerCount,
			FinishObservedAt: cloneIngestionTime(scan.FinishObservedAt),
			FinishEndTime:    cloneIngestionTime(scan.FinishEndTime), PostFinishRecords: scan.PostFinishRecords,
			ConflictingFinish: scan.ConflictingFinish, Coverage: string(scan.Coverage),
			PopulationEligible: scan.PopulationEligible,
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

func cloneIngestionCounts(value map[string]int64) map[string]int64 {
	if value == nil {
		return nil
	}
	clone := make(map[string]int64, len(value))
	for key, count := range value {
		clone[key] = count
	}
	return clone
}
