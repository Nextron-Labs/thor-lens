package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// Sealing stops receipt before it publishes the case. A tab reload cancels
// the browser's seal request; that must not abort the seal halfway and leave
// the receiver closed with a failed seal.
func TestSealRequestFinishesAfterTheBrowserDisconnects(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "seal-request", IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: "seal-request", ListenAddress: "127.0.0.1:0",
		Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "seal-request", receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		t.Fatal(err)
	}
	host.ingestion = service
	serveContext, stopServing := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(serveContext) }()
	t.Cleanup(func() {
		stopServing()
		host.Close()
		select {
		case <-serveDone:
		case <-time.After(testWaitTimeout):
			t.Error("receiver did not stop")
		}
	})

	sendReceivedScanTestRecords(t, receiver.Snapshot().ListenAddress, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	deadline := time.Now().Add(testWaitTimeout)
	for snapshot := receiver.Snapshot(); snapshot.Records != 5 || snapshot.ActiveConnections != 0; snapshot = receiver.Snapshot() {
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not store the scan: %#v", snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project received scan: %v", err)
	}

	mux := http.NewServeMux()
	host.registerRoutes(mux)
	requestContext, cancelRequest := context.WithCancel(context.Background())
	cancelRequest() // the tab was reloaded while the seal request was in flight
	request := httptest.NewRequestWithContext(requestContext, http.MethodPost, "/api/ingest/finalize",
		bytes.NewBufferString(`{"allow_partial":false}`))
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(mux, request)
	snapshot := receiver.Snapshot()
	if response.Code != http.StatusOK || snapshot.Lifecycle != ingest.LifecyclePublished {
		t.Fatalf("seal with a cancelled request: status=%d body=%s lifecycle=%s error=%q, want 200 and published",
			response.Code, response.Body.String(), snapshot.Lifecycle, snapshot.Error)
	}
}

// contextRecordingReceiver records the context Finalize runs with.
type contextRecordingReceiver struct {
	stubNetworkIngestionReceiver
	contextErr error
	deadline   bool
}

func (r *contextRecordingReceiver) Finalize(ctx context.Context, _ bool) error {
	r.contextErr = ctx.Err()
	_, r.deadline = ctx.Deadline()
	return nil
}

// The seal outlives the request, but not without bound.
func TestSealRequestContextIsDetachedAndBounded(t *testing.T) {
	host, handler := newSetupTestHost(t)
	receiver := &contextRecordingReceiver{}
	host.ingestion = &ingestionService{
		receiver: receiver, caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp",
	}
	requestContext, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	request := httptest.NewRequestWithContext(requestContext, http.MethodPost, "/api/ingest/finalize",
		bytes.NewBufferString(`{"allow_partial":true}`))
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusOK || receiver.contextErr != nil || !receiver.deadline {
		t.Fatalf("seal context: status=%d err=%v deadline=%t, want 200, not cancelled, with a deadline",
			response.Code, receiver.contextErr, receiver.deadline)
	}
}

// After a receive failure the receiver refuses to seal until a restart; the
// API says so instead of reporting an internal error.
func TestSealRequestAfterAReceiveFailureIsAConflict(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{finalizeErr: ingest.ErrReceiveFailed},
		caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp",
	}
	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewBufferString(`{"allow_partial":true}`))
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "restart THOR Lens") {
		t.Fatalf("seal after a receive failure = %d %s, want 409 that asks for a restart", response.Code, response.Body.String())
	}
}

// After a receive failure a seal with cleanup_scans asks for a restart too,
// rather than reporting a seal in progress.
func TestSealWithCleanupAfterAReceiveFailureAsksForARestart(t *testing.T) {
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	removedRef := stack.receiveAndProjectTwoScans(t)
	cleanup := []finalizeScanCleanupRequest{
		{ScanRef: removedRef, ConfirmationToken: stack.confirmRemoval(t, removedRef)},
	}
	// A spool that can no longer be opened for appending stands in for a
	// full or failing disk.
	keptSpool := stack.committedSpool(t, "scan-kept")
	if err := os.Chmod(keptSpool, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keptSpool, 0o600) })
	if probe, err := os.OpenFile(keptSpool, os.O_WRONLY|os.O_APPEND, 0); err == nil {
		_ = probe.Close()
		t.Skip("file permissions are not enforced for this user")
	}
	sendReceivedScanTestRecords(t, stack.receiver.Snapshot().ListenAddress, []string{
		receivedScanTestRecord("THOR assessment", "Notice", "Files", "COLOSSUS", "scan-kept", "Later finding", `{}`),
	})
	deadline := time.Now().Add(5 * time.Second)
	for stack.receiver.Snapshot().Lifecycle != ingest.LifecycleReceiveFailed {
		if time.Now().After(deadline) {
			t.Fatalf("receiver did not stop receiving: lifecycle=%s", stack.receiver.Snapshot().Lifecycle)
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, seal := range []struct {
		name    string
		cleanup []finalizeScanCleanupRequest
	}{{name: "without cleanup"}, {name: "with cleanup", cleanup: cleanup}} {
		response := sealReceivedCase(stack.host, true, seal.cleanup)
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "restart THOR Lens") {
			t.Errorf("seal %s after a receive failure = %d %s, want 409 that asks for a restart",
				seal.name, response.Code, response.Body.String())
		}
	}
}
