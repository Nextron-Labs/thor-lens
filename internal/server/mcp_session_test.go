package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const mcpSessionTestInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"session-test","version":"1"}}}`

const mcpSessionTestCaseInfo = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_case_info","arguments":{}}}`

// postMCP posts body to endpoint in session, or without a session header
// when it is empty, and returns the status, the session header of the answer
// and the body.
func postMCP(t *testing.T, endpoint, session, body string) (int, string, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		request.Header.Set("Mcp-Session-Id", session)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, response.Header.Get("Mcp-Session-Id"), string(payload)
}

// openMCPSession initializes a session and returns its ID.
func openMCPSession(t *testing.T, endpoint string) string {
	t.Helper()
	status, session, body := postMCP(t, endpoint, "", mcpSessionTestInitialize)
	if status != http.StatusOK || session == "" {
		t.Fatalf("initialize = %d, session %q, %.200q; want 200 with a session ID", status, session, body)
	}
	return session
}

// mcpCaseName calls get_case_info in session and returns the case it names.
func mcpCaseName(t *testing.T, endpoint, session string) string {
	t.Helper()
	status, _, body := postMCP(t, endpoint, session, mcpSessionTestCaseInfo)
	var response struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	var info struct {
		CaseName string `json:"case_name"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &response) != nil || len(response.Result.Content) == 0 ||
		json.Unmarshal([]byte(response.Result.Content[0].Text), &info) != nil {
		t.Fatalf("get_case_info in session %q = %d %.300q, want a result", session, status, body)
	}
	return info.CaseName
}

func requireMCPStatus(t *testing.T, step string, status int, body string, want int) {
	t.Helper()
	if status != want {
		t.Fatalf("%s = %d %.300q, want %d", step, status, body, want)
	}
}

// An MCP session belongs to one activation of one case. After the analyst
// closes or switches the case, a client that keeps its session ID gets 404,
// with no case open and with another one open, and starts a new session
// (docs/MCP.md, Streamable HTTP). A request without a session still answers
// 503 while no case is open.
func TestMCPSessionEndsWhenTheCaseIsClosedOrSwitched(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	importServiceCaseFixture(t, casesDir, "first-case")
	importServiceCaseFixture(t, casesDir, "second-case")
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := serviceCaseRoutes(host)
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	endpoint := server.URL + "/mcp"

	state := activateServiceCase(t, routes, "first-case")
	session := openMCPSession(t, endpoint)
	if got := mcpCaseName(t, endpoint, session); got != "first-case" {
		t.Fatalf("get_case_info case = %q, want first-case", got)
	}

	closeServiceCase(t, routes, state)
	status, _, body := postMCP(t, endpoint, session, mcpSessionTestCaseInfo)
	requireMCPStatus(t, "tools/call in the closed case's session", status, body, http.StatusNotFound)
	status, _, body = postMCP(t, endpoint, "", mcpSessionTestInitialize)
	requireMCPStatus(t, "initialize without an open case", status, body, http.StatusServiceUnavailable)

	activateServiceCase(t, routes, "second-case")
	status, _, body = postMCP(t, endpoint, session, mcpSessionTestCaseInfo)
	requireMCPStatus(t, "tools/call in the closed case's session after the switch", status, body, http.StatusNotFound)
	renewed := openMCPSession(t, endpoint)
	if got := mcpCaseName(t, endpoint, renewed); got != "second-case" {
		t.Fatalf("get_case_info case in the new session = %q, want second-case", got)
	}
}

// A receiver-only service opens its case after the first queryable batch. A
// client that tried before that, with no session or with one from an earlier
// process, is not refused for good: once the case is open, its old session
// answers 404 and a new initialize works.
func TestMCPClientStartsASessionAfterTheReceiverOpensItsCase(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "receiver-session-case", true)
	server := httptest.NewServer(serviceCaseRoutes(host))
	t.Cleanup(server.Close)
	endpoint := server.URL + "/mcp"
	const earlier = "session-of-an-earlier-process"

	status, _, body := postMCP(t, endpoint, "", mcpSessionTestInitialize)
	requireMCPStatus(t, "initialize before the first batch", status, body, http.StatusServiceUnavailable)
	status, _, body = postMCP(t, endpoint, earlier, mcpSessionTestCaseInfo)
	requireMCPStatus(t, "tools/call in an earlier session before the first batch", status, body, http.StatusNotFound)

	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}
	status, _, body = postMCP(t, endpoint, earlier, mcpSessionTestCaseInfo)
	requireMCPStatus(t, "tools/call in an earlier session after the first batch", status, body, http.StatusNotFound)
	session := openMCPSession(t, endpoint)
	if got := mcpCaseName(t, endpoint, session); got != "receiver-session-case" {
		t.Fatalf("get_case_info case = %q, want receiver-session-case", got)
	}
}
