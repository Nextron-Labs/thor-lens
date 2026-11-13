package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	thormcp "github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/version"
)

func TestMCPSetupStateDescribesConfiguredEndpointBeforeCaseActivation(t *testing.T) {
	host := &caseHost{cfg: Config{Port: 8080, MCPPort: 9091}}
	state := host.appState()

	if !state.MCP.Enabled || state.MCP.Available {
		t.Fatalf("MCP enabled/available = %v/%v, want true/false", state.MCP.Enabled, state.MCP.Available)
	}
	if state.MCP.Endpoint != "http://127.0.0.1:9091/mcp" || state.MCP.Transport != "streamable_http" {
		t.Fatalf("MCP endpoint/transport = %q/%q", state.MCP.Endpoint, state.MCP.Transport)
	}
	if !state.MCP.LocalOnly || state.MCP.Authentication != "none" {
		t.Fatalf("MCP access metadata = local_only %v, authentication %q", state.MCP.LocalOnly, state.MCP.Authentication)
	}
	if state.MCP.ServerName != thormcp.ServerName || state.MCP.Version != version.Version ||
		state.MCP.ToolCount != thormcp.RegisteredToolCount || state.MCP.ResourceCount != thormcp.RegisteredResourceCount {
		t.Fatalf("MCP catalogue metadata = %#v", state.MCP)
	}
	if state.MCP.ActiveCase != "" {
		t.Fatalf("inactive MCP active_case = %q", state.MCP.ActiveCase)
	}
}

func TestMCPSetupStateBecomesAvailableWithActiveCase(t *testing.T) {
	host := &caseHost{
		cfg: Config{Port: 8080, MCPPort: -1},
		serviceCase: serviceCase{runtime: &caseRuntime{
			caseDir: "/cases/incident-42",
			meta:    &timeline.CaseMeta{CaseName: "incident-42"},
			mcpHTTP: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		}},
	}
	state := host.appState()
	if state.Mode != "ready" || !state.MCP.Enabled || !state.MCP.Available || state.MCP.ActiveCase != "incident-42" {
		t.Fatalf("active MCP state = %#v", state)
	}
	if state.MCP.Endpoint != "http://127.0.0.1:8080/mcp" {
		t.Fatalf("same-port MCP endpoint = %q", state.MCP.Endpoint)
	}
}

func TestMCPSetupStateReportsActiveRequestsAndAgentRuns(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	runtime := &caseRuntime{
		caseDir: "/cases/incident-42",
		meta:    &timeline.CaseMeta{CaseName: "incident-42"},
		mcpHTTP: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			close(requestStarted)
			<-releaseRequest
		}),
		agentService: &AgentService{workers: map[string]*AgentWorker{
			"run-1": {},
			"run-2": {},
		}},
	}
	host := &caseHost{cfg: Config{Port: 8080, MCPPort: -1}, serviceCase: serviceCase{runtime: runtime}}

	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		host.handleMCP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp", nil))
	}()
	select {
	case <-requestStarted:
	case <-time.After(testWaitTimeout):
		t.Fatal("MCP request did not reach blocking handler")
	}

	state := host.appState()
	if state.MCP.ActiveRequests != 1 || state.MCP.ActiveAgentRuns != 2 {
		t.Fatalf("active MCP request/run counts = %d/%d, want 1/2", state.MCP.ActiveRequests, state.MCP.ActiveAgentRuns)
	}
	close(releaseRequest)
	select {
	case <-requestDone:
	case <-time.After(testWaitTimeout):
		t.Fatal("MCP request did not finish")
	}
	if after := host.appState().MCP.ActiveRequests; after != 0 {
		t.Fatalf("active MCP request count after completion = %d, want 0", after)
	}
}

func TestSeparateMCPServerIsLoopbackOnlyAndOwnsMCPRoutes(t *testing.T) {
	marker := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	host := &caseHost{
		cfg: Config{Port: 8080, MCPPort: 9091, MCPLegacySSE: true},
		serviceCase: serviceCase{runtime: &caseRuntime{
			meta:    &timeline.CaseMeta{CaseName: "incident-42"},
			mcpHTTP: marker,
			mcpSSE:  marker,
		}},
	}

	separate := newSeparateMCPHTTPServer(host.cfg, host)
	if separate == nil || separate.Addr != "127.0.0.1:9091" {
		t.Fatalf("separate MCP listener = %#v, want loopback 127.0.0.1:9091", separate)
	}
	for _, request := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/mcp"},
		{method: http.MethodGet, path: "/mcp/sse"},
		{method: http.MethodPost, path: "/mcp/sse"},
		{method: http.MethodPost, path: "/mcp/message"},
	} {
		response := httptest.NewRecorder()
		// The listener answers only requests for a loopback host name.
		separate.Handler.ServeHTTP(response, httptest.NewRequest(request.method, "http://127.0.0.1:9091"+request.path, nil))
		if response.Code != http.StatusNoContent {
			t.Fatalf("%s %s status = %d, want 204", request.method, request.path, response.Code)
		}
	}

	webMux := http.NewServeMux()
	host.registerRoutes(webMux)
	response := httptest.NewRecorder()
	webMux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("web-port MCP status = %d, want 404 when MCP is moved", response.Code)
	}
}

// The legacy SSE transport is off unless serve runs with --mcp-legacy-sse.
// Its routes answer a JSON 404 that names the flag, on the web port and on a
// separate MCP port, with and without an open case; /mcp is still served.
func TestLegacySSERoutesAreOffWithoutTheFlag(t *testing.T) {
	marker := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	for _, topology := range []struct {
		name   string
		cfg    Config
		host   string // the listener's address, which a client sends as Host
		routes func(*caseHost) http.Handler
	}{
		{"web port", Config{Port: 8080, MCPPort: -1}, "127.0.0.1:8080", func(host *caseHost) http.Handler {
			mux := http.NewServeMux()
			host.registerRoutes(mux)
			return mux
		}},
		{"separate port", Config{Port: 8080, MCPPort: 9091}, "127.0.0.1:9091", func(host *caseHost) http.Handler {
			return newSeparateMCPHTTPServer(host.cfg, host).Handler
		}},
	} {
		// httptest.NewRequest sends Host example.com; a local client sends the
		// loopback address it connected to.
		newRequest := func(method, target string, body io.Reader) *http.Request {
			request := httptest.NewRequest(method, target, body)
			request.Host = topology.host
			return request
		}
		for _, open := range []bool{true, false} {
			host := &caseHost{cfg: topology.cfg}
			if open {
				host.runtime = &caseRuntime{meta: &timeline.CaseMeta{CaseName: "incident-42"}, mcpHTTP: marker, mcpSSE: marker}
			}
			routes := topology.routes(host)
			for _, request := range []struct{ method, target string }{
				{http.MethodGet, "/mcp/sse"},
				{http.MethodPost, "/mcp/sse"},
				{http.MethodPost, "/mcp/message?sessionId=x"},
			} {
				call := fmt.Sprintf("%s, case open %v: %s %s", topology.name, open, request.method, request.target)
				response := httptest.NewRecorder()
				routes.ServeHTTP(response, newRequest(request.method, request.target, strings.NewReader("{}")))
				var body struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); response.Code != http.StatusNotFound || err != nil ||
					!strings.Contains(body.Error, "--mcp-legacy-sse") || !strings.Contains(body.Error, "/mcp") {
					t.Errorf("%s = %d %q, want a JSON 404 that names --mcp-legacy-sse and /mcp", call, response.Code, response.Body.String())
				}
			}
			if open {
				response := httptest.NewRecorder()
				routes.ServeHTTP(response, newRequest(http.MethodPost, "/mcp", nil))
				if response.Code != http.StatusNoContent {
					t.Errorf("%s: POST /mcp = %d, want the MCP handler (204)", topology.name, response.Code)
				}
			}
		}
	}
}

func TestMCPPortTopology(t *testing.T) {
	tests := []struct {
		name         string
		cfg          Config
		wantPort     int
		wantEnable   bool
		wantOnWeb    bool
		wantEndpoint string
	}{
		{name: "default same port", cfg: Config{Port: 8080, MCPPort: -1}, wantPort: 8080, wantEnable: true, wantOnWeb: true, wantEndpoint: "http://127.0.0.1:8080/mcp"},
		{name: "explicit same port", cfg: Config{Port: 8080, MCPPort: 8080}, wantPort: 8080, wantEnable: true, wantOnWeb: true, wantEndpoint: "http://127.0.0.1:8080/mcp"},
		{name: "separate port", cfg: Config{Port: 8080, MCPPort: 9091}, wantPort: 9091, wantEnable: true, wantOnWeb: false, wantEndpoint: "http://127.0.0.1:9091/mcp"},
		{name: "disabled", cfg: Config{Port: 8080, MCPPort: 0}, wantPort: 0, wantEnable: false, wantOnWeb: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			port, enabled := configuredMCPPort(test.cfg)
			if port != test.wantPort || enabled != test.wantEnable || mcpServedOnWebPort(test.cfg) != test.wantOnWeb {
				t.Fatalf("topology = port %d enabled %v on-web %v", port, enabled, mcpServedOnWebPort(test.cfg))
			}
			if endpoint, enabled := MCPEndpoint(test.cfg); endpoint != test.wantEndpoint || enabled != test.wantEnable {
				t.Fatalf("MCPEndpoint() = %q, %v; want %q, %v", endpoint, enabled, test.wantEndpoint, test.wantEnable)
			}
		})
	}
}

// TestOpenCaseUsesTheConfiguredMCPEndpoint pins the endpoint that an open
// case serves MCP at, that the setup state advertises and that agent runs
// connect to, for each MCP port setting.
func TestOpenCaseUsesTheConfiguredMCPEndpoint(t *testing.T) {
	for _, test := range []struct {
		name    string
		mcpPort int
		want    string
	}{
		{name: "disabled", mcpPort: 0, want: ""},
		{name: "web port", mcpPort: -1, want: "http://127.0.0.1:8080/mcp"},
		{name: "explicit web port", mcpPort: 8080, want: "http://127.0.0.1:8080/mcp"},
		{name: "separate port", mcpPort: 9091, want: "http://127.0.0.1:9091/mcp"},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir := newCaseWithRunningRun(t)
			host, err := newCaseHost(Config{
				CasesDir: filepath.Dir(caseDir), Port: 8080, MCPPort: test.mcpPort,
				ScenarioDir: filepath.Join(filepath.Dir(caseDir), "scenarios"),
			})
			if err != nil {
				t.Fatalf("newCaseHost() error = %v", err)
			}
			t.Cleanup(host.Close)
			if state := host.appState(); state.MCP.Enabled != (test.want != "") || state.MCP.Endpoint != test.want {
				t.Fatalf("setup MCP state enabled/endpoint = %v/%q, want endpoint %q", state.MCP.Enabled, state.MCP.Endpoint, test.want)
			}
			if err := host.activateCase(caseDir); err != nil {
				t.Fatalf("activateCase() error = %v", err)
			}
			runtime := host.runtime
			if (runtime.mcpHandler != nil) != (test.want != "") || (runtime.mcpHTTP != nil) != (test.want != "") {
				t.Fatalf("MCP handler present = %v, want %v", runtime.mcpHandler != nil, test.want != "")
			}
			if runtime.agentService == nil {
				t.Fatal("open case has no agent service")
			}
			runtime.agentService.mu.RLock()
			agentURL := runtime.agentService.mcpServerURL
			runtime.agentService.mu.RUnlock()
			if agentURL != test.want {
				t.Fatalf("agent MCP URL = %q, want %q", agentURL, test.want)
			}
			if state := host.appState(); state.MCP.Endpoint != test.want {
				t.Fatalf("open case MCP endpoint = %q, want %q", state.MCP.Endpoint, test.want)
			}
		})
	}
}

// --mcp-legacy-sse adds routes to the MCP HTTP listener, so it is refused
// where there is none.
func TestValidateConfigRefusesLegacySSEWithoutMCPOverHTTP(t *testing.T) {
	for _, cfg := range []Config{
		{Port: 8080, MCPPort: 0, MCPLegacySSE: true},
		{CaseDir: "/case", Port: 8080, MCPPort: -1, MCPStdio: true, MCPLegacySSE: true},
	} {
		if err := ValidateConfig(cfg); err == nil || !strings.Contains(err.Error(), "--mcp-legacy-sse") {
			t.Errorf("ValidateConfig(%+v) = %v, want an error naming --mcp-legacy-sse", cfg, err)
		}
	}
	for _, port := range []int{-1, 8080, 9091} {
		if err := ValidateConfig(Config{Port: 8080, MCPPort: port, MCPLegacySSE: true}); err != nil {
			t.Errorf("ValidateConfig with --mcp-port %d --mcp-legacy-sse = %v, want no error", port, err)
		}
	}
}

func TestValidateConfigRejectsInvalidMCPPort(t *testing.T) {
	for _, port := range []int{-2, 65536} {
		if err := ValidateConfig(Config{MCPPort: port}); err == nil {
			t.Fatalf("ValidateConfig accepted invalid MCP port %d", port)
		}
	}
}
