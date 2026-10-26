package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// A seal with cleanup_scans that the receiver would refuse once the selected
// scans are gone removes none of them. A removed scan's spool is discarded,
// so a refused seal that removed it first would leave the receiver open
// without it.
func TestSealThatWouldBeRefusedRemovesNoScan(t *testing.T) {
	refusals := []struct {
		name         string
		allowPartial bool
		removeKept   bool
		// connectSender keeps a sender connection open during the seal.
		connectSender bool
		want          string
	}{
		{
			// The kept scan never finished, so only a partial seal accepts it.
			name: "incomplete", allowPartial: false,
			want: "incomplete",
		},
		{
			name: "no-records", allowPartial: true, removeKept: true,
			want: "no received THOR records",
		},
		{
			// The connection belongs to no selected scan, so the cleanup
			// itself does not refuse it.
			name: "sender-connected", allowPartial: true, connectSender: true,
			want: "still connected",
		},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
			removedRef := stack.receiveAndProjectTwoScans(t)
			removedSpool := stack.committedSpool(t, "scan-removed")
			cleanup := []finalizeScanCleanupRequest{
				{ScanRef: removedRef, ConfirmationToken: stack.confirmRemoval(t, removedRef)},
			}
			if refusal.removeKept {
				for _, scan := range stack.receiver.Snapshot().Scans {
					if scan.ScanID == "scan-kept" {
						cleanup = append(cleanup, finalizeScanCleanupRequest{
							ScanRef: scan.ScanRef, ConfirmationToken: stack.confirmRemoval(t, scan.ScanRef),
						})
					}
				}
			}
			if refusal.connectSender {
				connection, err := net.DialTimeout("tcp", stack.receiver.Snapshot().ListenAddress, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = connection.Close() })
				deadline := time.Now().Add(testWaitTimeout)
				for stack.receiver.Snapshot().ActiveConnections != 1 {
					if time.Now().After(deadline) {
						t.Fatal("the receiver did not accept the sender connection")
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			mux := http.NewServeMux()
			stack.host.registerRoutes(mux)
			seal := func(allowPartial bool) *httptest.ResponseRecorder {
				body, _ := json.Marshal(finalizeIngestionRequest{
					AllowPartial: boolPointer(allowPartial), CleanupScans: cleanup,
				})
				request := httptest.NewRequest(http.MethodPost, "/api/ingest/finalize", bytes.NewReader(body))
				request.Header.Set(setupRequestHeader, "1")
				return serveSetupRequest(mux, request)
			}

			response := seal(refusal.allowPartial)
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), refusal.want) {
				t.Fatalf("refused seal = %d %s, want 409 %q", response.Code, response.Body.String(), refusal.want)
			}
			if lifecycle := stack.receiver.Snapshot().Lifecycle; lifecycle != ingest.LifecycleOpen {
				t.Fatalf("receiver after the refused seal is %s, want open", lifecycle)
			}
			stack.requireRemovalRolledBack(t)
			if _, err := os.Stat(removedSpool); err != nil {
				t.Fatalf("spool of the selected scan after the refused seal: %v", err)
			}

			if refusal.name != "incomplete" {
				return
			}
			// The confirmations are still valid: the partial seal the
			// analyst can choose next removes the scan and seals.
			if response := seal(true); response.Code != http.StatusOK {
				t.Fatalf("partial seal after the refusal = %d %s, want 200", response.Code, response.Body.String())
			}
			after := stack.receiver.Snapshot()
			if after.Lifecycle != ingest.LifecyclePublished || len(after.Scans) != 1 || after.Scans[0].ScanID != "scan-kept" {
				t.Fatalf("receiver after the partial seal: lifecycle=%s scans=%#v", after.Lifecycle, after.Scans)
			}
			if _, err := os.Stat(removedSpool); !os.IsNotExist(err) {
				t.Fatalf("spool of the removed scan after the seal: stat error = %v, want it discarded", err)
			}
		})
	}
}

// A sender that connects while a seal's cleanup rebuilds the case does not
// fail the seal after the removal. The seal pauses receipt from its check to
// Finalize: the sender waits and is turned away once the seal has stopped
// receipt.
func TestSenderConnectingDuringTheSealCleanupDoesNotFailTheSeal(t *testing.T) {
	var gated *gatedCheckpointReceiver
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), func(receiver *ingest.Receiver) networkIngestionReceiver {
		gated = &gatedCheckpointReceiver{Receiver: receiver}
		return gated
	})
	removedRef := stack.receiveAndProjectTwoScans(t)
	removedSpool := stack.committedSpool(t, "scan-removed")
	cleanup := []finalizeScanCleanupRequest{
		{ScanRef: removedRef, ConfirmationToken: stack.confirmRemoval(t, removedRef)},
	}

	// The cleanup reads the committed checkpoint once the scan is removed,
	// before it rebuilds the case.
	var sender net.Conn
	gated.setGate(func() {
		connection, err := net.DialTimeout("tcp", stack.receiver.Snapshot().ListenAddress, time.Second)
		if err != nil {
			t.Errorf("connect a sender during the cleanup: %v", err)
			return
		}
		sender = connection
		// A receiver that does not pause receipt admits it at once.
		deadline := time.Now().Add(time.Second)
		for stack.receiver.Snapshot().ActiveConnections == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})
	t.Cleanup(func() {
		if sender != nil {
			_ = sender.Close()
		}
	})

	// The kept scan never finished, so the seal allows a partial case.
	response := sealReceivedCase(stack.host, true, cleanup)
	snapshot := stack.receiver.Snapshot()
	if response.Code != http.StatusOK || snapshot.Lifecycle != ingest.LifecyclePublished {
		t.Fatalf("seal with a sender connecting during its cleanup = %d %s, lifecycle=%s scans=%d; want 200 and published",
			response.Code, response.Body.String(), snapshot.Lifecycle, len(snapshot.Scans))
	}
	if sender == nil {
		t.Fatal("the cleanup did not read the committed checkpoint")
	}
	if len(snapshot.Scans) != 1 || snapshot.Scans[0].ScanID != "scan-kept" {
		t.Fatalf("sealed scans = %#v, want only scan-kept", snapshot.Scans)
	}
	if _, err := os.Stat(removedSpool); !os.IsNotExist(err) {
		t.Fatalf("spool of the removed scan after the seal: stat error = %v, want it discarded", err)
	}
	// The sealed receiver turned the sender away.
	_ = sender.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := sender.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read from the sender's connection after the seal = %v, want it closed", err)
	}
}
