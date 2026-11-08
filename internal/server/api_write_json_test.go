package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestWriteJSONWritesTheEncodedValue(t *testing.T) {
	response := httptest.NewRecorder()
	writeJSON(response, map[string]any{"status": "ok", "count": 2})
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%q", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got, want := response.Body.String(), `{"count":2,"status":"ok"}`+"\n"; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

// A value that JSON cannot encode used to answer 200 with an empty body: the
// encoder fails before it writes anything, and the handler returns without a
// status. A THOR time outside the years 0 to 9999 once did this to
// GET /api/ingest.
func TestWriteJSONAnswersServerErrorWhenEncodingFails(t *testing.T) {
	for _, test := range []struct {
		name  string
		value any
	}{
		{"NaN", map[string]float64{"score": math.NaN()}},
		{"infinity", []float64{math.Inf(1)}},
		{"time after the year 9999", map[string]time.Time{"ts": time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}},
		{"unsupported type", map[string]any{"value": make(chan int)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeJSON(response, test.value)
			if response.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body=%q", response.Code, response.Body.String())
			}
			if got := response.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var body struct {
				Error string `json:"error"`
			}
			// The encoder's text is nothing an analyst can act on. writeJSON logs
			// it.
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error != "Failed to encode response" {
				t.Errorf("body = %q, want the JSON error %q (decode error %v)", response.Body.String(), "Failed to encode response", err)
			}
		})
	}
}

// discardResponseWriter drops the body, so a benchmark measures the encoding
// and not a recorder's growing buffer.
type discardResponseWriter struct{ header http.Header }

func (w discardResponseWriter) Header() http.Header         { return w.header }
func (w discardResponseWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w discardResponseWriter) WriteHeader(int)             {}

// BenchmarkWriteJSONEventsPage writes a page of the largest size that
// GET /api/events serves (limit=2000):
//
//	go test ./internal/server -run '^$' -bench WriteJSONEventsPage -benchmem -count 10
func BenchmarkWriteJSONEventsPage(b *testing.B) {
	page := &storage.EventsResult{Events: make([]storage.EventRow, 2000), Total: 250000, HasMore: true}
	start := time.Date(2026, 3, 14, 3, 22, 0, 0, time.UTC)
	for i := range page.Events {
		path := fmt.Sprintf(`C:\Users\analyst\AppData\Local\Temp\sample-%04d.exe`, i)
		page.Events[i] = storage.EventRow{
			EventID: fmt.Sprintf("%064x", i), ObjectID: fmt.Sprintf("object-%d", i),
			Ts: start.Add(time.Duration(i) * time.Second), TsPrecision: "nanosecond", TimeKind: "MODIFIED",
			TimeBasis: "occurrence", ObjectType: "file", Title: "File " + path, Entity: path,
			Score: 75, Hostname: "HOST-A", Level: "Warning", Module: "Filescan", ScanID: "scan-1",
			RecordKind: "finding", SourceFile: "thor.jsonl", SourceLine: int64(i + 1), Tags: []string{"suspicious"},
		}
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		b.Fatal(err)
	}
	w := discardResponseWriter{header: make(http.Header)}
	b.SetBytes(int64(len(encoded)))
	b.ReportAllocs()
	for b.Loop() {
		writeJSON(w, page)
	}
}
