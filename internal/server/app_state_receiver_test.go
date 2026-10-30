package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// The setup page and the case workspace poll /api/app-state every 5 s and
// read only the receiver's counters from it. The Receiver panel reads the
// scan and source lists, one entry per THOR scan, from /api/ingest. App-state
// and the launcher requests that answer with it leave the lists out unless
// include asks for them.
func TestAppStateLeavesTheReceiverListsOut(t *testing.T) {
	handler := newGoldenIngestionHost(t)
	appStateSession := func(body []byte) (json.RawMessage, error) {
		var state struct {
			Ingestion struct {
				Session json.RawMessage `json:"session"`
			} `json:"ingestion"`
		}
		err := json.Unmarshal(body, &state)
		return state.Ingestion.Session, err
	}
	ingestSession := func(body []byte) (json.RawMessage, error) {
		var state struct {
			Session json.RawMessage `json:"session"`
		}
		err := json.Unmarshal(body, &state)
		return state.Session, err
	}
	closeRequest := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	closeRequest.Header.Set(setupRequestHeader, "1")
	tests := []struct {
		name        string
		request     *http.Request
		session     func([]byte) (json.RawMessage, error)
		wantScans   bool
		wantSources bool
	}{
		{"app-state", httptest.NewRequest(http.MethodGet, "/api/app-state", nil), appStateSession, false, false},
		{"app-state with scans", httptest.NewRequest(http.MethodGet, "/api/app-state?include=scans", nil), appStateSession, true, false},
		{"app-state with sources", httptest.NewRequest(http.MethodGet, "/api/app-state?include=sources", nil), appStateSession, false, true},
		{"app-state with both", httptest.NewRequest(http.MethodGet, "/api/app-state?include=scans,sources", nil), appStateSession, true, true},
		{"close without an active case", closeRequest, appStateSession, false, false},
		{"receiver status", httptest.NewRequest(http.MethodGet, "/api/ingest", nil), ingestSession, true, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := serveSetupRequest(handler, test.request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
			}
			raw, err := test.session(response.Body.Bytes())
			if err != nil {
				t.Fatalf("decode response: %v", err)
			}
			var session map[string]json.RawMessage
			if err := json.Unmarshal(raw, &session); err != nil {
				t.Fatalf("decode session %s: %v", raw, err)
			}
			for key, want := range map[string]string{
				"identified_scans": "2", "lifecycle": `"open"`, "data_revision": "16", "active_connections": "15",
			} {
				if got := string(session[key]); got != want {
					t.Errorf("session %s = %s, want %s", key, got, want)
				}
			}
			checkList := func(key string, want bool) {
				var list []json.RawMessage
				encoded, sent := session[key]
				if sent {
					if err := json.Unmarshal(encoded, &list); err != nil {
						t.Fatalf("decode session %s %s: %v", key, encoded, err)
					}
				}
				if sent != want || (want && len(list) != 2) {
					t.Errorf("session %s sent = %v (%.60s), want sent = %v, with 2 entries when sent", key, sent, encoded, want)
				}
			}
			checkList("scans", test.wantScans)
			checkList("sources", test.wantSources)
		})
	}
}

// The Receiver panel tells a receiver without an identified scan, an empty
// list, from a status that left the list out.
func TestIngestionStateSendsEmptyReceiverLists(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{snapshot: ingest.Snapshot{Summary: ingest.Summary{
			Lifecycle: ingest.LifecycleOpen, Sources: []ingest.SourceSummary{}, Scans: []ingest.ScanSummary{},
		}}},
		host: host, caseName: "incoming", listenAddress: "127.0.0.1:9443", transport: "tcp",
	}
	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/ingest", nil))
	var state struct {
		Session map[string]json.RawMessage `json:"session"`
	}
	decodeSetupResponse(t, response, &state)
	for _, key := range []string{"scans", "sources"} {
		if got := string(state.Session[key]); got != "[]" {
			t.Errorf("GET /api/ingest session %s = %q, want []", key, got)
		}
	}
}
