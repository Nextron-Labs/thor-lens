package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
)

func TestBuildServerConfigForwardsBindAddressAndAccessToken(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()
	t.Setenv(server.AccessTokenEnv, "correct-horse-battery-staple")

	serveBindAddress = "0.0.0.0"
	serveAuthTokenFile = "/secrets/lens-token"
	serveNoAuth = true
	cfg := buildServerConfig()
	if cfg.BindAddress != "0.0.0.0" || cfg.AuthTokenFile != "/secrets/lens-token" || !cfg.NoAuth ||
		cfg.AuthToken != "correct-horse-battery-staple" {
		t.Fatalf("buildServerConfig() access fields = %q %q %v %q", cfg.BindAddress, cfg.AuthTokenFile, cfg.NoAuth, cfg.AuthToken)
	}
}

// The banner says where the service listens and what a request needs. It
// shows a token only when this start wrote it.
func TestPrintServeBannerDescribesAddressAndAccess(t *testing.T) {
	const token = "correct-horse-battery-staple"
	for _, test := range []struct {
		name    string
		cfg     server.Config
		want    []string
		wantNot []string
	}{
		{
			name:    "loopback without a token",
			cfg:     server.Config{Port: 8080, MCPPort: -1},
			want:    []string{"URL:  http://127.0.0.1:8080\n", "Profile: workstation (imported files; the web interface and MCP are reachable on this system only)"},
			wantNot: []string{"Access", "Profile: service"},
		},
		{
			// The receiver alone makes it a service, whoever reaches the web interface.
			name:    "loopback with the receiver",
			cfg:     server.Config{Port: 8080, MCPPort: -1, IngestListen: "0.0.0.0:9443"},
			want:    []string{"URL:  http://127.0.0.1:8080\n", "Profile: service (receives THOR scans; the web interface and MCP are reachable on this system only)"},
			wantNot: []string{"Access", "Profile: workstation"},
		},
		{
			name: "every interface with the receiver",
			cfg: server.Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", IngestListen: "0.0.0.0:9443", AuthToken: token,
				Access: server.AccessSetup{Resolved: true, Required: true, TokenFile: "/data/config/auth-token"}},
			want:    []string{"Profile: service (receives THOR scans; the web interface and MCP are reachable from other systems)"},
			wantNot: []string{"Profile: workstation"},
		},
		{
			name: "every interface with a new token",
			cfg: server.Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", AuthToken: token,
				Access: server.AccessSetup{Resolved: true, Required: true, Generated: true, TokenFile: "/data/config/auth-token"}},
			want: []string{
				"URL:  http://<address of this system>:8080 (listening on every interface, 0.0.0.0:8080)",
				"Profile: service (the web interface and MCP are reachable from other systems)",
				"Access: the web interface, the API and MCP need the access token (see below)",
				"MCP:  http://127.0.0.1:8080/mcp",
				// The token stands on a line of its own, so that it can be
				// copied without the words around it, and is explained.
				"   Access token (new, shown only this once):\n\n       " + token + "\n\n",
				"The access token is the password of this service. There is no user name.",
				"Browser:   open the URL and paste the token on the sign-in page",
				"MCP, API:  send the header \"Authorization: Bearer <token>\"",
				"Later:     it is kept in /data/config/auth-token; delete that file and restart for a new token",
			},
		},
		{
			name: "a token that an earlier start wrote",
			cfg: server.Config{Port: 8080, MCPPort: -1, BindAddress: "192.0.2.10", AuthToken: token,
				Access: server.AccessSetup{Resolved: true, Required: true, TokenFile: "/data/config/auth-token"}},
			want: []string{"URL:  http://192.0.2.10:8080\n", "Access token: not shown again, it is kept in /data/config/auth-token",
				"Browser:   open the URL and paste the token on the sign-in page",
				// The start that showed the token may be out of reach.
				"Read it:   cat /data/config/auth-token\n",
				"in a container: docker exec <container> cat /data/config/auth-token\n"},
			wantNot: []string{token, "Later:"},
		},
		{
			name: "a token from the environment",
			cfg: server.Config{Port: 8080, MCPPort: -1, AuthToken: token,
				Access: server.AccessSetup{Resolved: true, Required: true}},
			want: []string{"URL:  http://127.0.0.1:8080\n", "Access token: the one set in " + server.AccessTokenEnv,
				"MCP, API:  send the header \"Authorization: Bearer <token>\""},
			wantNot: []string{token, "Later:", "Read it:"},
		},
		{
			name: "every interface without a token",
			cfg: server.Config{Port: 8080, MCPPort: -1, BindAddress: "::", NoAuth: true,
				Access: server.AccessSetup{Resolved: true}},
			want: []string{
				"URL:  http://<address of this system>:8080 (listening on every interface, [::]:8080)",
				"Access: no token (--no-auth). Only requests addressed to 127.0.0.1 or localhost are answered",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			printServeBanner(&stdout, &stderr, test.cfg, nil)
			text := stdout.String()
			for _, want := range test.want {
				if !strings.Contains(text, want) {
					t.Errorf("banner lacks %q:\n%s", want, text)
				}
			}
			for _, wantNot := range test.wantNot {
				if strings.Contains(text, wantNot) {
					t.Errorf("banner holds %q:\n%s", wantNot, text)
				}
			}
		})
	}
}
