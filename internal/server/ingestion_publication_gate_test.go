package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// stageWait bounds how long a test waits for the projection to stage a
// batch. Staging the few records these tests send takes milliseconds.
const stageWait = 5 * time.Second

// parquetFilesUnder counts the Parquet files below root, wherever they are:
// published under events/ or staged elsewhere in the case directory.
func parquetFilesUnder(t *testing.T, root string) int {
	t.Helper()
	files := 0
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".parquet") {
			files++
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// waitForStagedParquet reports whether the case directory came to hold more
// Parquet files than the published ones within stageWait.
func waitForStagedParquet(t *testing.T, caseDir string) bool {
	t.Helper()
	deadline := time.Now().Add(stageWait)
	for time.Now().Before(deadline) {
		if parquetFilesUnder(t, caseDir) > liveCaseParquetFiles(t, caseDir) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// openActiveReceiverStack is a receiver-only service whose first scan is
// projected and whose case is active, as the analyst queries it.
func openActiveReceiverStack(t *testing.T) (*idleTickStack, *caseRuntime) {
	t.Helper()
	stack := openIdleTickStack(t)
	stack.receiveScans(t, 0, 1)
	if err := stack.service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatal(err)
	}
	stack.host.runtimeMu.RLock()
	runtime := stack.host.runtime
	stack.host.runtimeMu.RUnlock()
	if runtime == nil || !sameCaseDirectory(runtime.caseDir, stack.service.caseDir) {
		t.Fatal("the receiver case was not activated")
	}
	return stack, runtime
}

// A query lease is a read lock on the exclusive gate that live publication
// takes. While a query holds one, the projection normalizes, encodes, writes,
// syncs and hashes the next batch, and waits only to publish it.
func TestLiveBatchIsStagedWhileAQueryHoldsItsLease(t *testing.T) {
	stack, runtime := openActiveReceiverStack(t)
	caseDir := stack.service.caseDir
	published := liveCaseParquetFiles(t, caseDir)
	lease, err := runtime.query.AcquireQueryGeneration(0)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	stack.receiveScans(t, 1, 1)

	done := make(chan error, 1)
	go func() { done <- stack.service.projectCommitted(context.Background()) }()
	if !waitForStagedParquet(t, caseDir) {
		lease.Release()
		<-done
		t.Fatalf("the projection staged no batch within %s while a query held its lease: it prepares the batch inside the exclusive query gate", stageWait)
	}
	select {
	case err := <-done:
		t.Fatalf("the projection returned (%v) while a query held its lease", err)
	default:
	}
	if files := liveCaseParquetFiles(t, caseDir); files != published {
		t.Fatalf("the case published %d Parquet files while a query held its lease, want %d", files, published)
	}

	lease.Release()
	if err := <-done; err != nil {
		t.Fatalf("project the staged batch: %v", err)
	}
	if files := liveCaseParquetFiles(t, caseDir); files <= published {
		t.Fatalf("the case has %d Parquet files after the publication, want more than %d", files, published)
	}
	if files, publishedFiles := parquetFilesUnder(t, caseDir), liveCaseParquetFiles(t, caseDir); files != publishedFiles {
		t.Fatalf("%d staged Parquet files remain after the publication", files-publishedFiles)
	}
	if session := stack.service.state().Session; session == nil || session.MaterializedRecords != 2 {
		t.Fatalf("projection after the publication = %#v, want 2 records", session)
	}
}

// Closing the service cancels a projection whose batch is staged but not
// published: the staged batch is discarded, the case and its query
// generation stay as they were, and the next projection publishes it again.
func TestCancelledProjectionDiscardsItsStagedBatch(t *testing.T) {
	stack, runtime := openActiveReceiverStack(t)
	caseDir := stack.service.caseDir
	published := liveCaseParquetFiles(t, caseDir)
	lease, err := runtime.query.AcquireQueryGeneration(0)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	generation := lease.Generation()
	stack.receiveScans(t, 1, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- stack.service.projectCommitted(ctx) }()
	if !waitForStagedParquet(t, caseDir) {
		lease.Release()
		<-done
		t.Fatalf("the projection staged no batch within %s while a query held its lease: it prepares the batch inside the exclusive query gate", stageWait)
	}
	cancel()
	lease.Release()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled projection = %v, want context.Canceled", err)
	}
	if files := parquetFilesUnder(t, caseDir); files != published {
		t.Fatalf("the case directory holds %d Parquet files after the cancelled publication, want the %d published before", files, published)
	}
	if current := runtime.query.CurrentQueryGeneration(); current != generation {
		t.Fatalf("query generation = %d after the cancelled publication, want %d", current, generation)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.Ingestion == nil || meta.Ingestion.MaterializedRecords != 1 {
		t.Fatalf("case metadata after the cancelled publication = %#v, %v; want 1 record", meta, err)
	}

	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project after the cancelled publication: %v", err)
	}
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, caseDir)
}

// failingCheckpointReceiver fails every committed-checkpoint read while fail
// is set, and counts the reads.
type failingCheckpointReceiver struct {
	*ingest.Receiver
	fail  atomic.Bool
	reads atomic.Int64
}

func (r *failingCheckpointReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	r.reads.Add(1)
	if r.fail.Load() {
		return ingest.Checkpoint{}, errors.New("checkpoint unavailable")
	}
	return r.Receiver.CommittedCheckpoint()
}

// projectionRetryState is what GET /api/ingest reports about a failing
// projection.
type projectionRetryState struct {
	Status   string     `json:"projection_status"`
	Failures int        `json:"projection_failures"`
	RetryAt  *time.Time `json:"projection_retry_at"`
}

func ingestProjectionRetryState(t *testing.T, service *ingestionService) (projectionRetryState, map[string]json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(service.state())
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Session json.RawMessage `json:"session"`
	}
	var state projectionRetryState
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &answer); err != nil || json.Unmarshal(answer.Session, &state) != nil ||
		json.Unmarshal(answer.Session, &keys) != nil {
		t.Fatalf("decode GET /api/ingest: %s", encoded)
	}
	return state, keys
}

// A failing projection tick is retried after 250 ms, then after twice the
// previous delay, and GET /api/ingest reports the failures and when the next
// retry is due. A success resets the delay.
func TestProjectionRetriesBackOffAndReset(t *testing.T) {
	var failing *failingCheckpointReceiver
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), func(receiver *ingest.Receiver) networkIngestionReceiver {
		failing = &failingCheckpointReceiver{Receiver: receiver}
		return failing
	})
	ctx := context.Background()
	start := time.Now()
	tick := func(offset time.Duration, wantRead bool) {
		t.Helper()
		reads := failing.reads.Load()
		err := stack.service.projectDue(ctx, start.Add(offset))
		read := failing.reads.Load() > reads
		switch {
		case read && !wantRead:
			t.Fatalf("the projection retried %s after the start, before its retry was due", offset)
		case !read && wantRead:
			t.Fatalf("the projection did not retry %s after the start, when its retry was due", offset)
		case failing.fail.Load() && err == nil:
			t.Fatalf("the tick %s after the start reported no failure", offset)
		}
	}

	failing.fail.Store(true)
	tick(0, true)
	tick(100*time.Millisecond, false)
	tick(250*time.Millisecond, true)
	tick(600*time.Millisecond, false)
	tick(750*time.Millisecond, true)
	state, _ := ingestProjectionRetryState(t, stack.service)
	if want := start.Add(1750 * time.Millisecond); state.Status != "retrying" || state.Failures != 3 ||
		state.RetryAt == nil || !state.RetryAt.Equal(want) {
		t.Fatalf("GET /api/ingest after three failures = %+v, want retrying, 3 failures and the next retry at %s", state, want)
	}

	failing.fail.Store(false)
	tick(1750*time.Millisecond, true)
	if state, keys := ingestProjectionRetryState(t, stack.service); state.Status != "current" ||
		keys["projection_failures"] != nil || keys["projection_retry_at"] != nil {
		t.Fatalf("GET /api/ingest after a successful retry = %+v, want current without a retry", state)
	}

	// A new commit, so that the next tick reads the checkpoint again.
	sendReceivedScanTestRecords(t, stack.receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	stack.waitForCommittedRecords(t, 5)
	failing.fail.Store(true)
	tick(1800*time.Millisecond, true)
	tick(1900*time.Millisecond, false)
	tick(2050*time.Millisecond, true)
}

// A failed automatic activation of the receiver case is retried after a
// delay, not at the next projection tick.
func TestReceiverCaseActivationBacksOffAfterAFailure(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.receiveScans(t, 0, 1)
	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatal(err)
	}
	active := func() bool {
		stack.host.runtimeMu.RLock()
		defer stack.host.runtimeMu.RUnlock()
		return stack.host.runtime != nil
	}
	// An annotations store that cannot be opened makes the activation fail.
	blocker := filepath.Join(stack.service.caseDir, "annotations.sqlite")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	stack.host.maybeActivateReceiverCase()
	if _, attempt := stack.host.binding(); active() || attempt != mcpStatusActivationFailed {
		t.Fatalf("activation with a broken annotations store: active %v, last attempt %q", active(), attempt)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	stack.host.maybeActivateReceiverCase()
	if active() {
		t.Fatal("a failed automatic activation was retried at the next tick, without a delay")
	}
	deadline := time.Now().Add(testWaitTimeout)
	for !active() {
		if time.Now().After(deadline) {
			t.Fatal("the receiver case was not activated after the retry delay")
		}
		time.Sleep(20 * time.Millisecond)
		stack.host.maybeActivateReceiverCase()
	}
}

// multiMonthScanRecords is a complete scan whose files were modified in
// three months, so that every projection step of it writes four Parquet
// files: one per month of its rows.
func multiMonthScanRecords(hostname, scanID string) []string {
	records := receivedCompleteScanTestRecords(hostname, scanID)
	files := make([]string, 0, 3)
	for _, month := range []string{"2025-01", "2025-02", "2025-03"} {
		encoded, _ := json.Marshal(map[string]any{
			"log_version": "v3.0.0", "type": "THOR assessment",
			"meta": map[string]any{
				"time": "2026-08-24T12:22:00Z", "level": "Notice", "module": "Files",
				"hostname": hostname, "scan_id": scanID,
			},
			"message": "File assessment", "score": 40,
			"subject": map[string]any{
				"type": "file", "path": `C:\Temp\` + month + `.exe`,
				"file_times": map[string]any{"modified": month + "-15T09:00:00Z"},
			},
			"reasons": []any{},
		})
		files = append(files, string(encoded))
	}
	return append(append([]string{records[0]}, files...), records[1:]...)
}

// liveCaseRows reads every row the case publishes, in event ID order.
func liveCaseRows(t *testing.T, caseDir string) []string {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pattern := strings.ReplaceAll(filepath.ToSlash(filepath.Join(caseDir, "events"))+"/**/*.parquet", "'", "''")
	rows, err := db.Query(fmt.Sprintf(
		"SELECT * FROM read_parquet('%s', hive_partitioning=true, union_by_name=true) ORDER BY event_id", pattern))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		result = append(result, fmt.Sprint(values...))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

// A seal compacts the many small batches of a long receipt: the sealed case
// holds the same rows in fewer Parquet files, and it still verifies.
func TestSealCompactsTheSmallBatchesOfALiveCase(t *testing.T) {
	const scans = 4
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	address := stack.receiver.Snapshot().ListenAddress
	for scan := range scans {
		records := multiMonthScanRecords(fmt.Sprintf("HOST-%d", scan), fmt.Sprintf("scan-%d", scan))
		sendReceivedScanTestRecords(t, address, records)
		stack.waitForCommittedRecords(t, int64(len(records)*(scan+1)))
		if err := stack.service.projectCommitted(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	caseDir := stack.service.caseDir
	filesBefore := liveCaseParquetFiles(t, caseDir)
	rowsBefore := liveCaseRows(t, caseDir)
	if filesBefore != scans*4 || len(rowsBefore) == 0 {
		t.Fatalf("%d projection steps wrote %d Parquet files and %d rows, want %d files", scans, filesBefore, len(rowsBefore), scans*4)
	}

	if err := stack.service.cleanupAndFinalize(context.Background(), true, nil); err != nil {
		t.Fatalf("seal: %v", err)
	}
	meta := requireLiveCaseHoldsCommittedRecords(t, stack.receiver, caseDir)
	if meta.Ingestion.Lifecycle != string(ingest.LifecyclePublished) {
		t.Fatalf("sealed case lifecycle = %q, want published", meta.Ingestion.Lifecycle)
	}
	if files := liveCaseParquetFiles(t, caseDir); files != 4 {
		t.Fatalf("the sealed case has %d Parquet files, want 4, one per month (%d before the seal)", files, filesBefore)
	}
	if files := parquetFilesUnder(t, caseDir); files != 4 {
		t.Fatalf("the sealed case directory holds %d Parquet files, want only the 4 it publishes", files)
	}
	rowsAfter := liveCaseRows(t, caseDir)
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("the sealed case has %d rows, want the %d it had before the seal", len(rowsAfter), len(rowsBefore))
	}
	for index := range rowsBefore {
		if rowsAfter[index] != rowsBefore[index] {
			t.Fatalf("row %d changed at the seal:\nbefore %s\nafter  %s", index, rowsBefore[index], rowsAfter[index])
		}
	}
	if _, err := storage.ListLiveBatches(filepath.Join(caseDir, "events")); err != nil {
		t.Fatalf("verify the sealed batches: %v", err)
	}
	reopened, err := importer.OpenLive(stack.service.liveConfig)
	if err != nil {
		t.Fatalf("reopen the sealed case: %v", err)
	}
	if lifecycle := reopened.Lifecycle(); lifecycle != string(ingest.LifecyclePublished) {
		t.Fatalf("reopened sealed case lifecycle = %q, want published", lifecycle)
	}
}

// A projection that a failed publication left failed is recovered from the
// case on disk, and the recovery reads and hashes the case without the query
// gate: a case that does not verify fails its recovery while a query holds
// its lease, instead of waiting for the lease first. Once the case verifies
// again, the recovery takes the gate only to write what it derived.
func TestFailedProjectionVerifiesTheCaseWithoutTheQueryGate(t *testing.T) {
	stack, runtime := openActiveReceiverStack(t)
	caseDir := stack.service.caseDir
	stack.receiveScans(t, 1, 1)
	checkpoint, err := stack.receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatal(err)
	}
	live := stack.service.live
	stage, err := live.Stage(context.Background(), liveCheckpointFromReceiver(checkpoint, false))
	if err != nil {
		t.Fatal(err)
	}
	// Lose the staged batch, so that its commit fails and leaves the live
	// case failed.
	stages, err := filepath.Glob(filepath.Join(caseDir, ".live", "batch-stage-*"))
	if err != nil || len(stages) != 1 {
		t.Fatalf("stages = %v, %v", stages, err)
	}
	if err := os.RemoveAll(filepath.Join(stages[0], "events")); err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Commit(); err == nil || !live.Failed() {
		t.Fatalf("commit of a lost batch = %v, failed %v", err, live.Failed())
	}
	// Damage a published segment, so that the case does not verify.
	segments, err := filepath.Glob(filepath.Join(caseDir, "events", "batches", "*", "*", "*.parquet"))
	if err != nil || len(segments) == 0 {
		t.Fatalf("segments = %v, %v", segments, err)
	}
	original, err := os.ReadFile(segments[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(segments[0], append(append([]byte(nil), original...), 0), 0o600); err != nil {
		t.Fatal(err)
	}

	lease, err := runtime.query.AcquireQueryGeneration(0)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	done := make(chan error, 1)
	go func() { done <- stack.service.projectCommitted(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the projection recovered a case that does not verify")
		}
	case <-time.After(stageWait):
		lease.Release()
		<-done
		t.Fatalf("the failed projection waited %s for a query's lease to verify the case", stageWait)
	}
	lease.Release()

	if err := os.WriteFile(segments[0], original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stack.service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project after the case verifies again: %v", err)
	}
	requireLiveCaseHoldsCommittedRecords(t, stack.receiver, caseDir)
	if stack.service.live == live || stack.service.live.Failed() {
		t.Fatal("the failed live case was not replaced by a recovered one")
	}
}
