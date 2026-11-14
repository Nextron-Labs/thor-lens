package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// sessionHeader is the Streamable HTTP session header of the MCP
// specification.
const sessionHeader = "Mcp-Session-Id"

const sessionTestInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"session-test","version":"1"}}}`

const sessionTestCaseInfo = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_case_info","arguments":{}}}`

// sessionExchange sends one Streamable HTTP request with the session header
// set to session, unless it is empty.
func sessionExchange(t *testing.T, method, endpoint, session, body string) (int, http.Header, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		request.Header.Set(sessionHeader, session)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, endpoint, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, response.Header, string(payload)
}

// initializeSession opens a session and returns its ID.
func initializeSession(t *testing.T, endpoint string) string {
	t.Helper()
	status, header, body := sessionExchange(t, http.MethodPost, endpoint, "", sessionTestInitialize)
	session := header.Get(sessionHeader)
	if status != http.StatusOK || session == "" {
		t.Fatalf("initialize = %d with %s %q, %.200q; want 200 with a session ID", status, sessionHeader, session, body)
	}
	return session
}

// caseInfoActivation calls get_case_info in session and returns the case
// activation identity of its result.
func caseInfoActivation(t *testing.T, endpoint, session string) string {
	t.Helper()
	status, _, body := sessionExchange(t, http.MethodPost, endpoint, session, sessionTestCaseInfo)
	var response struct {
		Result struct {
			IsError bool           `json:"isError"`
			Meta    map[string]any `json:"_meta"`
		} `json:"result"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &response) != nil || response.Result.IsError {
		t.Fatalf("get_case_info in session %q = %d %.300q, want a result", session, status, body)
	}
	activation, _ := response.Result.Meta["thor_lens_case_activation_id"].(string)
	return activation
}

// requireTransportRefusal checks that a request was refused with status and a
// JSON-RPC error that mentions text.
func requireTransportRefusal(t *testing.T, call string, status int, body string, wantStatus int, text string) {
	t.Helper()
	var response struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if status != wantStatus || json.Unmarshal([]byte(body), &response) != nil || !strings.Contains(response.Error.Message, text) {
		t.Fatalf("%s = %d %.300q, want %d with a JSON-RPC error that mentions %q", call, status, body, wantStatus, text)
	}
}

// switchableEndpoint serves the Streamable HTTP transport of one handler at a
// time, as the web server serves the active case's.
type switchableEndpoint struct {
	mu     sync.RWMutex
	active http.Handler
	server *httptest.Server
}

func newSwitchableEndpoint(t *testing.T, first *Handler) *switchableEndpoint {
	t.Helper()
	endpoint := &switchableEndpoint{active: first.ServeHTTP()}
	endpoint.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint.mu.RLock()
		active := endpoint.active
		endpoint.mu.RUnlock()
		active.ServeHTTP(w, r)
	}))
	t.Cleanup(endpoint.server.Close)
	return endpoint
}

func (e *switchableEndpoint) url() string { return e.server.URL + "/mcp" }

func (e *switchableEndpoint) activate(handler *Handler) {
	e.mu.Lock()
	e.active = handler.ServeHTTP()
	e.mu.Unlock()
}

// A Streamable HTTP session belongs to the case activation that answered its
// initialize. After the analyst switches cases, a stock MCP client that keeps
// its session ID must not silently read or annotate the other case: the old
// session answers 404, which the MCP specification tells the client to answer
// with a new initialize, and the new session reads the new case.
func TestStreamableHTTPSessionEndsWithItsCaseActivation(t *testing.T) {
	first := newContractHandler(t)
	replacement := newContractHandler(t)
	endpoint := newSwitchableEndpoint(t, first)

	session := initializeSession(t, endpoint.url())
	if got := caseInfoActivation(t, endpoint.url(), session); got != first.caseActivationID {
		t.Fatalf("get_case_info activation = %q, want the first case's %q", got, first.caseActivationID)
	}

	// Every request after initialize needs the session: the specification
	// prescribes 400 for one without it.
	status, _, body := sessionExchange(t, http.MethodPost, endpoint.url(), "", sessionTestCaseInfo)
	requireTransportRefusal(t, "tools/call without a session", status, body, http.StatusBadRequest, sessionHeader)

	endpoint.activate(replacement)
	status, _, body = sessionExchange(t, http.MethodPost, endpoint.url(), session, sessionTestCaseInfo)
	requireTransportRefusal(t, "tools/call in the first case's session after the switch", status, body, http.StatusNotFound, "initialize")
	status, _, body = sessionExchange(t, http.MethodGet, endpoint.url(), session, "")
	requireTransportRefusal(t, "GET in the first case's session after the switch", status, body, http.StatusNotFound, "initialize")

	renewed := initializeSession(t, endpoint.url())
	if renewed == session {
		t.Fatalf("the new session reuses the ended session ID %q", session)
	}
	if got := caseInfoActivation(t, endpoint.url(), renewed); got != replacement.caseActivationID {
		t.Fatalf("get_case_info activation in the new session = %q, want the replacement's %q", got, replacement.caseActivationID)
	}

	// DELETE ends a session; its ID then answers 404 like an ended one.
	if status, _, body := sessionExchange(t, http.MethodDelete, endpoint.url(), renewed, ""); status != http.StatusOK {
		t.Fatalf("DELETE of the session = %d %.200q, want 200", status, body)
	}
	status, _, body = sessionExchange(t, http.MethodPost, endpoint.url(), renewed, sessionTestCaseInfo)
	requireTransportRefusal(t, "tools/call in a deleted session", status, body, http.StatusNotFound, "initialize")
}

// The built-in agents' client opens a session before its first tool call and
// fails clearly, without opening a new one, when its case is replaced: a run
// that spans the switch must not write into the other case.
func TestBuiltInMCPClientUsesOneSessionAndStopsAtACaseSwitch(t *testing.T) {
	first := newContractHandler(t)
	replacement := newContractHandler(t)
	endpoint := newSwitchableEndpoint(t, first)
	var mu sync.Mutex
	var sessions []string
	recording := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sessions = append(sessions, r.Header.Get(sessionHeader))
		mu.Unlock()
		endpoint.server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(recording.Close)

	client := mcpclient.NewClient(recording.URL + "/mcp")
	for range 2 {
		if _, err := client.GetCaseInfo(t.Context()); err != nil {
			t.Fatalf("GetCaseInfo() error = %v", err)
		}
	}
	mu.Lock()
	seen := append([]string(nil), sessions...)
	mu.Unlock()
	if len(seen) < 3 || seen[0] != "" || seen[len(seen)-1] == "" || seen[len(seen)-1] != seen[1] {
		t.Fatalf("session headers sent = %q, want an initialize without one and every later request in the same session", seen)
	}

	endpoint.activate(replacement)
	if _, err := client.GetCaseInfo(t.Context()); err == nil || !strings.Contains(err.Error(), "active case changed") {
		t.Fatalf("GetCaseInfo() after the switch error = %v, want an active-case change", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if last := sessions[len(sessions)-1]; last != seen[1] {
		t.Fatalf("the client opened a new session %q after the switch, want it to stop", last)
	}
}

// A handler keeps its maxOpenSessions most recent sessions; the oldest is
// forgotten first and then answers 404 like an ended session.
func TestOpenSessionsAreBounded(t *testing.T) {
	var sessions mcpSessions
	known := func(id string) bool {
		_, ok := sessions.lookup(id)
		return ok
	}
	first := sessions.start("")
	second := sessions.start("second-client")
	for range maxOpenSessions - 1 {
		sessions.start("")
	}
	if known(first) || !known(second) || len(sessions.open) != maxOpenSessions {
		t.Fatalf("after %d sessions: first known %t, second known %t, %d open; want only the oldest forgotten",
			maxOpenSessions+1, known(first), known(second), len(sessions.open))
	}
	if client, _ := sessions.lookup(second); client != "second-client" {
		t.Fatalf("session client = %q, want the name its initialize gave", client)
	}
}
