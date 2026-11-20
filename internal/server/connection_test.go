package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Connection names the host a client uses: loopback for a service on this
// system, the bind address when it is one address, --public-host for a
// service on every interface, and a placeholder when nothing names it.
func TestConnectionNamesTheHostClientsReach(t *testing.T) {
	for _, test := range []struct {
		name string
		cfg  Config
		want Connection
	}{
		{
			name: "loopback",
			cfg:  Config{Port: 8080, MCPPort: -1},
			want: Connection{WebURL: "http://127.0.0.1:8080", WebHostKnown: true, MCPEndpoint: "http://127.0.0.1:8080/mcp"},
		},
		{
			name: "one address",
			cfg:  Config{Port: 8080, MCPPort: 9091, BindAddress: "192.0.2.10"},
			want: Connection{WebURL: "http://192.0.2.10:8080", WebHostKnown: true, MCPEndpoint: "http://192.0.2.10:9091/mcp"},
		},
		{
			name: "every interface",
			cfg:  Config{Port: 8080, MCPPort: 0, BindAddress: "0.0.0.0", IngestListen: "0.0.0.0:9443"},
			want: Connection{WebURL: "http://<THOR_LENS_HOST>:8080", SenderEndpoint: "<THOR_LENS_HOST>:9443", SenderProtocol: "TCP"},
		},
		{
			name: "every interface with a public host",
			cfg: Config{Port: 8080, MCPPort: -1, BindAddress: "::", PublicHost: "lens.example.org",
				IngestListen: ":9443", IngestTLSCert: "receiver.crt"},
			want: Connection{WebURL: "http://lens.example.org:8080", WebHostKnown: true, MCPEndpoint: "http://lens.example.org:8080/mcp",
				SenderEndpoint: "lens.example.org:9443", SenderHostKnown: true, SenderProtocol: "TCPTLS"},
		},
		{
			name: "a public IPv6 address",
			cfg:  Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", PublicHost: "[2001:db8::7]", IngestListen: "0.0.0.0:9443"},
			want: Connection{WebURL: "http://[2001:db8::7]:8080", WebHostKnown: true, MCPEndpoint: "http://[2001:db8::7]:8080/mcp",
				SenderEndpoint: "[2001:db8::7]:9443", SenderHostKnown: true, SenderProtocol: "TCP"},
		},
		{
			// The sender address is the more specific option.
			name: "a sender address wins over the public host",
			cfg: Config{Port: 8080, MCPPort: 0, BindAddress: "0.0.0.0", PublicHost: "lens.example.org",
				IngestListen: "0.0.0.0:9443", IngestSenderAddress: "collector.example.org:19443"},
			want: Connection{WebURL: "http://lens.example.org:8080", WebHostKnown: true,
				SenderEndpoint: "collector.example.org:19443", SenderHostKnown: true, SenderProtocol: "TCP"},
		},
		{
			// A receiver on one address is reached at that address.
			name: "a receiver on one address keeps it",
			cfg:  Config{Port: 8080, MCPPort: 0, PublicHost: "lens.example.org", IngestListen: "192.0.2.10:9443"},
			want: Connection{WebURL: "http://127.0.0.1:8080", WebHostKnown: true,
				SenderEndpoint: "192.0.2.10:9443", SenderHostKnown: true, SenderProtocol: "TCP"},
		},
		{
			// --no-auth answers requests addressed to a loopback host only.
			name: "every interface without a token",
			cfg:  Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", NoAuth: true, PublicHost: "lens.example.org", IngestListen: "0.0.0.0:9443"},
			want: Connection{WebURL: "http://127.0.0.1:8080", WebHostKnown: true, MCPEndpoint: "http://127.0.0.1:8080/mcp",
				SenderEndpoint: "lens.example.org:9443", SenderHostKnown: true, SenderProtocol: "TCP"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.cfg.Connection(); got != test.want {
				t.Errorf("Connection() =\n%+v, want\n%+v", got, test.want)
			}
		})
	}
}

// The built-in AI workers keep reaching MCP on this system, whatever name
// other systems use.
func TestPublicHostLeavesTheLocalMCPEndpoint(t *testing.T) {
	endpoint, enabled := MCPEndpoint(Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", PublicHost: "lens.example.org"})
	if !enabled || endpoint != "http://127.0.0.1:8080/mcp" {
		t.Fatalf("MCPEndpoint() = %q, %v, want the loopback endpoint", endpoint, enabled)
	}
}

func TestValidateConfigChecksThePublicHost(t *testing.T) {
	service := Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", IngestMaxConnections: 1024}
	for _, host := range []string{"lens.example.org", "lens", "192.0.2.10", "2001:db8::7", "[2001:db8::7]", " lens.example.org "} {
		cfg := service
		cfg.PublicHost = host
		if err := ValidateConfig(cfg); err != nil {
			t.Errorf("ValidateConfig() with --public-host %q: %v", host, err)
		}
	}
	for host, want := range map[string]string{
		"http://lens.example.org": "without a scheme, a port or a path",
		"lens.example.org:8080":   "without a scheme, a port or a path",
		"lens.example.org/lens":   "without a scheme, a port or a path",
		"lens example":            "without a scheme, a port or a path",
		"0.0.0.0":                 "wildcard address",
		"::":                      "wildcard address",
	} {
		cfg := service
		cfg.PublicHost = host
		if err := ValidateConfig(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateConfig() with --public-host %q: error = %v, want one about %q", host, err, want)
		}
	}

	// A name for other systems needs something they can reach.
	for name, cfg := range map[string]Config{
		"a workstation":                {Port: 8080, MCPPort: -1, PublicHost: "lens.example.org"},
		"a receiver on loopback":       {Port: 8080, MCPPort: -1, PublicHost: "lens.example.org", IngestListen: "127.0.0.1:9443", IngestCase: "live-x", IngestMaxConnections: 1024},
		"--no-auth without a receiver": {Port: 8080, MCPPort: -1, PublicHost: "lens.example.org", BindAddress: "0.0.0.0", NoAuth: true},
	} {
		if err := ValidateConfig(cfg); err == nil || !strings.Contains(err.Error(), "none can reach it") {
			t.Errorf("ValidateConfig() for %s: error = %v, want a refusal of --public-host", name, err)
		}
	}
	receiver := Config{Port: 8080, MCPPort: -1, PublicHost: "lens.example.org", IngestListen: "0.0.0.0:9443", IngestCase: "live-x", IngestMaxConnections: 1024}
	if err := ValidateConfig(receiver); err != nil {
		t.Errorf("ValidateConfig() for a receiver on every interface: %v", err)
	}
}

// InspectAccess reads the token as ResolveAccess does and writes nothing: it
// serves a command that describes a service.
func TestInspectAccessWritesNoToken(t *testing.T) {
	dataDir := t.TempDir()
	cfg := Config{Port: 8080, BindAddress: "0.0.0.0", DataDir: dataDir}
	tokenFile := filepath.Join(dataDir, "config", accessTokenFileName)

	inspected, err := InspectAccess(cfg)
	if err != nil {
		t.Fatalf("InspectAccess() error = %v", err)
	}
	want := AccessSetup{Required: true, TokenFile: tokenFile, Pending: true}
	if inspected.Access != want || inspected.AuthToken != "" {
		t.Fatalf("InspectAccess() = %+v with the token %q, want %+v and none", inspected.Access, inspected.AuthToken, want)
	}
	if _, err := os.Stat(filepath.Dir(tokenFile)); !os.IsNotExist(err) {
		t.Fatalf("InspectAccess() left %s behind (stat error %v)", filepath.Dir(tokenFile), err)
	}

	resolved, err := ResolveAccess(cfg)
	if err != nil {
		t.Fatalf("ResolveAccess() error = %v", err)
	}
	inspected, err = InspectAccess(cfg)
	if err != nil {
		t.Fatalf("InspectAccess() after a start: error = %v", err)
	}
	want = AccessSetup{Required: true, TokenFile: tokenFile}
	if inspected.Access != want || inspected.AuthToken != resolved.AuthToken {
		t.Fatalf("InspectAccess() after a start = %+v, want %+v and the token of the file", inspected.Access, want)
	}

	// A workstation has no token to wait for.
	if local, err := InspectAccess(Config{Port: 8080, DataDir: dataDir}); err != nil || local.Access.Required || local.Access.Pending {
		t.Fatalf("InspectAccess() on loopback = %+v, %v, want no token", local.Access, err)
	}
}

// ReadHealth tells a THOR Lens service from another program on its port and
// from no program at all.
func TestReadHealth(t *testing.T) {
	answer := `{"status":"ok","version":"0.8","case_active":true,"receiver":{"lifecycle":"open","health":"ok","transport":"tcp"}}`
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer service.Close()
	_, portText, _ := net.SplitHostPort(service.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	// A wildcard address is asked on loopback.
	cfg := Config{Port: port, BindAddress: "0.0.0.0"}

	health, err := ReadHealth(context.Background(), cfg)
	if err != nil {
		t.Fatalf("ReadHealth() error = %v", err)
	}
	if health.Status != "ok" || health.Version != "0.8" || !health.CaseActive || health.Receiver == nil || health.Receiver.Lifecycle != "open" {
		t.Fatalf("ReadHealth() = %+v with the receiver %+v", health, health.Receiver)
	}

	answer = "<html>another program</html>"
	if _, err := ReadHealth(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "did not answer as THOR Lens") {
		t.Fatalf("ReadHealth() of another program: error = %v", err)
	}
	service.Close()
	if _, err := ReadHealth(context.Background(), cfg); err == nil {
		t.Fatal("ReadHealth() without a service: no error")
	}
}
