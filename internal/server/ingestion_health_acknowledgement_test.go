package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// The analyst acknowledges the session-level health causes of the receiver
// through a guarded route: the receiver is healthy afterwards and keeps who
// acknowledged which causes, and when.
func TestAcknowledgeIngestionHealthIsGuardedAndRecorded(t *testing.T) {
	stack := openProjectionReconcileStack(t, filepath.Join(t.TempDir(), "cases"), nil)
	address := stack.receiver.Snapshot().ListenAddress
	sendReceivedScanTestRecords(t, address, receivedCompleteScanTestRecords("RUNE", "scan-a"))
	// A record without a scan identity is a cause of the session.
	sendReceivedScanTestRecords(t, address, []string{
		receivedScanTestRecord("THOR message", "Info", "Module", "", "", "no identity", `{}`),
	})
	stack.waitForCommittedRecords(t, 6)
	if health := stack.receiver.Snapshot().Health; health != ingest.HealthDegraded {
		t.Fatalf("health before = %q, want degraded", health)
	}

	mux := http.NewServeMux()
	stack.host.registerRoutes(mux)
	acknowledge := func(guarded bool, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/ingest/health/acknowledge", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if guarded {
			request.Header.Set(setupRequestHeader, "1")
		}
		return serveSetupRequest(mux, request)
	}
	if response := acknowledge(false, `{"causes":{"unidentified_records":1}}`); response.Code != http.StatusForbidden {
		t.Fatalf("unguarded acknowledgement = %d %s, want 403", response.Code, response.Body.String())
	}
	if health := stack.receiver.Snapshot().Health; health != ingest.HealthDegraded {
		t.Fatalf("health after a refused acknowledgement = %q, want degraded", health)
	}

	response := acknowledge(true, `{"causes":{"unidentified_records":1}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("acknowledgement = %d %s, want 200", response.Code, response.Body.String())
	}
	var state struct {
		Session struct {
			Health                 string           `json:"health"`
			HealthAcknowledgements []map[string]any `json:"health_acknowledgements"`
		} `json:"session"`
	}
	decodeSetupResponse(t, response, &state)
	if state.Session.Health != string(ingest.HealthHealthy) || len(state.Session.HealthAcknowledgements) != 1 {
		t.Fatalf("state after the acknowledgement = %s", response.Body.String())
	}
	record := state.Session.HealthAcknowledgements[0]
	if record["by"] != "analyst" || record["client"] != "web" || record["acknowledged_at"] == nil {
		t.Fatalf("acknowledgement record = %v", record)
	}

	if response := acknowledge(true, `{"causes":{}}`); response.Code != http.StatusConflict {
		t.Fatalf("acknowledgement with nothing to acknowledge = %d %s, want 409", response.Code, response.Body.String())
	}
	if response := acknowledge(true, `{"causes":{"unidentified_records":"one"}}`); response.Code != http.StatusBadRequest {
		t.Fatalf("acknowledgement with an invalid body = %d %s, want 400", response.Code, response.Body.String())
	}
}
