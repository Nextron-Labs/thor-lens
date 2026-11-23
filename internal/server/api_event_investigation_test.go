package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/scenarios"
)

// investigationAudit is a process with an owner, an image three folders deep
// and a rule that matched it, and a file without any of the three.
const investigationAudit = `{"id":"p-test","object":{"type":"process","pid":40,"name":"test.exe","command":"test.exe","owner":"HOST\\wpadmin","image":{"type":"file","path":"C:\\xampp\\htdocs\\plugins\\test.exe"},"parent_info":{"pid":0,"exe":"","command":""},"tree":["C:\\xampp\\htdocs\\plugins\\test.exe"],"created":"2026-08-03T18:04:00Z"},"timestamps":{"CREATED":"2026-08-03T18:04:00Z"},"reasons":[{"type":"reason","summary":"YARA rule matched","signature":{"kind":"yara","rule_name":"SUSP_Shellcode_Test","score":80,"origin":"internal"},"matched":null}],"references":null}
{"id":"f-root","object":{"type":"file","path":"C:\\pagefile.sys"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}
`

func TestEventInvestigationLiteralsOfAnEvent(t *testing.T) {
	for raw, want := range map[string]string{
		`{"owner":"HOST\\wpadmin"}`:                          "wpadmin",
		`{"user":"vboxuser"}`:                                "vboxuser",
		`{"run_as_user":"postgres"}`:                         "postgres",
		`{"permissions":{"owner":"WIN\\bob2"}}`:              "bob2",
		`{"owner":"NT AUTHORITY\\SYSTEM","user":"realuser"}`: "realuser",
		// Accounts that say nothing about who acted, a name too short to be
		// a lead, a field of another type, and no JSON at all.
		`{"owner":"NT AUTHORITY\\SYSTEM"}`:                         "",
		`{"permissions":{"owner":"NT SERVICE\\TrustedInstaller"}}`: "",
		`{"owner":"root"}`:                                         "",
		`{"owner":"bob"}`:                                          "",
		`{"owner":7}`:                                              "",
		`not json`:                                                 "",
	} {
		if got := eventAccount(raw); got != want {
			t.Errorf("eventAccount(%s) = %q, want %q", raw, got, want)
		}
	}

	rules := eventRules(`[{"signature":{"rule_name":"SUSP_A"}},{"signature":{"rule_name":" susp_a "}},{"signature":{}},{"signature":{"rule_name":"abc"}},{"summary":"no signature"},{"signature":{"rule_name":"HKTL_B"}}]`)
	if !reflect.DeepEqual(rules, []string{"SUSP_A", "HKTL_B"}) {
		t.Errorf("eventRules() = %q", rules)
	}
	if eventRules("null") != nil || eventRules("") != nil {
		t.Error("an event without reasons has rules")
	}

	for path, want := range map[string]string{
		`C:\xampp\htdocs\plugins\test.exe`:  `C:\xampp\htdocs\plugins\`,
		`C:\Windows\Temp\x.exe`:             `C:\Windows\Temp\`,
		`/var/www/html/shell.php`:           `/var/www/html/`,
		`/opt/tool/run`:                     `/opt/tool/`,
		`C:\Windows\System32\drivers\x.sys`: `C:\Windows\System32\drivers\`,
		// The folder is a drive, the root, or directly below them, or holds
		// the programs of the system.
		`C:\WINDOWS\system32\cmd.exe`: "",
		`C:\Windows\SysWOW64\cmd.exe`: "",
		`/usr/bin/bash`:               "",
		`C:\Windows\explorer.exe`:     "",
		`C:\pagefile.sys`:             "",
		`C:`:                          "",
		`/etc/passwd`:                 "",
		`/vmlinuz`:                    "",
	} {
		if got := eventFolder(path); got != want {
			t.Errorf("eventFolder(%s) = %q, want %q", path, got, want)
		}
	}
}

// newInvestigationHandler returns a handler on investigationAudit whose agent
// service has the built-in event investigation scenario and an ordinary one.
func newInvestigationHandler(t *testing.T) (*APIHandler, *AgentService) {
	t.Helper()
	handler := newReferenceTargetTestHandler(t, investigationAudit)
	scenarioDir := t.TempDir()
	builtIn, err := scenarios.BuiltIn.ReadFile(eventInvestigationScenarioPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(scenarioDir, builtInScenarioDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		eventInvestigationScenarioPath: string(builtIn),
		"plain.yaml":                   lifecycleScenario,
	} {
		if err := os.WriteFile(filepath.Join(scenarioDir, filepath.FromSlash(name)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	service, err := NewAgentService(t.TempDir(), scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetMCPServerURL("http://127.0.0.1:1/mcp")
	handler.agentService = service
	return handler, service
}

func requestInvestigation(handler *APIHandler, eventID string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/event/{id}/investigation", handler.HandleEventInvestigation)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/event/"+eventID+"/investigation", nil))
	return response
}

func TestHandleEventInvestigationSaysWhatWouldBeSearched(t *testing.T) {
	handler, _ := newInvestigationHandler(t)

	response := requestInvestigation(handler, processTreeEventID(t, handler, "p-test"))
	var preview eventInvestigationResponse
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	want := []eventInvestigationDimension{
		{ID: "folder", Label: "Same folder", Value: `C:\xampp\htdocs\plugins\`, Available: true},
		{ID: "user", Label: "Same account", Value: "wpadmin", Available: true},
		{ID: "rule", Label: "Same rule", Value: "SUSP_Shellcode_Test", Available: true},
	}
	if !preview.Available || preview.Reason != "" || preview.ScenarioPath != "built-in/event-investigation.yaml" || preview.Quota != 10 || !reflect.DeepEqual(preview.Dimensions, want) {
		t.Fatalf("preview = %+v", preview)
	}

	// A file directly below its drive, without an owner or a rule: every
	// dimension is listed and none is available.
	response = requestInvestigation(handler, processTreeEventID(t, handler, "f-root"))
	var bare eventInvestigationResponse
	if err := json.Unmarshal(response.Body.Bytes(), &bare); err != nil || len(bare.Dimensions) != 3 {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	for _, dimension := range bare.Dimensions {
		if dimension.Available || dimension.Value != "" {
			t.Errorf("dimension of a bare file = %+v", dimension)
		}
	}
	if !bare.Available {
		t.Errorf("a bare event cannot be investigated: %+v", bare)
	}

	if response = requestInvestigation(handler, "0000000000000000"); response.Code != http.StatusNotFound {
		t.Fatalf("unknown event: status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestHandleEventInvestigationSaysWhyItCannotStart(t *testing.T) {
	handler, service := newInvestigationHandler(t)
	eventID := processTreeEventID(t, handler, "p-test")
	reason := func() string {
		t.Helper()
		var preview eventInvestigationResponse
		response := requestInvestigation(handler, eventID)
		if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || preview.Available {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		return preview.Reason
	}

	scenarioFile := filepath.Join(service.scenarioDir, filepath.FromSlash(eventInvestigationScenarioPath))
	if err := os.WriteFile(scenarioFile, []byte(lifecycleScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := reason(); !strings.Contains(got, "does not start from an event") {
		t.Errorf("ordinary scenario in its place: reason = %q", got)
	}
	if err := os.Remove(scenarioFile); err != nil {
		t.Fatal(err)
	}
	if got := reason(); !strings.Contains(got, "is not in the scenario directory") {
		t.Errorf("missing scenario: reason = %q", got)
	}
	handler.agentService = nil
	if got := reason(); !strings.Contains(got, "AI agents are not available") {
		t.Errorf("no agent service: reason = %q", got)
	}
}

// newRecordingLens answers every search as an empty page and every read of
// an event as an event the case does not have. It records the query of each
// search_events call and, with an "id:" prefix, the event of each get_event
// call.
func newRecordingLens(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	answer := func(isError bool, text string) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"isError": isError, "content": []map[string]any{{"type": "text", "text": text}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	emptyPage := answer(false, lifecycleCompletePage)
	notFound := answer(true, `{"error":"Event not found"}`)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var call struct {
			Params struct {
				Name      string `json:"name"`
				Arguments struct {
					Query   string `json:"query"`
					EventID string `json:"event_id"`
				} `json:"arguments"`
			} `json:"params"`
		}
		reply := emptyPage
		if json.Unmarshal(body, &call) == nil {
			mu.Lock()
			switch call.Params.Name {
			case "search_events":
				calls = append(calls, call.Params.Arguments.Query)
			case "get_event":
				calls = append(calls, "id:"+call.Params.Arguments.EventID)
				reply = notFound
			}
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		found := slices.Clone(calls)
		slices.Sort(found)
		return slices.Compact(found)
	}
}

// An investigation runs as a deterministic discovery: the engine reads the
// seed by its event ID and searches the case for what the asked-for
// dimensions name, without a model choosing the searches.
func TestStartEventInvestigationSearchesForTheSeedAndItsDimensions(t *testing.T) {
	// The model address refuses connections: discovery never calls it.
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	handler, service := newInvestigationHandler(t)
	lens, searched := newRecordingLens(t)
	service.SetMCPServerURL(lens.URL + "/mcp")
	eventID := processTreeEventID(t, handler, "p-test")

	runID := startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"seed_event_id":"`+eventID+`","dimensions":["folder","rule"],"dry_run":true}`))
	waitForAgentWorkers(t, service)

	run := getLifecycleRun(t, handler, runID)
	if run.ScenarioID != "event-investigation" || filepath.Base(run.ScenarioPath) != "event-investigation.yaml" || !run.DryRun {
		t.Errorf("run = scenario %q at %q, dry run %v", run.ScenarioID, run.ScenarioPath, run.DryRun)
	}
	if run.Status != "completed" {
		t.Errorf("run status = %q (%v), want completed: no candidate was found", run.Status, run.ErrorMessage)
	}
	// The seed by its event ID, never by a search for its object ID, which
	// other events name too; the folder and the rule; not the account, which
	// was not asked for.
	want := []string{`C:\xampp\htdocs\plugins\`, "SUSP_Shellcode_Test", "id:" + eventID}
	if got := searched(); !reflect.DeepEqual(got, want) {
		t.Errorf("searches and reads = %q, want %q", got, want)
	}

	// An empty list reads the event alone and searches for nothing.
	lensAlone, searchedAlone := newRecordingLens(t)
	service.SetMCPServerURL(lensAlone.URL + "/mcp")
	startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"seed_event_id":"`+eventID+`","dimensions":[],"dry_run":true}`))
	waitForAgentWorkers(t, service)
	if got := searchedAlone(); !reflect.DeepEqual(got, []string{"id:" + eventID}) {
		t.Errorf("searches and reads of the event alone = %q", got)
	}
	service.SetMCPServerURL(lens.URL + "/mcp")

	// Without dimensions every one the event has is searched.
	startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"seed_event_id":"`+eventID+`","dry_run":true}`))
	waitForAgentWorkers(t, service)
	if got := searched(); !slices.Contains(got, "wpadmin") {
		t.Errorf("searches of every dimension = %q, want the account among them", got)
	}
}

func TestStartEventInvestigationRefusesWhatCannotStart(t *testing.T) {
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	handler, service := newInvestigationHandler(t)
	eventID := processTreeEventID(t, handler, "p-test")

	for name, test := range map[string]struct {
		body       string
		wantStatus int
		wantText   string
	}{
		"unknown event":                   {`{"seed_event_id":"0000000000000000"}`, http.StatusNotFound, "Event not found"},
		"unknown dimension":               {`{"seed_event_id":"` + eventID + `","dimensions":["hash"]}`, http.StatusBadRequest, `unknown dimension \"hash\"`},
		"dimensions without an event":     {`{"scenario_path":"plain.yaml","dimensions":["folder"]}`, http.StatusBadRequest, "dimensions need seed_event_id"},
		"ordinary scenario with an event": {`{"scenario_path":"plain.yaml","seed_event_id":"` + eventID + `"}`, http.StatusBadRequest, "does not start from an event"},
		"the scenario without an event":   {`{"scenario_path":"built-in/event-investigation.yaml"}`, http.StatusBadRequest, "starts from an event: use Investigate"},
	} {
		response := serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "", test.body)
		if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantText) {
			t.Errorf("%s: status = %d body=%s, want %d with %q", name, response.Code, response.Body.String(), test.wantStatus, test.wantText)
		}
	}
	if got := service.ActiveRunCount(); got != 0 {
		t.Errorf("active runs after refused starts = %d", got)
	}
	// A batch cannot start it either.
	response := serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "",
		`{"scenario_paths":["built-in/event-investigation.yaml"],"dry_run":true}`)
	if !strings.Contains(response.Body.String(), "starts from an event") {
		t.Errorf("batch: status = %d body=%s", response.Code, response.Body.String())
	}
}
