package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// runTokenHeader is the header that proves which registered agent run an MCP
// request belongs to.
const runTokenHeader = "Thor-Lens-Run-Token"

// newProvenanceService serves a one-event case the way thorlens serve does,
// with MCP on the web port, and returns the service, its case host and the
// event's ID.
func newProvenanceService(t *testing.T) (*httptest.Server, *caseHost, string) {
	t.Helper()
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := filepath.Join(casesDir, "provenance")
	logPath := filepath.Join(root, "audit.jsonl")
	line := `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "provenance", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	service := httptest.NewServer(mux)
	t.Cleanup(service.Close)

	var page struct {
		Events []struct {
			EventID string `json:"event_id"`
		} `json:"events"`
	}
	if result := callProvenanceTool(t, service, "", "search_events", map[string]any{"limit": 1}); result.IsError {
		t.Fatalf("search_events: %s", result.Text)
	} else if err := json.Unmarshal([]byte(result.Text), &page); err != nil || len(page.Events) != 1 {
		t.Fatalf("search_events = %s (%v), want one event", result.Text, err)
	}
	return service, host, page.Events[0].EventID
}

// provenanceToolResult is the tool result of one MCP call.
type provenanceToolResult struct {
	IsError bool
	Text    string
}

// callProvenanceTool calls an MCP tool over HTTP, with token in the run-token
// header when it is set. A JSON-RPC error, such as an unknown tool, is a tool
// error with the error's message.
// openProvenanceSession starts a Streamable HTTP session, as every MCP client
// must before its first call, and returns its ID.
func openProvenanceSession(t *testing.T, service *httptest.Server) string {
	t.Helper()
	response, err := http.Post(service.URL+"/mcp", "application/json", strings.NewReader(
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"provenance-test","version":"1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	session := response.Header.Get("Mcp-Session-Id")
	if response.StatusCode != http.StatusOK || session == "" {
		raw, _ := io.ReadAll(response.Body)
		t.Fatalf("initialize = %d %s, want a session", response.StatusCode, raw)
	}
	return session
}

func callProvenanceTool(t *testing.T, service *httptest.Server, token, tool string, arguments map[string]any) provenanceToolResult {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": arguments},
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, service.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Mcp-Session-Id", openProvenanceSession(t, service))
	if token != "" {
		request.Header.Set(runTokenHeader, token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	var decoded struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("%s: status %d, body %s: %v", tool, response.StatusCode, raw, err)
	}
	if decoded.Error != nil {
		return provenanceToolResult{IsError: true, Text: decoded.Error.Message}
	}
	result := provenanceToolResult{IsError: decoded.Result.IsError}
	if len(decoded.Result.Content) > 0 {
		result.Text = decoded.Result.Content[0].Text
	}
	return result
}

// beginAgentRun registers a run of scenarioID with begin_agent_run, makes
// client send the run's token from now on and returns the run's ID.
func beginAgentRun(t *testing.T, client *mcpclient.Client, scenarioID string) string {
	t.Helper()
	var registration struct {
		RunID    string `json:"run_id"`
		RunToken string `json:"run_token"`
	}
	callMCPTool(t, client, "begin_agent_run", map[string]any{"scenario_id": scenarioID}, &registration)
	if registration.RunID == "" || registration.RunToken == "" {
		t.Fatalf("begin_agent_run = %+v, want a run ID and a token", registration)
	}
	client.SetRunToken(registration.RunToken)
	return registration.RunID
}

// eventTagValues returns the tags of eventID as get_event_tags reports them.
func eventTagValues(t *testing.T, service *httptest.Server, eventID string) []string {
	t.Helper()
	result := callProvenanceTool(t, service, "", "get_event_tags", map[string]any{"event_id": eventID})
	var decoded struct {
		Tags []struct {
			Name string `json:"name"`
		} `json:"tags"`
	}
	if result.IsError || json.Unmarshal([]byte(result.Text), &decoded) != nil {
		t.Fatalf("get_event_tags = %+v", result)
	}
	tags := make([]string, 0, len(decoded.Tags))
	for _, tag := range decoded.Tags {
		tags = append(tags, tag.Name)
	}
	return tags
}

// An MCP client used to name any run and scenario it liked: the server
// recorded the attribution, the UI showed the run as the author, and the run's
// rollback could not remove what it never wrote. Run provenance is accepted
// only for a registered, running run whose secret the request carries.
func TestMCPRefusesRunProvenanceOfAnUnregisteredRun(t *testing.T) {
	service, _, eventID := newProvenanceService(t)

	result := callProvenanceTool(t, service, "", "add_tag", map[string]any{
		"event_id": eventID, "tag": "invented", "run_id": "run-invented", "scenario_id": "made-up",
	})
	if !result.IsError || !strings.Contains(result.Text, "run-invented") {
		t.Fatalf("add_tag with an invented run_id = %+v, want a tool error naming the run", result)
	}
	if tags := eventTagValues(t, service, eventID); len(tags) != 0 {
		t.Fatalf("event tags after the refused call = %v, want none", tags)
	}

	// Without provenance a plain MCP client writes as before.
	if result := callProvenanceTool(t, service, "", "add_tag", map[string]any{"event_id": eventID, "tag": "plain"}); result.IsError {
		t.Fatalf("add_tag without provenance = %+v, want it applied", result)
	}
}

// A run registered with begin_agent_run attributes writes while it runs and
// its token is sent; a wrong token, another run's ID, another scenario and an
// ended run are refused.
func TestMCPAcceptsRunProvenanceOnlyWithTheRegisteredRunsToken(t *testing.T) {
	service, _, eventID := newProvenanceService(t)

	begun := callProvenanceTool(t, service, "", "begin_agent_run", map[string]any{"scenario_id": "triage"})
	var registration struct {
		RunID    string `json:"run_id"`
		RunToken string `json:"run_token"`
	}
	if begun.IsError || json.Unmarshal([]byte(begun.Text), &registration) != nil || registration.RunID == "" || registration.RunToken == "" {
		t.Fatalf("begin_agent_run = %+v, want a run ID and a token", begun)
	}
	tag := func(token, runID, scenarioID, value string) provenanceToolResult {
		return callProvenanceTool(t, service, token, "add_tag", map[string]any{
			"event_id": eventID, "tag": value, "run_id": runID, "scenario_id": scenarioID,
		})
	}

	if result := tag(registration.RunToken, registration.RunID, "triage", "accepted"); result.IsError {
		t.Fatalf("add_tag with the run's token = %+v, want it applied", result)
	}
	for _, refused := range []struct{ name, token, runID, scenarioID string }{
		{"no token", "", registration.RunID, "triage"},
		{"wrong token", registration.RunToken + "x", registration.RunID, "triage"},
		{"other run", registration.RunToken, "run-other", "triage"},
		{"other scenario", registration.RunToken, registration.RunID, "persistence"},
	} {
		if result := tag(refused.token, refused.runID, refused.scenarioID, "refused"); !result.IsError {
			t.Errorf("%s: add_tag = %+v, want a tool error", refused.name, result)
		}
	}

	if result := callProvenanceTool(t, service, registration.RunToken, "end_agent_run", map[string]any{"run_id": registration.RunID}); result.IsError {
		t.Fatalf("end_agent_run = %+v", result)
	}
	if result := tag(registration.RunToken, registration.RunID, "triage", "after-end"); !result.IsError {
		t.Errorf("add_tag after end_agent_run = %+v, want a tool error", result)
	}
	if tags := eventTagValues(t, service, eventID); len(tags) != 1 || tags[0] != "accepted" {
		t.Fatalf("event tags = %v, want only the accepted one", tags)
	}
}

// Undo used to need the run's record in the status store, so the changes of
// a thorlens-agents run, an external MCP run or a deleted run could never be
// undone. It now needs only the run's open provenance.
func TestRevertUndoesARunThatHasNoRunRecord(t *testing.T) {
	service, host, eventID := newProvenanceService(t)
	annotations := host.runtime.annotations
	if _, err := annotations.AddTagWithProvenanceIfMissing(eventID, "cli-tag", storage.AnnotationProvenance{RunID: "cli-run-1", ScenarioID: "triage"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := annotations.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
		EventID: eventID, RunID: "cli-run-1", ScenarioID: "triage", Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.9,
		Summary: "benign", SchemaVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}

	revert := func() (int, string) {
		response, err := http.Post(service.URL+"/api/agents/runs/cli-run-1/revert-annotations", "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(raw)
	}
	status, body := revert()
	if status != http.StatusOK {
		t.Fatalf("revert of a run without a record = %d %s, want 200", status, body)
	}
	var answer struct {
		Status string                              `json:"status"`
		Result storage.AgentAnnotationRevertResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Status != "completed" || answer.Result.TagsRemoved != 1 || answer.Result.AssessmentsReverted != 1 {
		t.Fatalf("revert = %s, want completed with 1 tag removed and 1 assessment withdrawn", body)
	}
	if tags := eventTagValues(t, service, eventID); len(tags) != 0 {
		t.Fatalf("event tags after the revert = %v, want none", tags)
	}
	// Nothing of the run remains, so there is nothing more to undo.
	if status, body := revert(); status != http.StatusNotFound {
		t.Fatalf("second revert = %d %s, want 404", status, body)
	}
}

// recordingAgentLens answers every MCP tool call with payload and records the
// run-token header of each call.
func recordingAgentLens(t *testing.T, payload string) (*httptest.Server, func() []string) {
	t.Helper()
	response, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": payload}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var tokens []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		tokens = append(tokens, r.Header.Get(runTokenHeader))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response)
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), tokens...)
	}
}

// A built-in run is registered for as long as its worker runs, and its MCP
// client proves that on every call.
func TestBuiltInRunSendsItsRunToken(t *testing.T) {
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	lens, tokens := recordingAgentLens(t, lifecycleCompletePage)
	handler, service := newAgentStartTestHandler(t, map[string]string{"lifecycle.yaml": lifecycleScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")

	runID := startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"scenario_path":"lifecycle.yaml"}`))
	waitForAgentWorkers(t, service)

	sent := tokens()
	if len(sent) == 0 {
		t.Fatal("the run made no MCP call")
	}
	for index, token := range sent {
		if token == "" || token != sent[0] {
			t.Fatalf("MCP call %d carried run token %q; want the run's token on every call (%q)", index, token, sent)
		}
	}
	// The registration ended with the worker.
	if err := service.runs.Verify(runID, "lifecycle", sent[0]); err == nil {
		t.Fatal("the run's token is still accepted after its worker ended")
	}
}
