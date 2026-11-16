package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/version"
)

// getHealth sends method /healthz through the request guard, as a monitoring
// probe on the service's loopback port does, and returns the answer.
func getHealth(t *testing.T, handler http.Handler, method string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "/healthz", nil)
	request.Host = "127.0.0.1:8080"
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		guardRequests(handler).ServeHTTP(response, request)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s /healthz did not answer within 5s", method)
	}
	return response
}

// decodeHealth checks that answer is JSON with status and returns its fields.
func decodeHealth(t *testing.T, response *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	var body map[string]any
	if response.Code != status || response.Header().Get("Content-Type") != "application/json" ||
		json.Unmarshal(response.Body.Bytes(), &body) != nil {
		t.Fatalf("GET /healthz = %d %s %q, want %d with a JSON body",
			response.Code, response.Header().Get("Content-Type"), response.Body.String(), status)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET /healthz Cache-Control = %q, want no-store", got)
	}
	return body
}

// /healthz answers without a case, and says so.
func TestHealthzWithoutCase(t *testing.T) {
	_, handler := newSetupTestHost(t)

	body := decodeHealth(t, getHealth(t, handler, http.MethodGet), http.StatusOK)
	want := map[string]any{"status": "ok", "version": version.Version, "case_active": false}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("GET /healthz = %v, want %v", body, want)
	}

	head := getHealth(t, handler, http.MethodHead)
	if head.Code != http.StatusOK {
		t.Errorf("HEAD /healthz = %d, want 200", head.Code)
	}
	if post := getHealth(t, handler, http.MethodPost); post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /healthz = %d with Allow %q, want 405 with Allow: GET, HEAD", post.Code, post.Header().Get("Allow"))
	}
}

// With a case open, /healthz says that one is, and nothing about it: no name,
// no path, no case data.
func TestHealthzWithCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.runtimeMu.Lock()
	host.runtime = &caseRuntime{meta: &timeline.CaseMeta{CaseName: "secret-case"}, caseDir: "/cases/secret-case"}
	host.runtimeMu.Unlock()

	body := decodeHealth(t, getHealth(t, handler, http.MethodGet), http.StatusOK)
	want := map[string]any{"status": "ok", "version": version.Version, "case_active": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("GET /healthz = %v, want %v", body, want)
	}
}

// /healthz answers while a case opens or closes: it does not wait for the
// locks that an activation holds.
func TestHealthzWhileACaseOpens(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.importAdmission.Lock()
	host.activationMu.Lock()
	defer host.importAdmission.Unlock()
	defer host.activationMu.Unlock()

	body := decodeHealth(t, getHealth(t, handler, http.MethodGet), http.StatusOK)
	if body["case_active"] != false {
		t.Errorf("GET /healthz while a case opens = %v, want case_active false", body)
	}
}

// Once the service begins to stop, /healthz answers 503 with the status
// stopping, so that monitoring sees it go down before the port closes.
func TestHealthzWhileStopping(t *testing.T) {
	host, handler := newSetupTestHost(t)
	host.beginShutdown()

	body := decodeHealth(t, getHealth(t, handler, http.MethodGet), http.StatusServiceUnavailable)
	if body["status"] != "stopping" || body["version"] != version.Version {
		t.Errorf("GET /healthz while stopping = %v, want status stopping and the version", body)
	}
}

// With a receiver, /healthz adds its state: whether it receives and whether
// the projection keeps up, without addresses, case names or scans.
func TestHealthzReportsTheReceiver(t *testing.T) {
	host, handler := newSetupTestHost(t)
	snapshot := ingest.Snapshot{Transport: ingest.TransportReceiving, ActiveConnections: 3, ListenAddress: "0.0.0.0:9514"}
	snapshot.Lifecycle, snapshot.Health, snapshot.CaseName = ingest.LifecycleOpen, ingest.HealthDegraded, "incoming"
	snapshot.Limits.Paused, snapshot.Limits.PauseReason = true, "disk"
	host.ingestion = &ingestionService{
		receiver: &stubNetworkIngestionReceiver{snapshot: snapshot}, host: host,
		caseName: "incoming", listenAddress: "0.0.0.0:9514", transport: "tcp", projectionStatus: "retrying",
	}

	body := decodeHealth(t, getHealth(t, handler, http.MethodGet), http.StatusOK)
	want := map[string]any{
		"lifecycle": "open", "health": "degraded", "transport": "receiving", "active_connections": 3.0,
		"receipt_paused": true, "receipt_stopped": false, "projection_status": "retrying",
	}
	if !reflect.DeepEqual(body["receiver"], want) {
		t.Errorf("GET /healthz receiver = %v, want %v", body["receiver"], want)
	}
}
