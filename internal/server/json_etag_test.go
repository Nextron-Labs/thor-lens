package server

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A value that JSON cannot encode answers 500 with a JSON error, like
// writeJSON, and names no answer with an ETag, even for an If-None-Match of *.
func TestWriteJSONWithETagAnswersServerErrorWhenEncodingFails(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/ingest", nil)
	request.Header.Set("If-None-Match", "*")
	response := httptest.NewRecorder()
	writeJSONWithETag(response, request, map[string]float64{"score": math.NaN()})
	if response.Code != http.StatusInternalServerError || response.Header().Get("ETag") != "" {
		t.Fatalf("status = %d with ETag %q, want 500 without an ETag; body=%q",
			response.Code, response.Header().Get("ETag"), response.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error == "" {
		t.Errorf("body = %q, want a JSON error (decode error %v)", response.Body.String(), err)
	}
}
