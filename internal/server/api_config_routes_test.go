package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/config"
)

// newConfigRouteTestServer returns the case API routes for a case directory
// that holds nothing else: the config routes read and write only
// ui_config.json.
func newConfigRouteTestServer(t *testing.T) (string, http.Handler) {
	t.Helper()
	caseDir := t.TempDir()
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, NewAPIHandler(nil, nil, caseDir, nil), false)
	return caseDir, mux
}

func requireUIConfig(t *testing.T, routes http.Handler, want config.UIConfig) {
	t.Helper()
	var got config.UIConfig
	requireRouteOK(t, routes, http.MethodGet, "/api/config", "", &got)
	if got != want {
		t.Fatalf("GET /api/config = %+v, want %+v", got, want)
	}
}

func TestConfigRoutesRoundTripTheUIConfig(t *testing.T) {
	caseDir, routes := newConfigRouteTestServer(t)
	requireUIConfig(t, routes, config.UIConfig{TimelineMinDate: "2000-01-01T00:00:00Z", TimelineFutureDays: 7})

	var status map[string]string
	requireRouteOK(t, routes, http.MethodPost, "/api/config",
		`{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":30}`, &status)
	if status["status"] != "ok" {
		t.Fatalf("POST /api/config = %v, want status ok", status)
	}
	want := config.UIConfig{TimelineMinDate: "2015-06-01T00:00:00Z", TimelineFutureDays: 30}
	requireUIConfig(t, routes, want)
	if saved := config.LoadUIConfig(caseDir); saved != want {
		t.Fatalf("ui_config.json = %+v, want %+v", saved, want)
	}
}

// A rejected request leaves the saved config as it was.
func TestSetConfigRejectsInvalidBodies(t *testing.T) {
	_, routes := newConfigRouteTestServer(t)
	saved := `{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":30}`
	requireRouteOK(t, routes, http.MethodPost, "/api/config", saved, nil)
	for _, test := range []struct{ name, body string }{
		{"unknown field", `{"timeline_min_date":"2020-01-01T00:00:00Z","timeline_future_days":1,"theme":"dark"}`},
		{"wrong type", `{"timeline_min_date":"2020-01-01T00:00:00Z","timeline_future_days":"1"}`},
		{"malformed JSON", `{"timeline_min_date":`},
		{"second JSON value", saved + saved},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodPost, "/api/config", test.body, http.StatusBadRequest, "Invalid request body")
			requireUIConfig(t, routes, config.UIConfig{TimelineMinDate: "2015-06-01T00:00:00Z", TimelineFutureDays: 30})
		})
	}
}

func TestSetConfigReportsAWriteFailure(t *testing.T) {
	caseDir, routes := newConfigRouteTestServer(t)
	if err := os.Mkdir(filepath.Join(caseDir, "ui_config.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	recorder := routeResponse(t, routes, http.MethodPost, "/api/config",
		`{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":30}`)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", recorder.Code, recorder.Body.String())
	}
	requireUIConfig(t, routes, config.DefaultUIConfig())
}

func TestGetConfigFallsBackToDefaultsForAnUnreadableFile(t *testing.T) {
	caseDir, routes := newConfigRouteTestServer(t)
	if err := os.WriteFile(filepath.Join(caseDir, "ui_config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireUIConfig(t, routes, config.DefaultUIConfig())
}
