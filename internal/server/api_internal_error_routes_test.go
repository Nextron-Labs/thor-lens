package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests fail what each handler group reads or writes, behind the real
// routes. A 500 says what failed in the analyst's words and, when the analyst
// can fix the cause, why. The driver's text stays out of the answer and goes
// to the server log, with the request, on exactly one line.

// closedStoreText is what the driver says about a store that has been closed.
const closedStoreText = "database is closed"

// missingPathText is part of what the system says about a file or folder
// that does not exist: Windows names the file or the path.
func missingPathText() string {
	if runtime.GOOS == "windows" {
		return "The system cannot find the"
	}
	return "no such file"
}

// internalErrorRoute is one request that fails on the server side. {event} in
// the target or body stands for an event of the case, and want is the whole
// message of the answer.
type internalErrorRoute struct {
	method, target, body string
	want                 string
}

// requireInternalErrors sends the requests and expects each to answer 500 with
// its message and to log one error line that has the request and logged.
func requireInternalErrors(t *testing.T, routes http.Handler, eventID, logged string, requests []internalErrorRoute) {
	t.Helper()
	logs := captureLog(t)
	for _, route := range requests {
		target := strings.ReplaceAll(route.target, "{event}", eventID)
		request := httptest.NewRequest(route.method, target, strings.NewReader(strings.ReplaceAll(route.body, "{event}", eventID)))
		request.Header.Set(setupRequestHeader, "1")
		logs.Reset()
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		what := route.method + " " + route.target

		var answer struct {
			Error string `json:"error"`
		}
		if response.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500; body=%s", what, response.Code, response.Body.String())
		} else if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Errorf("%s: body = %q, want a JSON error (decode error %v)", what, response.Body.String(), err)
		} else if answer.Error != route.want {
			t.Errorf("%s: error = %q, want %q", what, answer.Error, route.want)
		}
		requireOneRequestLogLine(t, what, logs, route.method, request.URL, logged)
	}
}

// requireOneRequestLogLine expects one line at level error that names the
// request and has logged in its error field. Warnings about something else
// that the request met are not counted.
func requireOneRequestLogLine(t *testing.T, what string, logs *bytes.Buffer, method string, target *url.URL, logged string) {
	t.Helper()
	var found []string
	for _, text := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var line struct {
			Level string `json:"level"`
		}
		if err := json.Unmarshal([]byte(text), &line); err == nil && line.Level == "error" {
			found = append(found, text)
		}
	}
	if len(found) != 1 {
		t.Errorf("%s: %d error log lines, want 1; log=%s", what, len(found), logs.String())
		return
	}
	var line struct {
		Method  string `json:"method"`
		Path    string `json:"path"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(found[0]), &line); err != nil {
		t.Errorf("%s: log line %q: %v", what, found[0], err)
		return
	}
	if line.Method != method || line.Path != target.Path || !strings.Contains(line.Error, logged) || line.Message == "" {
		t.Errorf("%s: log line = %s, want method %s, path %s, a message and an error with %q", what, found[0], method, target.Path, logged)
	}
}

// renameAnnotationsTable makes the case's annotations store fail for one table
// while the rest of it keeps working.
func renameAnnotationsTable(t *testing.T, caseDir, table string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "annotations.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("ALTER TABLE " + table + " RENAME TO " + table + "_gone"); err != nil {
		t.Fatal(err)
	}
}

func TestInternalErrorsOfTheCaseAPI(t *testing.T) {
	closeQuery := func(t *testing.T, handler *APIHandler) {
		if err := handler.query.Close(); err != nil {
			t.Fatal(err)
		}
	}
	closeAnnotations := func(t *testing.T, handler *APIHandler) {
		if err := handler.annotations.Close(); err != nil {
			t.Fatal(err)
		}
	}
	damageEvidence := func(t *testing.T, handler *APIHandler) {
		for _, path := range caseParquetFiles(t, handler.caseDir) {
			if err := os.WriteFile(path, []byte("not a parquet file"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, group := range []struct {
		name     string
		fail     func(t *testing.T, handler *APIHandler)
		logged   string
		requests []internalErrorRoute
	}{
		{
			name:   "counts and histograms",
			fail:   closeQuery,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/time-kinds", want: "Failed to count events by time kind"},
				{method: http.MethodGet, target: "/api/hostname-counts", want: "Failed to count events by host"},
				{method: http.MethodGet, target: "/api/filtered-counts", want: "Failed to count the filtered events"},
				{method: http.MethodGet, target: "/api/buckets?bucket=hour", want: "Failed to load the timeline histogram"},
				{method: http.MethodGet, target: "/api/buckets-by-type?bucket=hour", want: "Failed to load the timeline histogram"},
				{method: http.MethodGet, target: "/api/buckets-by-score?bucket=hour", want: "Failed to load the timeline histogram"},
				{method: http.MethodGet, target: "/api/event/{event}", want: "Failed to load event"},
				{method: http.MethodGet, target: "/api/exclusion-filters/preview?pattern=svchost.exe", want: "Failed to count the rows the pattern hides"},
				{method: http.MethodGet, target: "/api/exclusion-filters/hidden", want: "Failed to count the rows the exclusion filters hide"},
			},
		},
		{
			name:   "damaged evidence",
			fail:   damageEvidence,
			logged: "No magic bytes",
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/time-kinds", want: "Failed to count events by time kind: a case evidence file cannot be read"},
				{method: http.MethodGet, target: "/api/event/{event}", want: "Failed to load event: a case evidence file cannot be read"},
			},
		},
		{
			name:   "tags",
			fail:   closeAnnotations,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/event/{event}/tags", want: "Failed to load event tags"},
				{method: http.MethodPost, target: "/api/event/{event}/tags", body: `{"tag":"reviewed"}`, want: "Failed to add tag"},
				{method: http.MethodDelete, target: "/api/event/{event}/tags/reviewed", want: "Failed to remove tag"},
				{method: http.MethodGet, target: "/api/tags", want: "Failed to load tags"},
				{method: http.MethodDelete, target: "/api/tags", want: "Failed to clear tags"},
			},
		},
		{
			name:   "case disposition",
			fail:   closeAnnotations,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodPut, target: "/api/event/{event}/case-disposition", body: `{"disposition":"dismissed","reason":"duplicate"}`, want: "Failed to dismiss event"},
				{method: http.MethodDelete, target: "/api/event/{event}/case-disposition", want: "Failed to restore event"},
				{method: http.MethodPost, target: "/api/case-dispositions", body: `{"decisions":[{"disposition":"dismissed","reason":"duplicate","event_ids":["{event}"]}]}`, want: "Failed to save the case decisions"},
			},
		},
		{
			name:   "comments and bookmarks",
			fail:   closeAnnotations,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/event/{event}/comments", want: "Failed to load event comments"},
				{method: http.MethodPost, target: "/api/event/{event}/comments", body: `{"comment":"seen"}`, want: "Failed to add comment"},
				{method: http.MethodPut, target: "/api/event/{event}/bookmark", body: `{"label":"seen"}`, want: "Failed to set bookmark"},
				{method: http.MethodDelete, target: "/api/event/{event}/bookmark", want: "Failed to remove bookmark"},
			},
		},
		{
			name: "selections",
			fail: func(t *testing.T, handler *APIHandler) {
				// The selection's check passes and the request fails after it.
				if _, err := handler.annotations.CreateSelection("suspects"); err != nil {
					t.Fatal(err)
				}
				renameAnnotationsTable(t, handler.caseDir, "selection_events")
			},
			logged: "no such table",
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/selections/1/events", want: "Failed to load selection events"},
				{method: http.MethodPost, target: "/api/selections/1/events", body: `{"event_id":"{event}"}`, want: "Failed to add event to selection"},
				{method: http.MethodDelete, target: "/api/selections/1/events/{event}", want: "Failed to remove event from selection"},
			},
		},
		{
			name:   "selection list",
			fail:   closeAnnotations,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/selections", want: "Failed to load selections"},
				{method: http.MethodPost, target: "/api/selections", body: `{"name":"suspects"}`, want: "Failed to create selection"},
			},
		},
		{
			name:   "exclusion filters",
			fail:   closeAnnotations,
			logged: closedStoreText,
			requests: []internalErrorRoute{
				{method: http.MethodGet, target: "/api/exclusion-filters", want: "Failed to load exclusion filters"},
				{method: http.MethodPost, target: "/api/exclusion-filters", body: `{"pattern":"svchost.exe"}`, want: "Failed to add exclusion filter"},
				{method: http.MethodDelete, target: "/api/exclusion-filters/1", want: "Failed to remove exclusion filter"},
				{method: http.MethodGet, target: "/api/exclusion-filters/hidden", want: "Failed to load exclusion filters"},
			},
		},
		{
			name: "UI configuration",
			fail: func(t *testing.T, handler *APIHandler) {
				// Windows deletes no file that a store holds open.
				closeQuery(t, handler)
				closeAnnotations(t, handler)
				if err := os.RemoveAll(handler.caseDir); err != nil {
					t.Fatal(err)
				}
			},
			logged: missingPathText(),
			requests: []internalErrorRoute{
				{method: http.MethodPost, target: "/api/config", body: `{}`, want: "Failed to save UI configuration: a file or folder is missing"},
			},
		},
	} {
		t.Run(group.name, func(t *testing.T) {
			handler, routes, eventIDs := newRouteTestServer(t)
			group.fail(t, handler)
			requireInternalErrors(t, routes, eventIDs[0], group.logged, group.requests)
		})
	}
}

func TestInternalErrorsOfTheAgentAPI(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	scenarioDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(scenarioDir, "mission.yaml"), []byte(testMissionScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	// A directory passes the scenario path checks and fails on the file calls.
	if err := os.Mkdir(filepath.Join(scenarioDir, "folder.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	handler := newAPIContractHandler(t)
	service, err := NewAgentService(handler.caseDir, scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetMCPServerURL("http://127.0.0.1:1/mcp")
	service.SetAssessmentStore(handler.annotations)
	handler.agentService = service
	routes := http.NewServeMux()
	registerCaseAPIRoutes(routes, handler, true)

	content, err := json.Marshal(map[string]string{"content": testMissionScenario})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("scenario files", func(t *testing.T) {
		// Windows refuses to replace a folder with a file as access denied,
		// which the answer names.
		saveFailed := "Failed to save scenario"
		if runtime.GOOS == "windows" {
			saveFailed += ": permission denied"
		}
		requireInternalErrors(t, routes, "", "folder.yaml", []internalErrorRoute{
			{method: http.MethodGet, target: "/api/agents/scenarios/content?path=folder.yaml", want: "Failed to read scenario"},
			{method: http.MethodPut, target: "/api/agents/scenarios/content?path=folder.yaml", body: string(content), want: saveFailed},
		})
	})

	t.Run("configuration file", func(t *testing.T) {
		// A file where the configuration's directory belongs. No driver is
		// involved and the file is the analyst's: the answer keeps the reason.
		if err := os.WriteFile("config", nil, 0o644); err != nil {
			t.Fatal(err)
		}
		// ENOTDIR is "not a directory", on Windows "The system cannot find
		// the path specified."
		requireInternalErrors(t, routes, "", "config", []internalErrorRoute{
			{method: http.MethodPost, target: "/api/agents/config", body: `{}`, want: "Failed to save agent configuration: failed to create config directory: mkdir config: " + syscall.ENOTDIR.Error()},
		})
		if err := os.Remove("config"); err != nil {
			t.Fatal(err)
		}
	})

	// A stored file that does not load is the analyst's to fix: the answer
	// keeps the file and what is wrong with it.
	t.Run("stored configuration that does not load", func(t *testing.T) {
		path := getConfigPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("llm:\n  timeout_seconds: 99999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(filepath.Dir(path))
		want := "Failed to load config: " + path + ": invalid agent config: llm.timeout_seconds must be between 1 and 3600"
		requireInternalErrors(t, routes, "", "timeout_seconds", []internalErrorRoute{
			{method: http.MethodPost, target: "/api/agents/runs", body: `{"scenario_path":"mission.yaml","dry_run":true}`, want: want},
			{method: http.MethodPost, target: "/api/agents/runs/batch", body: `{"scenario_paths":["mission.yaml"],"dry_run":true}`, want: want},
		})
	})

	t.Run("run annotations", func(t *testing.T) {
		if err := service.statusStore.CreateRun("run-1", "Scenario", "mission.yaml", false); err != nil {
			t.Fatal(err)
		}
		renameAnnotationsTable(t, handler.caseDir, "annotation_provenance")
		requireInternalErrors(t, routes, "", "no such table", []internalErrorRoute{
			{method: http.MethodGet, target: "/api/agents/runs/run-1/annotations", want: "Failed to load agent run annotations"},
		})
	})

	t.Run("run history", func(t *testing.T) {
		writeAgentConfigFile(t, startableAgentConfigYAML)
		if err := service.statusStore.Close(); err != nil {
			t.Fatal(err)
		}
		requireInternalErrors(t, routes, "", closedStoreText, []internalErrorRoute{
			{method: http.MethodGet, target: "/api/agents/runs", want: "Failed to list agent runs"},
			{method: http.MethodGet, target: "/api/agents/runs/run-1", want: "Failed to load agent run"},
			{method: http.MethodGet, target: "/api/agents/runs/run-1/thinking", want: "Failed to load agent run thinking"},
			{method: http.MethodGet, target: "/api/agents/runs/run-1/steps", want: "Failed to load agent run"},
			{method: http.MethodGet, target: "/api/agents/runs/run-1/stats", want: "Failed to load agent run statistics"},
			{method: http.MethodGet, target: "/api/agents/runs/run-1/annotations", want: "Failed to load agent run"},
			{method: http.MethodPost, target: "/api/agents/runs/run-1/revert-annotations", want: "Failed to undo agent run annotations"},
			{method: http.MethodPost, target: "/api/agents/runs/run-1/stop", want: "Failed to stop agent run"},
			{method: http.MethodDelete, target: "/api/agents/runs/run-1", want: "Failed to delete agent run"},
			{method: http.MethodPost, target: "/api/agents/runs", body: `{"scenario_path":"mission.yaml","dry_run":true}`, want: "Failed to start agent run"},
			{method: http.MethodPost, target: "/api/agents/runs/batch", body: `{"scenario_paths":["mission.yaml"],"dry_run":true}`, want: "Failed to start agent runs"},
		})
	})
}

func TestInternalErrorsOfTheCaseRoutes(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	damaged := importServiceCaseFixture(t, casesDir, "damaged-case")
	if err := os.WriteFile(filepath.Join(damaged, "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A database that a newer build wrote: only the analyst can solve this, and
	// the reason says how.
	newer := importServiceCaseFixture(t, casesDir, "newer-case")
	db, err := sql.Open("sqlite3", filepath.Join(newer, "annotations.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version = 9999"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, newerErr := storage.NewAnnotationsStore(newer)
	if newerErr == nil {
		t.Fatal("NewAnnotationsStore() opened a database of a newer schema")
	}

	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := serviceCaseRoutes(host)

	t.Run("activation", func(t *testing.T) {
		requireInternalErrors(t, routes, "", "unexpected end of JSON input", []internalErrorRoute{
			{method: http.MethodPost, target: "/api/cases/damaged-case/activate", want: "could not open case damaged-case: a case file is damaged"},
		})
		requireInternalErrors(t, routes, "", "schema version", []internalErrorRoute{
			{method: http.MethodPost, target: "/api/cases/newer-case/activate", want: "could not open case newer-case: " + newerErr.Error()},
		})
	})

	t.Run("cases directory", func(t *testing.T) {
		if err := os.RemoveAll(casesDir); err != nil {
			t.Fatal(err)
		}
		requireInternalErrors(t, routes, "", missingPathText(), []internalErrorRoute{
			{method: http.MethodGet, target: "/api/cases", want: "could not open cases directory: a file or folder is missing"},
		})
		// A file where the cases directory belongs fails the check of a case
		// with something else than a missing path.
		if err := os.WriteFile(casesDir, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		requireInternalErrors(t, routes, "", "not a directory", []internalErrorRoute{
			{method: http.MethodPost, target: "/api/cases/any-case/activate", want: "could not inspect case"},
		})
	})
}
