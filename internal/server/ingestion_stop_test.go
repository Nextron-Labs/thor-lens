package server

import (
	"bytes"
	"context"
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

// Stop receiving ends the receiver's Serve while its session stays open. The
// supervisor must not take that for a failed receiver and stop the service.
func TestSuperviseServersKeepsServingAfterStopReceiving(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestCase: "stop-supervised", IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: "stop-supervised", ListenAddress: "127.0.0.1:0", Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := newIngestionService(host, receiver, "stop-supervised", receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		t.Fatal(err)
	}
	host.ingestion = service
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- superviseServers(ctx, newBoundTestServer(t, http.NewServeMux()), service, nil, nil) }()
	// Serve is running once a sender is taken.
	sender, err := net.DialTimeout("tcp", receiver.Snapshot().ListenAddress, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	waitForCondition(t, "the receiver to take the sender", func() bool { return receiver.Snapshot().ActiveConnections == 1 })

	if err := receiver.StopReceipt(); err != nil {
		t.Fatalf("StopReceipt: %v", err)
	}
	select {
	case err := <-result:
		t.Fatalf("the supervisor stopped the service after stop receiving: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("superviseServers() shutdown error = %v", err)
	}
}

func TestActiveConnectionsMessageNamesIdleSenders(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{
			err:  ingest.ErrActiveConnections,
			want: "one or more THOR senders are still connected; wait for them to disconnect, or stop receiving to close their connections, and retry",
		},
		{
			err:  &ingest.ActiveConnectionsError{Connections: 2, IdleAge: time.Minute},
			want: "2 THOR senders are still connected; wait for them to disconnect, or stop receiving to close their connections, and retry",
		},
		{
			err:  &ingest.ActiveConnectionsError{Connections: 1, Idle: 1, IdleAge: time.Minute, IdleHosts: []string{"HOST-A"}},
			want: "1 THOR sender is still connected but sent nothing for at least a minute (HOST-A); stop receiving to close its connection, then seal",
		},
		{
			err:  &ingest.ActiveConnectionsError{Connections: 3, Idle: 2, IdleAge: 5 * time.Minute, IdleHosts: []string{"HOST-A", "HOST-B"}},
			want: "3 THOR senders are still connected, 2 of them without sending anything for at least 5 minutes (HOST-A, HOST-B); wait for the others to disconnect, or stop receiving to close every connection, and retry",
		},
	} {
		if got := activeConnectionsMessage(test.err); got != test.want {
			t.Errorf("activeConnectionsMessage(%v) = %q, want %q", test.err, got, test.want)
		}
	}
}
