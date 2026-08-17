package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSPAHandlerRejectsUnknownAPIRoute(t *testing.T) {
	handler := newTestSPAHandler(t)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/missing", nil))

	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusNotFound, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
	if body := response.Body.String(); !strings.Contains(body, "API endpoint not found") || strings.Contains(body, "<html") {
		t.Fatalf("body = %q, want JSON API error without SPA HTML", body)
	}
}

func TestSPAHandlerStillServesIndexAtRoot(t *testing.T) {
	handler := newTestSPAHandler(t)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if body := response.Body.String(); !strings.Contains(body, "THOR Lens test UI") {
		t.Fatalf("body = %q, want SPA index", body)
	}
}

func newTestSPAHandler(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(dir, "index.html"),
		[]byte("<!doctype html><title>THOR Lens test UI</title>"),
		0o600,
	); err != nil {
		t.Fatalf("write index fixture: %v", err)
	}
	return rejectUnknownAPIPaths(spaHandler(http.Dir(dir)))
}
