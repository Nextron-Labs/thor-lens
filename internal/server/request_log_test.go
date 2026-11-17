package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The request log has one line per request: changes and failures at info
// level, other requests at debug level, each with the method, the path
// without its query, the status and the duration.
func TestRequestLog(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/event/{id}/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	})
	mux.HandleFunc("GET /api/broken", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusInternalServerError, "broken")
	})
	handler := logRequests(guardRequests(mux))

	for _, test := range []struct {
		method, target, host string
		header               map[string]string
		level                string
		status               float64
		path                 string
	}{
		{http.MethodPost, "/api/event/abc/tags?q=secret-term", "127.0.0.1:8080", map[string]string{setupRequestHeader: "1"},
			"info", http.StatusCreated, "/api/event/abc/tags"},
		{http.MethodGet, "/api/events?search=secret-term", "127.0.0.1:8080", nil, "debug", http.StatusOK, "/api/events"},
		{http.MethodGet, "/api/broken", "127.0.0.1:8080", nil, "info", http.StatusInternalServerError, "/api/broken"},
		// The request guard's refusals are logged too.
		{http.MethodGet, "/api/events", "example.com", nil, "info", http.StatusForbidden, "/api/events"},
	} {
		t.Run(test.method+" "+test.path+" "+test.host, func(t *testing.T) {
			logs := captureLog(t)
			request := httptest.NewRequest(test.method, test.target, nil)
			request.Host = test.host
			for name, value := range test.header {
				request.Header.Set(name, value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)

			var line map[string]any
			if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
				t.Fatalf("log = %q, want one JSON line: %v", logs.String(), err)
			}
			duration, ok := line["duration_ms"].(float64)
			if line["level"] != test.level || line["method"] != test.method || line["path"] != test.path ||
				line["status"] != test.status || !ok || duration < 0 || line["message"] != "HTTP request" {
				t.Errorf("log = %s, want level %s, method, path %s, status %v and duration_ms", logs.String(), test.level, test.path, test.status)
			}
			if strings.Contains(logs.String(), "secret-term") {
				t.Errorf("log = %s, want no query string", logs.String())
			}
		})
	}
}

// The MCP transports flush every event of a stream; the request log must
// not hide http.Flusher from them, nor the connection from
// http.ResponseController.
func TestRequestLogKeepsTheWriterFlushable(t *testing.T) {
	captureLog(t)
	var flushable, controllable bool
	handler := logRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, flushable = w.(http.Flusher)
		controllable = http.NewResponseController(w).Flush() == nil
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if !flushable || !controllable || !response.Flushed {
		t.Errorf("flushable %v, controllable %v, flushed %v; want all", flushable, controllable, response.Flushed)
	}
}
