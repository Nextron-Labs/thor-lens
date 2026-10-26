package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// A seal that the host refuses, here because a browser import is admitted,
// neither stops receipt nor removes a scan, with or without cleanup_scans.
// The host refuses it before the receiver stops receipt, and before the
// cleanup removes anything; the seal succeeds once the import has ended.
func TestSealRefusedByTheHostKeepsReceiptAndScans(t *testing.T) {
	imports := []struct {
		name string
		// admit admits a browser import and returns what ends it.
		admit func(*caseHost) (end func())
	}{
		{
			name: "upload-reservation",
			admit: func(host *caseHost) func() {
				host.jobsMu.Lock()
				host.uploadReserved = true
				host.jobsMu.Unlock()
				return func() {
					host.jobsMu.Lock()
					host.uploadReserved = false
					host.jobsMu.Unlock()
				}
			},
		},
		{
			name: "running-import",
			admit: func(host *caseHost) func() {
				host.jobsMu.Lock()
				host.jobs["running"] = &importJobState{job: importJobDTO{ID: "running", Status: "importing", CaseName: "other-case"}}
				host.jobsMu.Unlock()
				return func() {
					host.jobsMu.Lock()
					delete(host.jobs, "running")
					host.jobsMu.Unlock()
				}
			},
		},
	}
	for _, admitted := range imports {
		for _, withCleanup := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cleanup=%t", admitted.name, withCleanup), func(t *testing.T) {
				stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
				removedRef := stack.receiveAndProjectTwoScans(t)
				removedSpool := stack.committedSpool(t, "scan-removed")
				var cleanup []finalizeScanCleanupRequest
				if withCleanup {
					cleanup = []finalizeScanCleanupRequest{
						{ScanRef: removedRef, ConfirmationToken: stack.confirmRemoval(t, removedRef)},
					}
				}
				endImport := admitted.admit(stack.host)

				// The kept scan never finished, so the seal allows a partial case.
				response := sealReceivedCase(stack.host, true, cleanup)
				if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "wait for the browser import") {
					t.Errorf("seal during a browser import = %d %s, want 409 wait for the browser import", response.Code, response.Body.String())
				}
				if snapshot := stack.receiver.Snapshot(); snapshot.Lifecycle != ingest.LifecycleOpen || snapshot.Transport == ingest.TransportClosed {
					t.Fatalf("receiver after the refused seal: lifecycle=%s transport=%s scans=%d, want open and receiving both scans",
						snapshot.Lifecycle, snapshot.Transport, len(snapshot.Scans))
				}
				stack.requireRemovalRolledBack(t)
				if _, err := os.Stat(removedSpool); err != nil {
					t.Fatalf("spool of the selected scan after the refused seal: %v", err)
				}
				// Receipt goes on.
				sendReceivedScanTestRecords(t, stack.receiver.Snapshot().ListenAddress, []string{
					receivedScanTestRecord("THOR assessment", "Notice", "Files", "COLOSSUS", "scan-kept", "Later finding", `{}`),
				})
				stack.waitForCommittedRecords(t, 8)

				endImport()
				if response := sealReceivedCase(stack.host, true, cleanup); response.Code != http.StatusOK {
					t.Fatalf("seal after the import ended = %d %s, want 200", response.Code, response.Body.String())
				}
				if lifecycle := stack.receiver.Snapshot().Lifecycle; lifecycle != ingest.LifecyclePublished {
					t.Fatalf("receiver after the seal is %s, want published", lifecycle)
				}
			})
		}
	}
}

// sealReceivedCase sends POST /api/ingest/finalize to host.
func sealReceivedCase(host *caseHost, allowPartial bool, cleanup []finalizeScanCleanupRequest) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	body, _ := json.Marshal(finalizeIngestionRequest{AllowPartial: boolPointer(allowPartial), CleanupScans: cleanup})
	request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewReader(body))
	request.Header.Set(setupRequestHeader, "1")
	return serveSetupRequest(mux, request)
}
