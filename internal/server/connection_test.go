package server

import (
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
