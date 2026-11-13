package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The embedded UI has no client-side router, so the real route table serves
// the document at "/" and answers every other missing file with a plain 404.
// The document is the UI build's index, or the placeholder page in a test
// binary built without the UI; the test holds for both.
// Unknown /api paths never fall back to the UI document: the mux sends them to
// the case API, and only a percent-encoded slash (/api%2Fx), which the mux does
// not route to /api/, reaches the static handler's JSON guard.
func TestRegisterRoutesServesEmbeddedUIWithoutSPAFallback(t *testing.T) {
	_, handler := newSetupTestHost(t)

	index := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	if index.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d; body=%s", index.Code, http.StatusOK, index.Body.String())
	}
	ui, _, err := webUI(staticFS)
	if err != nil {
		t.Fatalf("webUI() error = %v", err)
	}
	wantIndex, err := fs.ReadFile(ui, "index.html")
	if err != nil {
		t.Fatalf("read the embedded UI document: %v", err)
	}
	if body := index.Body.String(); body != string(wantIndex) {
		t.Fatalf("GET / body = %q, want the embedded UI document", body)
	}

	missingAsset := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if missingAsset.Code != http.StatusNotFound {
		t.Fatalf("GET /assets/missing.js status = %d, want %d; body=%s", missingAsset.Code, http.StatusNotFound, missingAsset.Body.String())
	}
	if body := missingAsset.Body.String(); strings.Contains(body, "<html") {
		t.Fatalf("GET /assets/missing.js body = %q, want no UI document", body)
	}

	missingAPI := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/missing", nil))
	if missingAPI.Code != http.StatusConflict {
		t.Fatalf("GET /api/missing status = %d, want %d without an active case; body=%s", missingAPI.Code, http.StatusConflict, missingAPI.Body.String())
	}
	if contentType := missingAPI.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("GET /api/missing Content-Type = %q, want application/json", contentType)
	}
	if body := missingAPI.Body.String(); !strings.Contains(body, "no case is active") || strings.Contains(body, "<html") {
		t.Fatalf("GET /api/missing body = %q, want the JSON no-case error without UI HTML", body)
	}

	encodedAPI := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api%2Fmissing", nil))
	if encodedAPI.Code != http.StatusNotFound {
		t.Fatalf("GET /api%%2Fmissing status = %d, want %d; body=%s", encodedAPI.Code, http.StatusNotFound, encodedAPI.Body.String())
	}
	if contentType := encodedAPI.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("GET /api%%2Fmissing Content-Type = %q, want application/json", contentType)
	}
	if body := encodedAPI.Body.String(); !strings.Contains(body, "API endpoint not found") || strings.Contains(body, "<html") {
		t.Fatalf("GET /api%%2Fmissing body = %q, want the JSON API error without UI HTML", body)
	}
}
