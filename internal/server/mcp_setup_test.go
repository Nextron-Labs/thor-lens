package server

import (
	"net/http"
	"net/http/httptest"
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
		runtime: &caseRuntime{
			caseDir: "/cases/incident-42",
			meta:    &timeline.CaseMeta{CaseName: "incident-42"},
			mcpHTTP: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		},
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
	host := &caseHost{cfg: Config{Port: 8080, MCPPort: -1}, runtime: runtime}

	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		host.handleMCP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp", nil))
	}()
	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		t.Fatal("MCP request did not reach blocking handler")
	}

	state := host.appState()
	if state.MCP.ActiveRequests != 1 || state.MCP.ActiveAgentRuns != 2 {
		t.Fatalf("active MCP request/run counts = %d/%d, want 1/2", state.MCP.ActiveRequests, state.MCP.ActiveAgentRuns)
	}
	close(releaseRequest)
	select {
	case <-requestDone:
	case <-time.After(time.Second):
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
		cfg: Config{Port: 8080, MCPPort: 9091},
		runtime: &caseRuntime{
			meta:    &timeline.CaseMeta{CaseName: "incident-42"},
			mcpHTTP: marker,
			mcpSSE:  marker,
		},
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
		separate.Handler.ServeHTTP(response, httptest.NewRequest(request.method, request.path, nil))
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

func TestMCPPortTopology(t *testing.T) {
	tests := []struct {
		name       string
		cfg        Config
		wantPort   int
		wantEnable bool
		wantOnWeb  bool
	}{
		{name: "default same port", cfg: Config{Port: 8080, MCPPort: -1}, wantPort: 8080, wantEnable: true, wantOnWeb: true},
		{name: "explicit same port", cfg: Config{Port: 8080, MCPPort: 8080}, wantPort: 8080, wantEnable: true, wantOnWeb: true},
		{name: "separate port", cfg: Config{Port: 8080, MCPPort: 9091}, wantPort: 9091, wantEnable: true, wantOnWeb: false},
		{name: "disabled", cfg: Config{Port: 8080, MCPPort: 0}, wantPort: 0, wantEnable: false, wantOnWeb: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			port, enabled := configuredMCPPort(test.cfg)
			if port != test.wantPort || enabled != test.wantEnable || mcpServedOnWebPort(test.cfg) != test.wantOnWeb {
				t.Fatalf("topology = port %d enabled %v on-web %v", port, enabled, mcpServedOnWebPort(test.cfg))
			}
		})
	}
}

func TestValidateConfigRejectsInvalidMCPPort(t *testing.T) {
	for _, port := range []int{-2, 65536} {
		if err := ValidateConfig(Config{MCPPort: port}); err == nil {
			t.Fatalf("ValidateConfig accepted invalid MCP port %d", port)
		}
	}
}
