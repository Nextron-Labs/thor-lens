package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// requireConfigRefusal expects POST /api/config with body to answer 400 with
// an error that starts with prefix, and the saved config to stay want.
func requireConfigRefusal(t *testing.T, routes http.Handler, body, prefix string, want config.UIConfig) {
	t.Helper()
	recorder := routeResponse(t, routes, http.MethodPost, "/api/config", body)
	var decoded struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &decoded)
	if recorder.Code != http.StatusBadRequest || !strings.HasPrefix(decoded.Error, prefix) {
		t.Fatalf("POST /api/config %s: status = %d, error = %q; want 400 and an error starting %q", body, recorder.Code, decoded.Error, prefix)
	}
	requireUIConfig(t, routes, want)
}

// The web UI sends the saved bounds with every timeline query. A bound that
// the stored event times cannot hold, or a minimum after the maximum, failed
// every list, count and histogram of the case, so a save refuses them and
// keeps the saved config.
func TestSetConfigRejectsBoundsTheTimelineCannotApply(t *testing.T) {
	_, routes := newConfigRouteTestServer(t)
	saved := config.UIConfig{TimelineMinDate: "2015-06-01T00:00:00Z", TimelineFutureDays: 30}
	requireRouteOK(t, routes, http.MethodPost, "/api/config", `{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":30}`, nil)
	for _, test := range []struct{ name, body, prefix string }{
		{"minimum before 1677", `{"timeline_min_date":"1601-01-01T00:00:00Z","timeline_future_days":7}`,
			"timeline_min_date must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"minimum after 2262", `{"timeline_min_date":"2300-01-01T00:00:00Z","timeline_future_days":-1}`,
			"timeline_min_date must be between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"},
		{"unreadable minimum", `{"timeline_min_date":"yesterday","timeline_future_days":7}`,
			"timeline_min_date must be an ISO 8601 timestamp"},
		{"maximum after 2262", `{"timeline_min_date":"","timeline_future_days":100000000}`,
			"timeline_future_days must be -1 (no maximum) or between 0 and "},
		{"negative future days other than -1", `{"timeline_min_date":"","timeline_future_days":-2}`,
			"timeline_future_days must be -1 (no maximum) or between 0 and "},
		{"minimum after the maximum", `{"timeline_min_date":"2200-01-01T00:00:00Z","timeline_future_days":7}`,
			"timeline_min_date must not be after the timeline maximum, today plus timeline_future_days ("},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireConfigRefusal(t, routes, test.body, test.prefix, saved)
		})
	}
}

// What the Settings dialog saves stays accepted: a date, no minimum, and no
// maximum (-1) after "Reset time window".
func TestSetConfigAcceptsTheSettingsDialogValues(t *testing.T) {
	_, routes := newConfigRouteTestServer(t)
	for _, want := range []config.UIConfig{
		{TimelineMinDate: "1677-09-22T00:00:00Z", TimelineFutureDays: 365},
		{TimelineMinDate: "", TimelineFutureDays: -1},
		{TimelineMinDate: "2026-01-01T00:00:00Z", TimelineFutureDays: 0},
	} {
		body, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		requireRouteOK(t, routes, http.MethodPost, "/api/config", string(body), nil)
		requireUIConfig(t, routes, want)
	}
}

// A version without these checks saved bounds that break the timeline. Reading
// such a config gives values the timeline can apply, so the case works again,
// and leaves the file for the next save to replace.
func TestGetConfigRepairsStoredBoundsTheTimelineCannotApply(t *testing.T) {
	for _, test := range []struct {
		name, stored string
		want         config.UIConfig
	}{
		{"a minimum before 1677 moves to the earliest storable time",
			`{"timeline_min_date":"1601-01-01T00:00:00Z","timeline_future_days":7}`,
			config.UIConfig{TimelineMinDate: "1677-09-22T00:00:00Z", TimelineFutureDays: 7}},
		{"an unreadable minimum becomes the default",
			`{"timeline_min_date":"yesterday","timeline_future_days":7}`,
			config.UIConfig{TimelineMinDate: "2000-01-01T00:00:00Z", TimelineFutureDays: 7}},
		{"negative future days mean no maximum",
			`{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":-5}`,
			config.UIConfig{TimelineMinDate: "2015-06-01T00:00:00Z", TimelineFutureDays: -1}},
		{"a minimum after the maximum becomes the default",
			`{"timeline_min_date":"2200-01-01T00:00:00Z","timeline_future_days":7}`,
			config.UIConfig{TimelineMinDate: "2000-01-01T00:00:00Z", TimelineFutureDays: 7}},
		{"valid settings stay",
			`{"timeline_min_date":"2015-06-01T00:00:00Z","timeline_future_days":30}`,
			config.UIConfig{TimelineMinDate: "2015-06-01T00:00:00Z", TimelineFutureDays: 30}},
		{"no minimum and no maximum stay",
			`{"timeline_min_date":"","timeline_future_days":-1}`,
			config.UIConfig{TimelineMinDate: "", TimelineFutureDays: -1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir, routes := newConfigRouteTestServer(t)
			path := filepath.Join(caseDir, "ui_config.json")
			if err := os.WriteFile(path, []byte(test.stored), 0o600); err != nil {
				t.Fatal(err)
			}
			requireUIConfig(t, routes, test.want)
			if data, err := os.ReadFile(path); err != nil || string(data) != test.stored {
				t.Fatalf("ui_config.json = %q, %v; want it unchanged", data, err)
			}
		})
	}
}

// Too many future days become the most that keep the maximum storable.
func TestGetConfigLimitsStoredFutureDays(t *testing.T) {
	caseDir, routes := newConfigRouteTestServer(t)
	if err := os.WriteFile(filepath.Join(caseDir, "ui_config.json"),
		[]byte(`{"timeline_min_date":"2000-01-01T00:00:00Z","timeline_future_days":100000000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var got config.UIConfig
	requireRouteOK(t, routes, http.MethodGet, "/api/config", "", &got)
	latest := time.Date(2262, 4, 11, 23, 47, 16, 0, time.UTC)
	// The request ran a moment before now.
	now := time.Now().Add(-time.Minute)
	if got.TimelineMinDate != "2000-01-01T00:00:00Z" || got.TimelineFutureDays <= 0 ||
		now.AddDate(0, 0, got.TimelineFutureDays).After(latest) || !now.AddDate(0, 0, got.TimelineFutureDays+2).After(latest) {
		t.Fatalf("GET /api/config = %+v; want the most future days that end before %s", got, latest)
	}
}
