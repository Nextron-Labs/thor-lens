package server

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// A panic in a browser import fails its job with an error that does not
// hold the panic value, and the service takes the next import.
func TestBrowserImportFailsWhenTheImporterPanics(t *testing.T) {
	host, handler := newSetupTestHost(t)
	run := host.runImporter
	var panicked atomic.Bool
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		if panicked.CompareAndSwap(false, true) {
			panic("test: importer panicked")
		}
		return run(cfg)
	}

	failed := waitForSetupImport(t, handler, startSetupImport(t, handler, "panicking").ID)
	if failed.Status != "failed" || !strings.Contains(failed.Error, "internal error") ||
		strings.Contains(failed.Error, "test: importer panicked") {
		t.Fatalf("job = %#v, want failed with an internal error and without the panic value", failed)
	}
	again := waitForSetupImport(t, handler, startSetupImport(t, handler, "panicking").ID)
	if again.Status != "completed" {
		t.Fatalf("import after the panic = %#v, want completed", again)
	}
}

// panicOnceCheckpointReceiver panics at the first read of the committed
// checkpoint, as a bug in a projection tick would.
type panicOnceCheckpointReceiver struct {
	*ingest.Receiver
	panicked atomic.Bool
}

func (r *panicOnceCheckpointReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	if r.panicked.CompareAndSwap(false, true) {
		panic("test: projection tick panicked")
	}
	return r.Receiver.CommittedCheckpoint()
}

// A panic in the projection loop is a projection failure: the status says
// the projection retries, and it does, projecting what the receiver commits.
func TestProjectionRetriesAfterAPanic(t *testing.T) {
	var receiver *panicOnceCheckpointReceiver
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), func(inner *ingest.Receiver) networkIngestionReceiver {
		receiver = &panicOnceCheckpointReceiver{Receiver: inner}
		return receiver
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stack.service.startProjection(ctx)

	projection := func() (string, int64) {
		stack.service.statusMu.RLock()
		defer stack.service.statusMu.RUnlock()
		return stack.service.projectionStatus, stack.service.liveSnapshot.ProjectedRecords
	}
	waitForProjection := func(want string, records int64) {
		t.Helper()
		deadline := time.Now().Add(testWaitTimeout)
		for {
			status, projected := projection()
			if status == want && projected == records {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("projection = %q with %d records, want %q with %d", status, projected, want, records)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitForProjection("retrying", 0)
	if !receiver.panicked.Load() {
		t.Fatal("the projection retries without having panicked")
	}

	sendReceivedScanTestRecords(t, stack.receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	stack.waitForCommittedRecords(t, 5)
	waitForProjection("current", 5)
}
