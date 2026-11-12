package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// guardTestService is a service that run started on loopback ports of its
// own, the way `thorlens serve --case` starts it.
type guardTestService struct {
	port   int
	webURL string
	mcpURL string
}

// startGuardTestService serves a one-event case with --mcp-port mcpPort.
// prepare, when set, may change the imported case before the service opens
// it.
func startGuardTestService(t *testing.T, mcpPort int, prepare func(caseDir string)) guardTestService {
	t.Helper()
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "guarded")
	if prepare != nil {
		prepare(caseDir)
	}
	port := freeLoopbackPort(t)
	service := guardTestService{port: port, webURL: fmt.Sprintf("http://127.0.0.1:%d", port)}
	switch {
	case mcpPort == -1:
		service.mcpURL = service.webURL + "/mcp"
	case mcpPort > 0:
		service.mcpURL = fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- run(ctx, Config{
			CaseDir: caseDir, CasesDir: casesDir, Port: port, MCPPort: mcpPort,
			ScenarioDir: filepath.Join(root, "scenarios"),
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(testWaitTimeout):
			t.Error("the service did not stop")
		}
	})
	waitForServiceToAccept(t, service.webURL, runDone)
	return service
}

type guardResponse struct {
	status int
	header http.Header
	body   string
}

// sendGuardRequest sends a request with only the headers configure sets, as a
// client other than the web UI does, and does not follow a redirect.
func sendGuardRequest(t *testing.T, method, target, body string, configure func(*http.Request)) guardResponse {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	if configure != nil {
		configure(request)
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, target, err)
	}
	return guardResponse{status: response.StatusCode, header: response.Header, body: string(data)}
}

const guardMCPInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"guard-test","version":"1"}}}`

// sendMCPInitialize sends an MCP initialize request; configure may change it.
func sendMCPInitialize(t *testing.T, endpoint string, configure func(*http.Request)) guardResponse {
	t.Helper()
	return sendGuardRequest(t, http.MethodPost, endpoint, guardMCPInitialize, func(request *http.Request) {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if configure != nil {
			configure(request)
		}
	})
}

// requireJSONError checks that response is an API error: want, with the JSON
// body {"error": "<message>"}.
func requireJSONError(t *testing.T, what string, response guardResponse, want int) {
	t.Helper()
	if response.status != want {
		t.Errorf("%s status = %d, want %d; body=%s", what, response.status, want, response.body)
		return
	}
	if contentType := response.header.Get("Content-Type"); contentType != "application/json" {
		t.Errorf("%s Content-Type = %q, want application/json; body=%s", what, contentType, response.body)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(response.body), &body); err != nil || body.Error == "" {
		t.Errorf("%s body = %q, want {\"error\": \"<message>\"}", what, response.body)
	}
}

// A page on another site can POST a text/plain body without a CORS preflight,
// and a DNS-rebinding page can send any header. The case API answered such a
// change like one from the web UI and stored it as the analyst's. A change
// now needs the X-THOR-Lens-Request header and, with a body, a JSON content
// type.
func TestCaseAPIRefusesChangeRequestsWithoutTheRequestHeaderOrJSON(t *testing.T) {
	service := startGuardTestService(t, 0, nil)
	selections := service.webURL + "/api/selections"

	tests := []struct {
		name        string
		header      bool
		contentType string
		want        int
	}{
		{name: "text body without the header", contentType: "text/plain", want: http.StatusForbidden},
		{name: "JSON body without the header", contentType: "application/json", want: http.StatusForbidden},
		{name: "text body", header: true, contentType: "text/plain", want: http.StatusUnsupportedMediaType},
		{name: "form body", header: true, contentType: "application/x-www-form-urlencoded", want: http.StatusUnsupportedMediaType},
		{name: "multipart body", header: true, contentType: "multipart/form-data; boundary=x", want: http.StatusUnsupportedMediaType},
		{name: "body without a type", header: true, want: http.StatusUnsupportedMediaType},
	}
	for _, test := range tests {
		response := sendGuardRequest(t, http.MethodPost, selections, `{"name":"refused"}`, func(request *http.Request) {
			if test.contentType != "" {
				request.Header.Set("Content-Type", test.contentType)
			}
			if test.header {
				request.Header.Set(setupRequestHeader, "1")
			}
		})
		requireJSONError(t, "POST /api/selections with a "+test.name, response, test.want)
	}

	// Browsers preflight a DELETE, other clients do not.
	removal := sendGuardRequest(t, http.MethodDelete, service.webURL+"/api/exclusion-filters/1", "", nil)
	requireJSONError(t, "DELETE /api/exclusion-filters/1 without the header", removal, http.StatusForbidden)

	accepted := sendGuardRequest(t, http.MethodPost, selections, `{"name":"accepted"}`, func(request *http.Request) {
		request.Header.Set("Content-Type", "application/json; charset=utf-8")
		request.Header.Set(setupRequestHeader, "1")
	})
	if accepted.status != http.StatusOK {
		t.Fatalf("POST /api/selections with the header and JSON = %d, want 200; body=%s", accepted.status, accepted.body)
	}
	listed := sendGuardRequest(t, http.MethodGet, selections, "", nil)
	if !strings.Contains(listed.body, `"accepted"`) || strings.Contains(listed.body, `"refused"`) {
		t.Fatalf("GET /api/selections = %s, want only the accepted selection", listed.body)
	}
}

// A DNS-rebinding page reaches the loopback listener under its own host name.
// The service answered it, and so handed out the evidence and the tokens that
// guard case deletion. It now answers only the loopback names, on any port, so
// SSH tunnels and other local forwards keep working.
func TestServiceRefusesRequestsForAnotherHostName(t *testing.T) {
	service := startGuardTestService(t, -1, nil)
	port := strconv.Itoa(service.port)

	tests := []struct {
		host string
		want int
	}{
		{host: "evil.example", want: http.StatusForbidden},
		{host: "evil.example:" + port, want: http.StatusForbidden},
		{host: "127.0.0.1.evil.example:" + port, want: http.StatusForbidden},
		{host: "localhost.evil.example", want: http.StatusForbidden},
		{host: "127.0.0.2:" + port, want: http.StatusForbidden},
		{host: "::1", want: http.StatusForbidden},
		{host: "127.0.0.1:" + port, want: http.StatusOK},
		{host: "127.0.0.1", want: http.StatusOK},
		{host: "localhost:18080", want: http.StatusOK},
		{host: "LocalHost:18080", want: http.StatusOK},
		{host: "[::1]:18080", want: http.StatusOK},
		{host: "[::1]", want: http.StatusOK},
	}
	for _, test := range tests {
		withHost := func(request *http.Request) { request.Host = test.host }
		appState := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", withHost)
		mcp := sendMCPInitialize(t, service.mcpURL, withHost)
		if test.want == http.StatusOK {
			if appState.status != http.StatusOK || mcp.status != http.StatusOK {
				t.Errorf("Host %q: app-state %d, MCP initialize %d; want 200 for both; bodies=%s %s",
					test.host, appState.status, mcp.status, appState.body, mcp.body)
			}
			continue
		}
		requireJSONError(t, fmt.Sprintf("GET /api/app-state with Host %q", test.host), appState, test.want)
		requireJSONError(t, fmt.Sprintf("POST /mcp with Host %q", test.host), mcp, test.want)
	}

	separate := startGuardTestService(t, freeLoopbackPort(t), nil)
	refused := sendMCPInitialize(t, separate.mcpURL, func(request *http.Request) { request.Host = "evil.example" })
	requireJSONError(t, "POST /mcp on the MCP port with a foreign Host", refused, http.StatusForbidden)
	if answered := sendMCPInitialize(t, separate.mcpURL, nil); answered.status != http.StatusOK {
		t.Errorf("POST /mcp on the MCP port = %d, want 200; body=%s", answered.status, answered.body)
	}
}

// A browser names the page that sent a request in Origin, and in
// Sec-Fetch-Site whether it came from another site. The API and MCP now
// refuse requests from another origin, another local port included, and
// never allow them with Access-Control-Allow-Origin.
func TestServiceRefusesRequestsFromAnotherOrigin(t *testing.T) {
	service := startGuardTestService(t, -1, nil)

	tests := []struct {
		name      string
		path      string
		origin    string
		fetchSite string
		want      int
	}{
		{name: "API read from another site", path: "/api/app-state", origin: "http://evil.example", want: http.StatusForbidden},
		{name: "API read from an opaque origin", path: "/api/app-state", origin: "null", want: http.StatusForbidden},
		{name: "API read from another local port", path: "/api/app-state", origin: "http://127.0.0.1:1", want: http.StatusForbidden},
		{name: "API read from the UI", path: "/api/app-state", origin: service.webURL, want: http.StatusOK},
		{name: "cross-site API read", path: "/api/app-state", fetchSite: "cross-site", want: http.StatusForbidden},
		{name: "same-site API read", path: "/api/app-state", fetchSite: "same-site", want: http.StatusForbidden},
		{name: "same-origin API read", path: "/api/app-state", fetchSite: "same-origin", want: http.StatusOK},
		{name: "API address typed by the user", path: "/api/app-state", fetchSite: "none", want: http.StatusOK},
		{name: "link from another site to the UI", path: "/", fetchSite: "cross-site", want: http.StatusOK},
		{name: "MCP call from another site", path: "/mcp", origin: "http://evil.example", want: http.StatusForbidden},
		{name: "cross-site MCP call", path: "/mcp", fetchSite: "cross-site", want: http.StatusForbidden},
		{name: "MCP call from the UI's origin", path: "/mcp", origin: service.webURL, want: http.StatusOK},
	}
	for _, test := range tests {
		configure := func(request *http.Request) {
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			if test.fetchSite != "" {
				request.Header.Set("Sec-Fetch-Site", test.fetchSite)
			}
		}
		var response guardResponse
		if test.path == "/mcp" {
			response = sendMCPInitialize(t, service.mcpURL, configure)
		} else {
			response = sendGuardRequest(t, http.MethodGet, service.webURL+test.path, "", configure)
		}
		if allowed := response.header.Get("Access-Control-Allow-Origin"); allowed != "" {
			t.Errorf("%s: Access-Control-Allow-Origin = %q, want none", test.name, allowed)
		}
		if test.want == http.StatusOK {
			if response.status != http.StatusOK {
				t.Errorf("%s status = %d, want 200; body=%s", test.name, response.status, response.body)
			}
			continue
		}
		requireJSONError(t, test.name, response, test.want)
	}
}

// The UI could be framed by any page, and nothing told a browser how to
// cache the API, the document or its assets; /assets/ listed its files.
func TestServiceSendsSecurityAndCacheHeaders(t *testing.T) {
	service := startGuardTestService(t, -1, nil)

	index := sendGuardRequest(t, http.MethodGet, service.webURL+"/", "", nil)
	if index.status != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", index.status)
	}
	policy := index.header.Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "img-src 'self' data:", "frame-ancestors 'none'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("GET / Content-Security-Policy = %q, want %s", policy, directive)
		}
	}
	if got := index.header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("GET / Cache-Control = %q, want no-cache", got)
	}

	asset := regexp.MustCompile(`/assets/[^"]+\.js`).FindString(index.body)
	if asset == "" {
		t.Fatalf("GET / names no script under /assets/: %s", index.body)
	}
	script := sendGuardRequest(t, http.MethodGet, service.webURL+asset, "", nil)
	if script.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", asset, script.status)
	}
	if got := script.header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("GET %s Cache-Control = %q, want the content-hashed file kept for a year", asset, got)
	}
	if listing := sendGuardRequest(t, http.MethodGet, service.webURL+"/assets/", "", nil); listing.status != http.StatusNotFound {
		t.Errorf("GET /assets/ = %d, want 404 instead of a listing; body=%s", listing.status, listing.body)
	}

	responses := map[string]guardResponse{
		"GET /":           index,
		"GET " + asset:    script,
		"GET /api/meta":   sendGuardRequest(t, http.MethodGet, service.webURL+"/api/meta", "", nil),
		"POST /mcp":       sendMCPInitialize(t, service.mcpURL, nil),
		"GET /api/nope":   sendGuardRequest(t, http.MethodGet, service.webURL+"/api/nope", "", nil),
		"GET /api/events": sendGuardRequest(t, http.MethodGet, service.webURL+"/api/events?limit=1", "", nil),
	}
	for what, response := range responses {
		if got := response.header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q, want nosniff", what, got)
		}
		if got := response.header.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s Referrer-Policy = %q, want no-referrer", what, got)
		}
		if strings.HasPrefix(what, "GET /api/") || what == "POST /mcp" {
			if got := response.header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s Cache-Control = %q, want no-store", what, got)
			}
		}
	}
}

// Under an open case an unknown API path and a method a route does not take
// were answered in plain text, unlike every other API error.
func TestCaseAPIAnswersUnroutedRequestsWithJSON(t *testing.T) {
	service := startGuardTestService(t, 0, nil)

	unknown := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/no-such-route", "", nil)
	requireJSONError(t, "GET /api/no-such-route", unknown, http.StatusNotFound)

	wrongMethod := sendGuardRequest(t, http.MethodDelete, service.webURL+"/api/meta", "", func(request *http.Request) {
		request.Header.Set(setupRequestHeader, "1")
	})
	requireJSONError(t, "DELETE /api/meta", wrongMethod, http.StatusMethodNotAllowed)
	if allow := wrongMethod.header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("DELETE /api/meta Allow = %q, want GET, HEAD", allow)
	}
}

// When the agent store does not open, the case is served without agents.
// Their routes were then unknown paths; they now say that agents are not
// available.
func TestAgentRoutesAnswer503WhenTheAgentStoreDidNotOpen(t *testing.T) {
	service := startGuardTestService(t, 0, func(caseDir string) {
		// A directory where the status database belongs keeps it from opening.
		if err := os.Mkdir(filepath.Join(caseDir, "agent_status.sqlite"), 0o755); err != nil {
			t.Fatal(err)
		}
	})

	for _, path := range []string{"/api/agents/runs", "/api/agents/config", "/api/agents/scenarios"} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+path, "", nil)
		requireJSONError(t, "GET "+path, response, http.StatusServiceUnavailable)
	}
	start := sendGuardRequest(t, http.MethodPost, service.webURL+"/api/agents/runs", `{"scenario_path":"triage.yaml"}`, func(request *http.Request) {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(setupRequestHeader, "1")
	})
	requireJSONError(t, "POST /api/agents/runs", start, http.StatusServiceUnavailable)
}
