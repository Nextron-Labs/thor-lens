package server

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// A sender that keeps its connection open after its scan finished, a Syslog
// relay for example, keeps the seal refused. Stop receiving closes the
// listener and that connection without sealing, so the case can be sealed
// next; the dropped connection is not a transport error.
func TestStopReceivingDropsConnectionsSoTheCaseCanBeSealed(t *testing.T) {
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	address := stack.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("HOST-A", "scan-a"))
	stack.waitForCommittedRecords(t, 5)
	idle, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	waitForCondition(t, "the idle sender to connect", func() bool { return stack.receiver.Snapshot().ActiveConnections == 1 })

	mux := http.NewServeMux()
	stack.host.registerRoutes(mux)
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		request.Header.Set(setupRequestHeader, "1")
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		return serveSetupRequest(mux, request)
	}
	if response := post("/api/ingest/finalize", `{"allow_partial":false}`); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "stop receiving") {
		t.Errorf("seal with a connected sender: status=%d body=%s, want 409 naming stop receiving", response.Code, response.Body.String())
	}

	response := post("/api/ingest/stop", "")
	if response.Code != http.StatusOK {
		t.Fatalf("stop receiving: status=%d body=%s, want 200", response.Code, response.Body.String())
	}
	var state ingestionServiceDTO
	decodeSetupResponse(t, response, &state)
	if state.Accepting || state.Session == nil || state.Session.Transport != ingest.TransportClosed ||
		state.Session.ActiveConnections != 0 || state.Session.Lifecycle != ingest.LifecycleOpen {
		t.Fatalf("after stop receiving: %+v, want not accepting, transport closed, no connections, lifecycle open", state)
	}
	if err := idle.SetReadDeadline(time.Now().Add(testWaitTimeout)); err != nil {
		t.Fatal(err)
	}
	if _, err := idle.Read(make([]byte, 1)); err == nil {
		t.Fatal("the idle sender's connection is still open after stop receiving")
	} else if timeout := net.Error(nil); errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatal("the receiver did not close the idle sender's connection")
	} else if !errors.Is(err, io.EOF) {
		t.Logf("idle connection ended with %v", err)
	}
	if again, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		_ = again.Close()
		t.Fatal("a sender could connect again after stop receiving")
	}

	if response := post("/api/ingest/finalize", `{"allow_partial":false}`); response.Code != http.StatusOK {
		t.Fatalf("seal after stop receiving: status=%d body=%s, want 200", response.Code, response.Body.String())
	}
	if snapshot := stack.receiver.Snapshot(); snapshot.Lifecycle != ingest.LifecyclePublished || snapshot.TransportErrors != 0 {
		t.Fatalf("after the seal: lifecycle=%s transport errors=%d, want %s and none", snapshot.Lifecycle, snapshot.TransportErrors, ingest.LifecyclePublished)
	}
}
