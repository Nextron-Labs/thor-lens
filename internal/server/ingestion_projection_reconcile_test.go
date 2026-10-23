package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const projectionReconcileCase = "reconcile-live"

// projectionReconcileStack is one receiver process for a live case: a case
// host, the durable receiver and its live projection service, wired as serve
// wires them. wrap may interpose on the receiver the service sees.
type projectionReconcileStack struct {
	host     *caseHost
	receiver *ingest.Receiver
	service  *ingestionService
	stop     func()
}

func openProjectionReconcileStack(
	t *testing.T,
	casesDir string,
	wrap func(*ingest.Receiver) networkIngestionReceiver,
) *projectionReconcileStack {
	t.Helper()
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: projectionReconcileCase, IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: projectionReconcileCase, ListenAddress: "127.0.0.1:0",
		Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	var serviceReceiver networkIngestionReceiver = receiver
	if wrap != nil {
		serviceReceiver = wrap(receiver)
	}
	service, err := newIngestionService(host, serviceReceiver, projectionReconcileCase, receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		t.Fatal(err)
	}
	host.ingestion = service
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	stack := &projectionReconcileStack{host: host, receiver: receiver, service: service}
	stack.stop = sync.OnceFunc(func() {
		cancel()
		host.Close()
		select {
		case <-serveDone:
		case <-time.After(3 * time.Second):
			t.Error("receiver did not stop")
		}
	})
	t.Cleanup(stack.stop)
	return stack
}

// receiveAndProjectTwoScans receives a completed scan that a test removes and
// a two-record scan that it keeps, projects both, and returns the reference of
// the scan to remove.
func (s *projectionReconcileStack) receiveAndProjectTwoScans(t *testing.T) string {
	t.Helper()
	address := s.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("RUNE", "scan-removed"))
	sendReceivedScanTestRecords(t, address, []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "COLOSSUS", "scan-kept", "THOR startup", `{}`),
		receivedScanTestRecord("THOR assessment", "Warning", "Files", "COLOSSUS", "scan-kept", "Kept finding", `{}`),
	})
	s.waitForCommittedRecords(t, 7)
	if err := s.service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project received scans: %v", err)
	}
	if sources := s.projectedSources(); len(sources) != 2 {
		t.Fatalf("projected sources before removal = %v", sources)
	}
	for _, scan := range s.receiver.Snapshot().Scans {
		if scan.ScanID == "scan-removed" {
			return scan.ScanRef
		}
	}
	t.Fatal("received scan to remove has no scan_ref")
	return ""
}

func (s *projectionReconcileStack) waitForCommittedRecords(t *testing.T, records int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		snapshot := s.receiver.Snapshot()
		checkpoint, err := s.receiver.CommittedCheckpoint()
		if err == nil && snapshot.ActiveConnections == 0 && checkpoint.Summary.Records == records {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not commit %d records: %#v", records, snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// projectedSources lists the receiver sources the live projection holds.
func (s *projectionReconcileStack) projectedSources() []string {
	s.service.projectionMu.Lock()
	defer s.service.projectionMu.Unlock()
	var names []string
	for _, source := range s.service.live.Snapshot().Sources {
		names = append(names, source.Name)
	}
	sort.Strings(names)
	return names
}

// requireOnlyKeptScanProjected checks the public projection state after the
// removed scan is gone: status, record count and the projected sources.
func (s *projectionReconcileStack) requireOnlyKeptScanProjected(t *testing.T, records int64) {
	t.Helper()
	session := s.service.state().Session
	if session == nil {
		t.Fatal("ingestion state has no session")
	}
	sources := s.projectedSources()
	if session.ProjectionStatus != "current" || session.ProjectionError != "" ||
		session.MaterializedRecords != records || len(sources) != 1 {
		t.Fatalf("projection status=%q error=%q records=%d sources=%v, want current with %d records of the kept scan only",
			session.ProjectionStatus, session.ProjectionError, session.MaterializedRecords, sources, records)
	}
}

// gatedCheckpointReceiver runs gate once, right after the next committed
// checkpoint read and before the caller can act on that checkpoint.
type gatedCheckpointReceiver struct {
	*ingest.Receiver
	mu   sync.Mutex
	gate func()
}

func (r *gatedCheckpointReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	checkpoint, err := r.Receiver.CommittedCheckpoint()
	r.mu.Lock()
	gate := r.gate
	r.gate = nil
	r.mu.Unlock()
	if gate != nil {
		gate()
	}
	return checkpoint, err
}

func (r *gatedCheckpointReceiver) setGate(gate func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gate = gate
}

// A projection tick that reads the receiver checkpoint and then waits for
// projectionMu while a scan removal holds it must not apply the checkpoint
// from before the removal.
func TestProjectionTickWaitingBehindScanRemovalAppliesCurrentCheckpoint(t *testing.T) {
	for _, discardFails := range []bool{false, true} {
		name := "spool-discarded"
		if discardFails {
			name = "spool-discard-fails"
		}
		t.Run(name, func(t *testing.T) {
			if discardFails && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("directory permissions cannot make spool deletion fail here")
			}
			casesDir := filepath.Join(t.TempDir(), "cases")
			var gated *gatedCheckpointReceiver
			stack := openProjectionReconcileStack(t, casesDir, func(receiver *ingest.Receiver) networkIngestionReceiver {
				gated = &gatedCheckpointReceiver{Receiver: receiver}
				return gated
			})
			ctx := context.Background()
			removedRef := stack.receiveAndProjectTwoScans(t)
			preview, err := stack.service.previewScanRemoval(ctx, removedRef, true)
			if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
				t.Fatalf("removal preview = %#v, %v", preview, err)
			}
			if discardFails {
				// The removal succeeds but cannot delete the retained spool
				// (permissions, a virus scanner); it only returns a warning.
				sources := filepath.Join(casesDir, ".incoming", projectionReconcileCase, "sources")
				if err := os.Chmod(sources, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(sources, 0o700) })
			}
			remove := func() {
				t.Helper()
				_, warning, err := stack.service.removeScan(ctx, removedRef, preview.ConfirmationToken)
				if err != nil {
					t.Fatalf("remove scan: %v", err)
				}
				if (warning != "") != discardFails {
					t.Fatalf("removal warning = %q, spool discard should fail: %v", warning, discardFails)
				}
			}

			read := make(chan struct{})
			release := make(chan struct{})
			releaseTick := sync.OnceFunc(func() { close(release) })
			defer releaseTick()
			gated.setGate(func() {
				close(read)
				<-release
			})
			tickDone := make(chan error, 1)
			go func() { tickDone <- stack.service.projectCommitted(ctx) }()
			<-read

			// The tick has read the receiver checkpoint. The removal can
			// complete before the tick applies it only while the tick does not
			// hold projectionMu.
			var tickErr error
			if stack.service.projectionMu.TryLock() {
				stack.service.projectionMu.Unlock()
				remove()
				releaseTick()
				tickErr = <-tickDone
			} else {
				releaseTick()
				tickErr = <-tickDone
				remove()
			}
			if tickErr != nil {
				t.Fatalf("projection tick that waited behind the removal failed: %v", tickErr)
			}
			if records := stack.receiver.Snapshot().Records; records != 2 {
				t.Fatalf("receiver records after removal = %d, want 2", records)
			}
			stack.requireOnlyKeptScanProjected(t, 2)
			if err := stack.service.projectCommitted(ctx); err != nil {
				t.Fatalf("next projection tick: %v", err)
			}
			stack.requireOnlyKeptScanProjected(t, 2)
		})
	}
}

var errSimulatedCrash = errors.New("simulated process crash")

// interruptedScanRemovalReceiver interposes on a scan removal after a removal
// preview (afterPreview, once), after the receiver tombstone is durable
// (afterRemove) and before a rollback (beforeRestore). A committedCheckpoint
// set by then replaces the next committed checkpoint read. The single and the
// batch receiver calls are interposed alike, so a test can drive either
// removal path.
type interruptedScanRemovalReceiver struct {
	*ingest.Receiver
	afterPreview        func()
	afterRemove         func()
	beforeRestore       func()
	committedCheckpoint func() (ingest.Checkpoint, error)
}

func (r *interruptedScanRemovalReceiver) PreviewScanRemoval(scanRef string) (ingest.ScanRemoval, error) {
	removal, err := r.Receiver.PreviewScanRemoval(scanRef)
	if after := r.afterPreview; after != nil {
		r.afterPreview = nil
		after()
	}
	return removal, err
}

func (r *interruptedScanRemovalReceiver) RemoveScan(scanRef string) (ingest.ScanRemoval, error) {
	removal, err := r.Receiver.RemoveScan(scanRef)
	if err == nil && r.afterRemove != nil {
		r.afterRemove()
	}
	return removal, err
}

func (r *interruptedScanRemovalReceiver) RemoveScansIfUnchanged(expected []ingest.ScanRemoval) ([]ingest.ScanRemoval, error) {
	removed, err := r.Receiver.RemoveScansIfUnchanged(expected)
	if err == nil && r.afterRemove != nil {
		r.afterRemove()
	}
	return removed, err
}

func (r *interruptedScanRemovalReceiver) RestoreScan(removal ingest.ScanRemoval) error {
	if r.beforeRestore != nil {
		r.beforeRestore()
	}
	return r.Receiver.RestoreScan(removal)
}

func (r *interruptedScanRemovalReceiver) RestoreScans(removals []ingest.ScanRemoval) error {
	if r.beforeRestore != nil {
		r.beforeRestore()
	}
	return r.Receiver.RestoreScans(removals)
}

func (r *interruptedScanRemovalReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	if read := r.committedCheckpoint; read != nil {
		r.committedCheckpoint = nil
		return read()
	}
	return r.Receiver.CommittedCheckpoint()
}

// The process dies after the removal tombstone is durable and before the
// rebuilt projection is published. The next process must finish the removal
// instead of failing every projection and the seal.
func TestInterruptedScanRemovalIsReconciledAfterRestart(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	ctx := context.Background()
	first := openProjectionReconcileStack(t, casesDir, func(receiver *ingest.Receiver) networkIngestionReceiver {
		return &interruptedScanRemovalReceiver{
			Receiver:    receiver,
			afterRemove: func() { panic(errSimulatedCrash) },
		}
	})
	removedRef := first.receiveAndProjectTwoScans(t)
	preview, err := first.service.previewScanRemoval(ctx, removedRef, true)
	if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
		t.Fatalf("removal preview = %#v, %v", preview, err)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered != nil && recovered != errSimulatedCrash {
				panic(recovered)
			}
		}()
		_, _, _ = first.service.removeScan(ctx, removedRef, preview.ConfirmationToken)
		t.Fatal("scan removal did not reach the simulated crash")
	}()
	if scans := first.receiver.Snapshot().Scans; len(scans) != 1 || scans[0].ScanID != "scan-kept" {
		t.Fatalf("receiver scans after the durable tombstone = %#v", scans)
	}
	if sources := first.projectedSources(); len(sources) != 2 {
		t.Fatalf("projection before restart = %v, want the unrebuilt projection", sources)
	}
	first.stop()

	second := openProjectionReconcileStack(t, casesDir, nil)
	caseDir := filepath.Join(casesDir, projectionReconcileCase)
	if err := second.host.activateCase(caseDir); err != nil {
		t.Fatalf("activate live case: %v", err)
	}
	if err := second.service.projectCommitted(ctx); err != nil {
		t.Fatalf("first projection after restart: %v", err)
	}
	second.requireOnlyKeptScanProjected(t, 2)
	second.host.runtimeMu.RLock()
	active := second.host.runtime
	second.host.runtimeMu.RUnlock()
	events, err := active.query.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatal(err)
	}
	if events.Total != 2 {
		t.Fatalf("queryable events after restart = %d, want the 2 kept records", events.Total)
	}
	for _, event := range events.Events {
		if event.ScanID == "scan-removed" {
			t.Fatalf("removed scan event remains queryable: %#v", event)
		}
	}

	sendReceivedScanTestRecords(t, second.receiver.Snapshot().ListenAddress, []string{
		receivedScanTestRecord("THOR assessment", "Alert", "Files", "COLOSSUS", "scan-kept", "Finding after restart", `{}`),
	})
	second.waitForCommittedRecords(t, 3)
	if err := second.service.projectCommitted(ctx); err != nil {
		t.Fatalf("project record received after restart: %v", err)
	}
	second.requireOnlyKeptScanProjected(t, 3)

	if err := second.service.cleanupAndFinalize(ctx, true, nil); err != nil {
		t.Fatalf("seal after restart: %v", err)
	}
	if lifecycle := second.receiver.Snapshot().Lifecycle; lifecycle != ingest.LifecyclePublished {
		t.Fatalf("receiver lifecycle after seal = %s", lifecycle)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != string(ingest.LifecyclePublished) ||
		meta.SourceRecords != 3 || len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].ScanID != "scan-kept" {
		t.Fatalf("sealed case metadata = records %d, ingestion %#v", meta.SourceRecords, meta.Ingestion)
	}
}

// The rebuild of a removal fails and the receiver refuses the rollback because
// the removed scan's sender retried meanwhile. The tombstone stays durable, so
// the next projection tick must finish the removal.
func TestScanRemovalWithFailedRollbackIsReconciledByNextProjection(t *testing.T) {
	for _, path := range scanRemovalPaths {
		t.Run(path.name, func(t *testing.T) {
			casesDir := filepath.Join(t.TempDir(), "cases")
			ctx := context.Background()
			var interrupted *interruptedScanRemovalReceiver
			stack := openProjectionReconcileStack(t, casesDir, func(receiver *ingest.Receiver) networkIngestionReceiver {
				interrupted = &interruptedScanRemovalReceiver{Receiver: receiver}
				return interrupted
			})
			removedRef := stack.receiveAndProjectTwoScans(t)
			preview, err := stack.service.previewScanRemoval(ctx, removedRef, true)
			if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
				t.Fatalf("removal preview = %#v, %v", preview, err)
			}

			// The removal's time budget ends before the rebuild starts.
			removalCtx, endRemoval := context.WithCancel(ctx)
			defer endRemoval()
			interrupted.afterRemove = endRemoval
			interrupted.beforeRestore = func() {
				accepted := stack.receiver.Snapshot().ConnectionsAccepted
				sendReceivedScanTestRecords(t, stack.receiver.Snapshot().ListenAddress,
					receivedCompleteScanTestRecords("RUNE", "scan-removed")[:1])
				deadline := time.Now().Add(5 * time.Second)
				for {
					snapshot := stack.receiver.Snapshot()
					if snapshot.ConnectionsAccepted > accepted && snapshot.ActiveConnections == 0 {
						return
					}
					if time.Now().After(deadline) {
						t.Errorf("retried sender was not handled: %#v", snapshot)
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			_, err = path.remove(removalCtx, stack.service, removedRef, preview.ConfirmationToken)
			if !errors.Is(err, context.Canceled) || !errors.Is(err, ingest.ErrScanRemovalConflict) {
				t.Fatalf("interrupted removal error = %v, want a canceled rebuild and a refused rollback", err)
			}
			if scans := stack.receiver.Snapshot().Scans; len(scans) != 1 || scans[0].ScanID != "scan-kept" {
				t.Fatalf("receiver scans after the refused rollback = %#v", scans)
			}
			if sources := stack.projectedSources(); len(sources) != 2 {
				t.Fatalf("projection after the failed removal = %v, want the unrebuilt projection", sources)
			}

			if err := stack.service.projectCommitted(ctx); err != nil {
				t.Fatalf("next projection tick: %v", err)
			}
			stack.requireOnlyKeptScanProjected(t, 2)
		})
	}
}
