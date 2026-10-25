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
	second.service.startProjection(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		second.service.statusMu.RLock()
		projected := second.service.liveSnapshot.ProjectedRecords
		second.service.statusMu.RUnlock()
		if projected == 10 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("3 s after the restart the case holds %d records, want 10", projected)
		}
		time.Sleep(10 * time.Millisecond)
	}
	requireLiveCaseHoldsCommittedRecords(t, second.receiver, second.service.caseDir)
}
