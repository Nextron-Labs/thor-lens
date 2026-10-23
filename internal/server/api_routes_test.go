package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// unknownEventID is well formed but names no event of the fixture case.
const unknownEventID = "0000000000000000"

// newRouteTestServer returns the three-event contract case behind the case API
// routes as the case runtime registers them, so path values and methods are
// matched by the real patterns, and the IDs of its events in timeline order.
func newRouteTestServer(t *testing.T) (*APIHandler, http.Handler, []string) {
	t.Helper()
	handler := newAPIContractHandler(t)
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)
	return handler, mux, firstEventIDs(t, handler, 3)
}

// routeResponse sends one request through routes. A non-empty body is sent as
// JSON.
func routeResponse(t *testing.T, routes http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	routes.ServeHTTP(recorder, request)
	return recorder
}

// requireRouteOK expects 200 and decodes the JSON response into into unless it
// is nil.
func requireRouteOK(t *testing.T, routes http.Handler, method, target, body string, into any) {
	t.Helper()
	recorder := routeResponse(t, routes, method, target, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("%s %s %s: status = %d, want 200: %s", method, target, body, recorder.Code, recorder.Body.String())
	}
	if into == nil {
		return
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
		t.Fatalf("%s %s: decode: %v: %s", method, target, err, recorder.Body.String())
	}
}

// requireRouteError expects status and the JSON error message.
func requireRouteError(t *testing.T, routes http.Handler, method, target, body string, status int, message string) {
	t.Helper()
	recorder := routeResponse(t, routes, method, target, body)
	if recorder.Code != status {
		t.Fatalf("%s %s %s: status = %d, want %d: %s", method, target, body, recorder.Code, status, recorder.Body.String())
	}
	var decoded struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s %s: decode error body: %v: %s", method, target, err, recorder.Body.String())
	}
	if decoded.Error != message {
		t.Fatalf("%s %s %s: error = %q, want %q", method, target, body, decoded.Error, message)
	}
}

// A known path with a method it does not serve gets 405 and the methods it
// does serve, before any handler runs.
func TestCaseRoutesRejectOtherMethods(t *testing.T) {
	_, routes, ids := newRouteTestServer(t)
	event := "/api/event/" + ids[0]
	for _, test := range []struct{ method, target, allow string }{
		{http.MethodGet, event + "/bookmark", "DELETE, PUT"},
		{http.MethodPost, event + "/bookmark", "DELETE, PUT"},
		{http.MethodPut, event + "/tags", "GET, HEAD, POST"},
		{http.MethodGet, event + "/tags/alpha", "DELETE"},
		{http.MethodPost, "/api/tags", "DELETE, GET, HEAD"},
		{http.MethodPut, "/api/selections", "GET, HEAD, POST"},
		{http.MethodDelete, "/api/selections/1/events", "GET, HEAD, POST"},
		{http.MethodGet, "/api/selections/1/events/" + ids[0], "DELETE"},
		{http.MethodGet, "/api/export/selection/1", "POST"},
		{http.MethodGet, "/api/export/query", "POST"},
		{http.MethodPut, "/api/config", "GET, HEAD, POST"},
		{http.MethodDelete, "/api/config", "GET, HEAD, POST"},
		{http.MethodPut, "/api/exclusion-filters", "GET, HEAD, POST"},
		{http.MethodGet, "/api/exclusion-filters/1", "DELETE"},
	} {
		t.Run(test.method+" "+test.target, func(t *testing.T) {
			recorder := routeResponse(t, routes, test.method, test.target, "")
			if recorder.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405: %s", recorder.Code, recorder.Body.String())
			}
			if allow := recorder.Header().Get("Allow"); allow != test.allow {
				t.Fatalf("Allow = %q, want %q", allow, test.allow)
			}
		})
	}
}

// A failing annotation store is a server error, never a client error or a
// silent success.
func TestAnnotationRoutesReportStoreFailuresAsServerErrors(t *testing.T) {
	handler, routes, ids := newRouteTestServer(t)
	if err := handler.annotations.Close(); err != nil {
		t.Fatalf("close annotation store: %v", err)
	}
	event := "/api/event/" + ids[0]
	for _, test := range []struct{ method, target, body string }{
		{http.MethodPut, event + "/bookmark", `{}`},
		{http.MethodDelete, event + "/bookmark", ""},
		{http.MethodGet, event + "/tags", ""},
		{http.MethodDelete, event + "/tags/alpha", ""},
		{http.MethodGet, "/api/tags", ""},
		{http.MethodDelete, "/api/tags", ""},
		{http.MethodGet, "/api/selections", ""},
		{http.MethodPost, "/api/selections", `{"name":"triage"}`},
		{http.MethodGet, "/api/selections/1/events", ""},
		{http.MethodPost, "/api/selections/1/events", `{"event_id":"` + ids[0] + `"}`},
		{http.MethodDelete, "/api/selections/1/events/" + ids[0], ""},
		{http.MethodGet, "/api/exclusion-filters", ""},
		{http.MethodPost, "/api/exclusion-filters", `{"pattern":"file-1.exe"}`},
		{http.MethodDelete, "/api/exclusion-filters/1", ""},
	} {
		t.Run(test.method+" "+test.target, func(t *testing.T) {
			recorder := routeResponse(t, routes, test.method, test.target, test.body)
			if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Body.String(), `"error"`) {
				t.Fatalf("status = %d, want 500 with an error message: %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}
