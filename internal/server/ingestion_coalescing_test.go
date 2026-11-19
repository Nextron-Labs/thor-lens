package server

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// liveCaseParquetFiles counts the Parquet files of a live case.
func liveCaseParquetFiles(t *testing.T, caseDir string) int {
	t.Helper()
	files := 0
	if err := filepath.WalkDir(filepath.Join(caseDir, "events"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".parquet") {
			files++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// requireLiveCaseHoldsCommittedRecords checks that the case on disk holds
// every record the receiver committed, and returns its metadata.
func requireLiveCaseHoldsCommittedRecords(t *testing.T, receiver *ingest.Receiver, caseDir string) *timeline.CaseMeta {
	t.Helper()
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatal(err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil || meta.Ingestion.MaterializedRecords != checkpoint.Summary.Records {
		t.Fatalf("case holds %#v, want the %d committed records", meta.Ingestion, checkpoint.Summary.Records)
	}
	return meta
}

// A trickle of small batches, one at every commit of the receiver, becomes
// a few projection steps, each writing one Parquet file for the one month
// its records have, instead of one step per tick. Stopping the service
// leaves none of the records unprojected.
func TestLiveProjectionCoalescesATrickleOfSmallBatches(t *testing.T) {
	const sends = 24
	stack := openIdleTickStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stack.service.startProjection(ctx)
	started := time.Now()
	for send := range sends {
		stack.receiveScans(t, send, 1)
	}
	elapsed := time.Since(started)
	// Let a tick find the last batch before the service stops.
	time.Sleep(2 * liveProjectionPollInterval)
	if err := stack.service.Close(); err != nil {
		t.Fatal(err)
	}

	meta, err := timeline.LoadCaseMeta(stack.service.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Ingestion == nil {
		t.Fatal("live case has no ingestion metadata")
	}
	if steps := meta.Ingestion.DataRevision; steps > 3 {
		t.Fatalf("%d small batches over %s made %d projection steps, want at most 3", sends, elapsed.Round(time.Millisecond), steps)
	}
	if files := liveCaseParquetFiles(t, stack.service.caseDir); files > 3 {
		t.Fatalf("%d small batches left %d Parquet files, want at most 3", sends, files)
	}
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, stack.service.caseDir)
}

// A seal projects every committed record before it publishes the case,
// including those received after the last projection step.
func TestSealProjectsEveryCommittedRecordFirst(t *testing.T) {
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	address := stack.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	stack.waitForCommittedRecords(t, 5)
	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("HOST-B", "scan-b"))
	stack.waitForCommittedRecords(t, 10)

	if err := stack.service.cleanupAndFinalize(context.Background(), true, nil); err != nil {
		t.Fatalf("seal: %v", err)
	}
	meta := requireLiveCaseHoldsCommittedRecords(t, stack.receiver, stack.service.caseDir)
	if meta.Ingestion.Lifecycle != string(ingest.LifecyclePublished) || meta.Ingestion.MaterializedRecords != 10 {
		t.Fatalf("sealed case = %#v, want 10 published records", meta.Ingestion)
	}
}

// A scan removal confirmation counts the scan's events in the case. A record
// of the scan that the receiver committed before the preview but that was
// not projected yet must not change them when the projection catches up.
func TestScanRemovalPreviewCountsEveryCommittedRecordOfTheScan(t *testing.T) {
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	address := stack.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, []string{
		receivedScanTestRecord("THOR message", "Info", "Startup", "RUNE", "scan-removed", "THOR startup", `{}`),
		receivedScanTestRecord("THOR assessment", "Warning", "Files", "RUNE", "scan-removed", "First finding", `{}`),
	})
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("COLOSSUS", "scan-kept"))
	stack.waitForCommittedRecords(t, 7)
	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	sendReceivedScanTestRecords(t, address, []string{
		receivedScanTestRecord("THOR assessment", "Alert", "Files", "RUNE", "scan-removed", "Second finding", `{}`),
	})
	stack.waitForCommittedRecords(t, 8)
	var scanRef string
	for _, scan := range stack.receiver.Snapshot().Scans {
		if scan.ScanID == "scan-removed" {
			scanRef = scan.ScanRef
		}
	}

	preview, err := stack.service.previewScanRemoval(context.Background(), scanRef, true)
	if err != nil || !preview.Removable || preview.ConfirmationToken == "" {
		t.Fatalf("preview = %#v, %v", preview, err)
	}
	// The projection catches up before the analyst confirms.
	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := stack.service.removeScan(context.Background(), scanRef, preview.ConfirmationToken); err != nil {
		t.Fatalf("remove the previewed scan: %v", err)
	}
	stack.requireOnlyKeptScanProjected(t, 5)
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, stack.service.caseDir)
}

// The receiver's spools are the durable copy of what it committed: records
// that were committed but not projected when the process stopped are
// projected by the first tick after the next start.
func TestRecordsCommittedButNotProjectedBeforeACrashAreProjectedAtTheNextStart(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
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
	stopReceiver := sync.OnceFunc(func() { _ = receiver.Close() })
	t.Cleanup(stopReceiver)
	service, err := newIngestionService(host, receiver, projectionReconcileCase, receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		t.Fatal(err)
	}
	host.ingestion = service
	serveContext, stopServe := context.WithCancel(context.Background())
	go func() { _ = receiver.Serve(serveContext) }()
	first := &projectionReconcileStack{host: host, receiver: receiver, service: service}
	address := receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	first.waitForCommittedRecords(t, 5)
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("HOST-B", "scan-b"))
	first.waitForCommittedRecords(t, 10)
	// The process stops without closing the service: the receiver session
	// lock is released, nothing else runs.
	stopServe()
	stopReceiver()
	if meta, err := timeline.LoadCaseMeta(service.caseDir); err != nil || meta.Ingestion.MaterializedRecords != 5 {
		t.Fatalf("case before the restart = %#v, %v; want the 5 records projected before the crash", meta, err)
	}

	second := openProjectionReconcileStack(t, casesDir, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	second.service.startProjection(ctx)
	deadline := started.Add(testWaitTimeout)
	for {
		second.service.statusMu.RLock()
		projected := second.service.liveSnapshot.ProjectedRecords
		second.service.statusMu.RUnlock()
		if projected == 10 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s after the restart the case holds %d records, want 10", testWaitTimeout, projected)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A tick that held the records back as a small backlog would project
	// them liveProjectionBacklogDelay later at the earliest.
	if elapsed := time.Since(started); elapsed >= liveProjectionBacklogDelay {
		t.Fatalf("the records were projected %s after the restart, want the first tick to project them before %s",
			elapsed.Round(time.Millisecond), liveProjectionBacklogDelay)
	}
	requireLiveCaseHoldsCommittedRecords(t, second.receiver, second.service.caseDir)
}

// coalescingTicks runs projection ticks of stack at offsets from one start
// time and returns the materialized records after each.
func coalescingTicks(t *testing.T, stack *idleTickStack) func(time.Duration) int64 {
	start := time.Now()
	return func(at time.Duration) int64 {
		t.Helper()
		if err := stack.service.projectDueAndMaybeActivate(context.Background(), start.Add(at)); err != nil {
			t.Fatalf("projection tick at %s: %v", at, err)
		}
		return stack.service.state().Session.MaterializedRecords
	}
}

// waitForCommittedRecords waits until the receiver of stack has committed
// records and no sender is connected.
func (s *idleTickStack) waitForCommittedRecords(t *testing.T, records int64) {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for {
		checkpoint, err := s.receiver.CommittedCheckpoint()
		if err == nil && checkpoint.Summary.Records == records && s.receiver.Snapshot().ActiveConnections == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not commit %d records: %v", records, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A tick projects the first batch of a case at once and then leaves small
// backlogs until liveProjectionBacklogDelay after the tick that first left
// them. While nothing new is committed, it does not read the checkpoint.
func TestProjectionTickHoldsASmallBacklogUntilItIsDue(t *testing.T) {
	stack := openIdleTickStack(t)
	tick := coalescingTicks(t, stack)
	stack.receiveScans(t, 0, 1)
	if records := tick(0); records != 1 {
		t.Fatalf("first batch: materialized records = %d, want 1 at once", records)
	}

	stack.receiveScans(t, 1, 1)
	left := liveProjectionPollInterval
	if records := tick(left); records != 1 {
		t.Fatalf("a tick projected a small backlog at once: materialized records = %d, want 1", records)
	}
	reads := stack.counter.reads.Load()
	if records := tick(left + liveProjectionBacklogDelay - time.Millisecond); records != 1 {
		t.Fatalf("a tick projected a small backlog before its delay: materialized records = %d, want 1", records)
	}
	if reads := stack.counter.reads.Load() - reads; reads != 0 {
		t.Errorf("a tick holding back an unchanged backlog read the checkpoint %d times, want 0", reads)
	}
	stack.receiveScans(t, 2, 1)
	if records := tick(left + time.Second); records != 1 {
		t.Fatalf("after a further commit: materialized records = %d, want 1", records)
	}
	if records := tick(left + liveProjectionBacklogDelay); records != 3 {
		t.Fatalf("at the delay: materialized records = %d, want 3", records)
	}

	// The next backlog waits a whole delay from the tick that leaves it.
	stack.receiveScans(t, 3, 1)
	left += liveProjectionBacklogDelay + liveProjectionPollInterval
	if records := tick(left); records != 3 {
		t.Fatalf("the next small backlog was projected at once: materialized records = %d, want 3", records)
	}
	if records := tick(left + liveProjectionBacklogDelay); records != 4 {
		t.Fatalf("the next backlog at its delay: materialized records = %d, want 4", records)
	}
}

// A backlog of liveProjectionBacklogBytes is projected at once.
func TestProjectionTickProjectsABacklogOfTheSizeLimitAtOnce(t *testing.T) {
	stack := openIdleTickStack(t)
	tick := coalescingTicks(t, stack)
	stack.receiveScans(t, 0, 1)
	if records := tick(0); records != 1 {
		t.Fatalf("first batch: materialized records = %d, want 1", records)
	}
	large := func(count int) []string {
		records := make([]string, count)
		for index := range records {
			records[index] = receivedScanTestRecord("THOR assessment", "Warning", "Files", "HOST-LARGE", "scan-large",
				strings.Repeat("x", liveProjectionBacklogBytes/8), `{}`)
		}
		return records
	}
	address := stack.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, large(7))
	stack.waitForCommittedRecords(t, 8)
	if records := tick(liveProjectionPollInterval); records != 1 {
		t.Fatalf("a tick projected 7/8 of the size limit at once: materialized records = %d, want 1", records)
	}
	sendReceivedScanTestRecords(t, address, large(1))
	stack.waitForCommittedRecords(t, 9)
	if records := tick(2 * liveProjectionPollInterval); records != 9 {
		t.Fatalf("a tick left a backlog of the size limit: materialized records = %d, want 9", records)
	}
}

// While the projection retries a failure, a tick projects at once.
func TestProjectionTickRetriesAFailureAtOnce(t *testing.T) {
	stack := openIdleTickStack(t)
	tick := coalescingTicks(t, stack)
	stack.receiveScans(t, 0, 1)
	tick(0)
	stack.receiveScans(t, 1, 1)
	if records := tick(liveProjectionPollInterval); records != 1 {
		t.Fatalf("materialized records = %d, want the small backlog held back", records)
	}
	stack.service.setProjectionFailure()
	if records := tick(2 * liveProjectionPollInterval); records != 2 {
		t.Fatalf("a tick retrying a failure held the backlog back: materialized records = %d, want 2", records)
	}
}

// Close projects the records that the loop held back.
func TestCloseProjectsTheRecordsTheLoopHeldBack(t *testing.T) {
	stack := openIdleTickStack(t)
	tick := coalescingTicks(t, stack)
	stack.receiveScans(t, 0, 1)
	tick(0)
	stack.receiveScans(t, 1, 2)
	if records := tick(liveProjectionPollInterval); records != 1 {
		t.Fatalf("materialized records = %d, want the small backlog held back", records)
	}
	if err := stack.service.Close(); err != nil {
		t.Fatal(err)
	}
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, stack.service.caseDir)
}

// A case that receives a trickle for hours collects a batch every few
// seconds, and every query opens the files of every batch. The projection
// loop compacts the open case once it has enough batches more than a
// compaction leaves, and then waits before it compacts again.
func TestProjectionTickCompactsAnOpenCaseThatCollectedManyBatches(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.service.compactionBatches = 3
	tick := coalescingTicks(t, stack)
	caseDir := stack.service.caseDir

	// trickle receives one scan and projects it as a batch of its own.
	at := time.Duration(0)
	scans := 0
	trickle := func() {
		t.Helper()
		stack.receiveScans(t, scans, 1)
		scans++
		stack.waitForCommittedRecords(t, int64(scans))
		at += liveProjectionBacklogDelay + liveProjectionPollInterval
		tick(at - liveProjectionBacklogDelay)
		if records := tick(at); records != int64(scans) {
			t.Fatalf("after scan %d: materialized records = %d", scans, records)
		}
	}

	// The first batch is the one a compaction leaves; three more are not yet
	// "enough more".
	trickle()
	trickle()
	trickle()
	if files := liveCaseParquetFiles(t, caseDir); files != 3 {
		t.Fatalf("three batches wrote %d Parquet files, want 3", files)
	}
	if excess := stack.service.live.ExcessBatches(); excess != 2 {
		t.Fatalf("ExcessBatches() = %d, want 2", excess)
	}

	// The fourth batch is the third beyond: the tick that projects it
	// compacts the case into one batch, with every record still in it.
	trickle()
	if files := liveCaseParquetFiles(t, caseDir); files != 1 {
		t.Fatalf("after the compaction the case has %d Parquet files, want 1", files)
	}
	if excess := stack.service.live.ExcessBatches(); excess != 0 {
		t.Fatalf("ExcessBatches() after the compaction = %d, want 0", excess)
	}
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, caseDir)

	// The next compaction waits liveCompactionMinInterval, however many
	// batches arrive meanwhile.
	compactedAt := at
	for at+liveProjectionBacklogDelay+liveProjectionPollInterval < compactedAt+liveCompactionMinInterval {
		trickle()
	}
	if files := liveCaseParquetFiles(t, caseDir); files < 5 {
		t.Fatalf("before the interval has passed the case has %d Parquet files, want the batches received since", files)
	}
	// The first tick at or after the interval compacts again.
	for at < compactedAt+liveCompactionMinInterval {
		trickle()
	}
	if files := liveCaseParquetFiles(t, caseDir); files != 1 {
		t.Fatalf("after the interval the case has %d Parquet files, want 1", files)
	}
	meta := requireLiveCaseHoldsCommittedRecords(t, stack.receiver, caseDir)
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != string(ingest.LifecycleOpen) {
		t.Fatalf("a compaction changed the lifecycle of the open case: %+v", meta.Ingestion)
	}
}

// A seal, a removal preview and Close project without a tick time and do not
// start a compaction of their own; the seal compacts in its own step.
func TestForcedProjectionDoesNotCompactTheOpenCase(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.service.compactionBatches = 1
	tick := coalescingTicks(t, stack)
	stack.receiveScans(t, 0, 1)
	stack.waitForCommittedRecords(t, 1)
	tick(0)
	for scan := 1; scan <= 3; scan++ {
		stack.receiveScans(t, scan, 1)
		stack.waitForCommittedRecords(t, int64(scan+1))
		if err := stack.service.projectCommitted(context.Background()); err != nil {
			t.Fatalf("projectCommitted() error = %v", err)
		}
	}
	if files := liveCaseParquetFiles(t, stack.service.caseDir); files != 4 {
		t.Fatalf("four forced projections left %d Parquet files, want 4", files)
	}
}
