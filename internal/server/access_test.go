package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const accessTestToken = "correct-horse-battery-staple"

func TestResolveAccess(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("  "+accessTestToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortFile := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(shortFile, []byte("too-short\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name      string
		cfg       Config
		wantToken string
		wantSetup AccessSetup
		wantErr   string
	}{
		{name: "loopback needs no token", cfg: Config{}, wantSetup: AccessSetup{Resolved: true}},
		{name: "IPv6 loopback needs no token", cfg: Config{BindAddress: "[::1]"}, wantSetup: AccessSetup{Resolved: true}},
		{name: "a token from the environment is required on loopback too", cfg: Config{AuthToken: " " + accessTestToken + " "},
			wantToken: accessTestToken, wantSetup: AccessSetup{Resolved: true, Required: true}},
		{name: "a token file", cfg: Config{BindAddress: "0.0.0.0", AuthTokenFile: tokenFile},
			wantToken: accessTestToken, wantSetup: AccessSetup{Resolved: true, Required: true, TokenFile: tokenFile}},
		{name: "no-auth beyond loopback", cfg: Config{BindAddress: "0.0.0.0", NoAuth: true}, wantSetup: AccessSetup{Resolved: true}},
		{name: "MCP over stdio has no listener", cfg: Config{MCPStdio: true, BindAddress: "not an address"}, wantSetup: AccessSetup{Resolved: true}},
		{name: "a short token", cfg: Config{AuthToken: "too-short"}, wantErr: "at least 16 characters"},
		{name: "a token with a blank", cfg: Config{AuthToken: "correct horse battery staple"}, wantErr: "blanks or control characters"},
		{name: "a short token file", cfg: Config{AuthTokenFile: shortFile}, wantErr: "at least 16 characters"},
		{name: "a missing token file", cfg: Config{AuthTokenFile: filepath.Join(t.TempDir(), "missing")}, wantErr: "--auth-token-file"},
		{name: "no-auth with a token", cfg: Config{NoAuth: true, AuthToken: accessTestToken}, wantErr: "--no-auth cannot be used"},
		{name: "a host name", cfg: Config{BindAddress: "lens.example.org"}, wantErr: "invalid --bind-address"},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.cfg.DataDir = t.TempDir()
			cfg, err := ResolveAccess(test.cfg)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("ResolveAccess() error = %v, want it to hold %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveAccess() error = %v", err)
			}
			if cfg.AuthToken != test.wantToken || cfg.Access != test.wantSetup {
				t.Fatalf("ResolveAccess() token %q setup %+v, want %q %+v", cfg.AuthToken, cfg.Access, test.wantToken, test.wantSetup)
			}
			if _, err := os.Stat(filepath.Join(test.cfg.DataDir, "config", accessTokenFileName)); !os.IsNotExist(err) {
				t.Fatalf("ResolveAccess() wrote a token file: %v", err)
			}
		})
	}
}

// A service beyond loopback that was given no token writes one, readable by
// its owner only, and the next start reads the same token.
func TestResolveAccessWritesATokenBeyondLoopbackAndKeepsIt(t *testing.T) {
	dataDir := t.TempDir()
	first, err := ResolveAccess(Config{BindAddress: "0.0.0.0", DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveAccess() error = %v", err)
	}
	tokenFile := filepath.Join(dataDir, "config", accessTokenFileName)
	if !first.Access.Required || !first.Access.Generated || first.Access.TokenFile != tokenFile {
		t.Fatalf("first start setup = %+v, want a generated token in %s", first.Access, tokenFile)
	}
	if len(first.AuthToken) < 40 {
		t.Fatalf("generated token %q is shorter than 40 characters", first.AuthToken)
	}
	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %v, want 0600", info.Mode().Perm())
	}

	again, err := ResolveAccess(first)
	if err != nil || again.AuthToken != first.AuthToken || again.Access != first.Access {
		t.Fatalf("a second ResolveAccess() changed the result: %+v, %v", again.Access, err)
	}
	second, err := ResolveAccess(Config{BindAddress: "::", DataDir: dataDir})
	if err != nil {
		t.Fatalf("second start: ResolveAccess() error = %v", err)
	}
	if second.AuthToken != first.AuthToken || second.Access.Generated || second.Access.TokenFile != tokenFile {
		t.Fatalf("second start token/setup = %q %+v, want the token of the first start", second.AuthToken, second.Access)
	}
}

func TestBindAddressDecidesTheLocalEndpointAndReachability(t *testing.T) {
	for _, test := range []struct {
		bind         string
		wantEndpoint string
		wantBeyond   bool
	}{
		{bind: "", wantEndpoint: "http://127.0.0.1:8080/mcp"},
		{bind: "127.0.0.1", wantEndpoint: "http://127.0.0.1:8080/mcp"},
		{bind: "::1", wantEndpoint: "http://[::1]:8080/mcp"},
		{bind: "0.0.0.0", wantEndpoint: "http://127.0.0.1:8080/mcp", wantBeyond: true},
		{bind: "::", wantEndpoint: "http://[::1]:8080/mcp", wantBeyond: true},
		{bind: "192.0.2.10", wantEndpoint: "http://192.0.2.10:8080/mcp", wantBeyond: true},
		{bind: "[2001:db8::1]", wantEndpoint: "http://[2001:db8::1]:8080/mcp", wantBeyond: true},
	} {
		cfg := Config{BindAddress: test.bind, Port: 8080, MCPPort: -1}
		if err := ValidateConfig(Config{BindAddress: test.bind, Port: 8080, MCPPort: -1, IngestLogTimezone: "UTC"}); err != nil {
			t.Errorf("--bind-address %q: ValidateConfig() error = %v", test.bind, err)
		}
		if endpoint, _ := MCPEndpoint(cfg); endpoint != test.wantEndpoint {
			t.Errorf("--bind-address %q: MCPEndpoint() = %q, want %q", test.bind, endpoint, test.wantEndpoint)
		}
		if cfg.listensBeyondLoopback() != test.wantBeyond {
			t.Errorf("--bind-address %q: beyond loopback = %v, want %v", test.bind, !test.wantBeyond, test.wantBeyond)
		}
		wantMode := ModeWorkstation
		if test.wantBeyond {
			wantMode = ModeService
		}
		if cfg.OperatingMode() != wantMode {
			t.Errorf("--bind-address %q: OperatingMode() = %q, want %q", test.bind, cfg.OperatingMode(), wantMode)
		}
		// The receiver makes it a service, wherever the web interface listens.
		receiving := cfg
		receiving.IngestListen = "127.0.0.1:9514"
		if receiving.OperatingMode() != ModeService {
			t.Errorf("--bind-address %q with --ingest-listen: OperatingMode() = %q, want %q", test.bind, receiving.OperatingMode(), ModeService)
		}
		state := mcpSetupState(cfg)
		if state.LocalOnly == test.wantBeyond || state.Authentication != "none" {
			t.Errorf("--bind-address %q: setup local_only/authentication = %v/%q", test.bind, state.LocalOnly, state.Authentication)
		}
	}
	if err := ValidateConfig(Config{BindAddress: "localhost", MCPPort: -1, IngestLogTimezone: "UTC"}); err == nil || !strings.Contains(err.Error(), "--bind-address") {
		t.Errorf("ValidateConfig() with a host name = %v, want an invalid --bind-address", err)
	}
	if state := mcpSetupState(Config{AuthToken: accessTestToken, Port: 8080, MCPPort: -1}); state.Authentication != "token" {
		t.Errorf("setup authentication with a token = %q, want token", state.Authentication)
	}
}

// startAccessTestService serves a one-event case the way run serves it, with
// the configuration that configure changes.
func startAccessTestService(t *testing.T, configure func(*Config)) guardTestService {
	t.Helper()
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "access")
	port := freeLoopbackPort(t)
	cfg := Config{
		CaseDir: caseDir, CasesDir: casesDir, DataDir: root, Port: port, MCPPort: -1,
		ScenarioDir: filepath.Join(root, "scenarios"),
	}
	configure(&cfg)
	host := cfg.localServiceHost()
	service := guardTestService{port: port, webURL: "http://" + net.JoinHostPort(host, fmt.Sprint(port))}
	service.mcpURL = service.webURL + "/mcp"

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(testWaitTimeout):
			t.Error("the service did not stop")
		}
	})
	// /healthz answers without the token.
	waitForCondition(t, "the service to accept requests", func() bool {
		select {
		case err := <-runDone:
			t.Fatalf("run() returned before serving: %v", err)
		default:
		}
		response, err := http.Get(service.webURL + "/healthz")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == http.StatusOK
	})
	return service
}

func TestServiceWithAccessTokenAsksEveryRequestForIt(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })
	bearer := func(token string) func(*http.Request) {
		return func(request *http.Request) { request.Header.Set("Authorization", "Bearer "+token) }
	}

	for _, path := range []string{"/", "/assets/index.js", "/api/app-state", "/api/cases"} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+path, "", nil)
		if strings.HasPrefix(path, "/api") {
			requireJSONError(t, "GET "+path+" without the token", response, http.StatusUnauthorized)
		} else if response.status != http.StatusUnauthorized || !strings.HasPrefix(response.header.Get("Content-Type"), "text/plain") ||
			!strings.Contains(response.body, "Open this address in a browser to sign in with the token") {
			// A command-line client reads this sentence.
			t.Errorf("GET %s without the token = %d %q, want 401 with a sentence on how to present the token; body=%s",
				path, response.status, response.header.Get("Content-Type"), response.body)
		}
		// A Basic challenge would make a browser show its own dialog, which
		// asks for a user name that Lens does not have.
		if challenge := response.header.Get("WWW-Authenticate"); !strings.HasPrefix(challenge, "Bearer realm=") {
			t.Errorf("GET %s WWW-Authenticate = %q, want a Bearer challenge", path, challenge)
		}
		if marker := response.header.Get("X-THOR-Lens-Access"); marker != "token" {
			t.Errorf("GET %s X-THOR-Lens-Access = %q, want token", path, marker)
		}
		if strings.Contains(response.body, accessTestToken) {
			t.Errorf("GET %s without the token answered with the token", path)
		}
	}
	unauthenticatedMCP := sendMCPInitialize(t, service.mcpURL, nil)
	requireJSONError(t, "POST /mcp without the token", unauthenticatedMCP, http.StatusUnauthorized)
	if challenge := unauthenticatedMCP.header.Get("WWW-Authenticate"); !strings.HasPrefix(challenge, "Bearer realm=") {
		t.Errorf("POST /mcp WWW-Authenticate = %q, want a Bearer challenge", challenge)
	}

	for name, configure := range map[string]func(*http.Request){
		"a wrong bearer token":     bearer(accessTestToken + "x"),
		"a prefix of the token":    bearer(accessTestToken[:len(accessTestToken)-1]),
		"an empty bearer token":    bearer(""),
		"a wrong Basic password":   func(request *http.Request) { request.SetBasicAuth("lens", "wrong-password-0000") },
		"the token as user name":   func(request *http.Request) { request.SetBasicAuth(accessTestToken, "") },
		"another scheme":           func(request *http.Request) { request.Header.Set("Authorization", "Token "+accessTestToken) },
		"the token without scheme": func(request *http.Request) { request.Header.Set("Authorization", accessTestToken) },
	} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", configure)
		requireJSONError(t, "GET /api/app-state with "+name, response, http.StatusUnauthorized)
	}

	for name, configure := range map[string]func(*http.Request){
		"the bearer token":                  bearer(accessTestToken),
		"a lower-case bearer scheme":        func(request *http.Request) { request.Header.Set("Authorization", "bearer "+accessTestToken) },
		"the token as Basic password":       func(request *http.Request) { request.SetBasicAuth("analyst", accessTestToken) },
		"a Basic password with a line end":  func(request *http.Request) { request.SetBasicAuth("analyst", accessTestToken+"\n") },
		"the token with an empty user name": func(request *http.Request) { request.SetBasicAuth("", accessTestToken) },
	} {
		if response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", configure); response.status != http.StatusOK {
			t.Errorf("GET /api/app-state with %s = %d, want 200; body=%s", name, response.status, response.body)
		}
		if response := sendGuardRequest(t, http.MethodGet, service.webURL+"/", "", configure); response.status != http.StatusOK {
			t.Errorf("GET / with %s = %d, want 200", name, response.status)
		}
		if response := sendMCPInitialize(t, service.mcpURL, configure); response.status != http.StatusOK {
			t.Errorf("POST /mcp with %s = %d, want 200; body=%s", name, response.status, response.body)
		}
	}

	// The setup state names the kind of authentication, never the token.
	appState := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", bearer(accessTestToken))
	var state struct {
		MCP struct {
			Authentication string `json:"authentication"`
			LocalOnly      bool   `json:"local_only"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(appState.body), &state); err != nil {
		t.Fatalf("decode app state: %v", err)
	}
	if state.MCP.Authentication != "token" || !state.MCP.LocalOnly {
		t.Errorf("app state MCP authentication/local_only = %q/%v, want token/true", state.MCP.Authentication, state.MCP.LocalOnly)
	}
	if strings.Contains(appState.body, accessTestToken) {
		t.Error("the app state holds the access token")
	}
}

// With a token the service is reached under any name, a monitoring probe
// needs none, and the browser rules other than the Host stay in force.
func TestServiceWithAccessTokenAnswersAnyHostAndKeepsTheBrowserRules(t *testing.T) {
	service := startAccessTestService(t, func(cfg *Config) { cfg.AuthToken = accessTestToken })
	with := func(host, origin string, token bool) func(*http.Request) {
		return func(request *http.Request) {
			if host != "" {
				request.Host = host
			}
			if origin != "" {
				request.Header.Set("Origin", origin)
			}
			if token {
				request.Header.Set("Authorization", "Bearer "+accessTestToken)
			}
		}
	}

	for _, host := range []string{"lens.example.org", "lens.example.org:8443", "192.0.2.10:8080", "[2001:db8::1]:8080"} {
		if response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", with(host, "", true)); response.status != http.StatusOK {
			t.Errorf("Host %q with the token = %d, want 200; body=%s", host, response.status, response.body)
		}
		response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", with(host, "", false))
		requireJSONError(t, fmt.Sprintf("Host %q without the token", host), response, http.StatusUnauthorized)
	}

	for _, test := range []struct {
		origin string
		want   int
	}{
		{origin: "http://lens.example.org", want: http.StatusOK},
		{origin: "https://lens.example.org", want: http.StatusOK},     // a TLS reverse proxy
		{origin: "https://lens.example.org:443", want: http.StatusOK}, // the default port spelled out
		{origin: "https://evil.example", want: http.StatusForbidden},
		{origin: "https://lens.example.org:8443", want: http.StatusForbidden},
		{origin: "null", want: http.StatusForbidden},
	} {
		response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", with("lens.example.org", test.origin, true))
		if response.status != test.want {
			t.Errorf("Origin %q = %d, want %d; body=%s", test.origin, response.status, test.want, response.body)
		}
	}

	// A change still needs the request header, with the token as well.
	changed := sendGuardRequest(t, http.MethodPost, service.webURL+"/api/cases/access/activate", "", with("", "", true))
	requireJSONError(t, "a change without the request header", changed, http.StatusForbidden)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		if response := sendGuardRequest(t, method, service.webURL+"/healthz", "", nil); response.status != http.StatusOK {
			t.Errorf("%s /healthz without the token = %d, want 200", method, response.status)
		}
	}
	if posted := sendGuardRequest(t, http.MethodPost, service.webURL+"/healthz", "", nil); posted.status != http.StatusUnauthorized {
		t.Errorf("POST /healthz without the token = %d, want 401", posted.status)
	}
}

// The built-in AI workers call MCP over HTTP like any client, so an open case
// hands them the token.
func TestOpenCaseGivesTheAgentWorkersTheAccessToken(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	host, err := newCaseHost(Config{
		CasesDir: filepath.Dir(caseDir), Port: 8080, MCPPort: -1, AuthToken: accessTestToken,
		ScenarioDir: filepath.Join(filepath.Dir(caseDir), "scenarios"),
	})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	service := host.runtime.agentService
	if service == nil {
		t.Fatal("open case has no agent service")
	}
	service.mu.RLock()
	token := service.mcpAuthToken
	service.mu.RUnlock()
	if token != accessTestToken {
		t.Fatalf("agent MCP token = %q, want the access token", token)
	}
}

// --bind-address decides where the service listens. The IPv6 loopback address
// shows it without opening a port to other systems.
func TestServiceListensOnTheBindAddress(t *testing.T) {
	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback on this system: %v", err)
	}
	_ = probe.Close()

	service := startAccessTestService(t, func(cfg *Config) { cfg.BindAddress = "::1" })
	if !strings.Contains(service.webURL, "[::1]") {
		t.Fatalf("service URL = %s, want the IPv6 loopback address", service.webURL)
	}
	if response := sendGuardRequest(t, http.MethodGet, service.webURL+"/api/app-state", "", nil); response.status != http.StatusOK {
		t.Errorf("GET /api/app-state on [::1] = %d, want 200; body=%s", response.status, response.body)
	}
	if connection, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", service.port), time.Second); err == nil {
		_ = connection.Close()
		t.Errorf("the service bound to ::1 also answers on 127.0.0.1:%d", service.port)
	}
}
