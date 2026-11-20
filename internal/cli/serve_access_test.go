package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/NextronSystems/thor-lens/internal/version"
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

// The start output says where the service is reached and what a request
// needs. Output that is kept, such as a container log, shows a token only
// when this start wrote it; a terminal shows the token of a file every time.
func TestPrintServeBannerDescribesAddressAndAccess(t *testing.T) {
	const token = "correct-horse-battery-staple"
	const tokenFile = "/data/config/auth-token"
	earlierToken := server.Config{Port: 8080, MCPPort: -1, BindAddress: "192.0.2.10", AuthToken: token,
		Access: server.AccessSetup{Resolved: true, Required: true, TokenFile: tokenFile}}
	everyInterface := server.Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", AuthToken: token,
		Access: server.AccessSetup{Resolved: true, Required: true, TokenFile: tokenFile}}
	withPublicHost := everyInterface
	withPublicHost.PublicHost, withPublicHost.IngestListen, withPublicHost.IngestCase = "lens.example.org", "0.0.0.0:9443", "live-x"
	newToken := everyInterface
	newToken.Access.Generated = true

	for _, test := range []struct {
		name        string
		cfg         server.Config
		environment startEnvironment
		want        []string
		wantNot     []string
	}{
		{
			name: "loopback without a token",
			cfg:  server.Config{Port: 8080, MCPPort: -1},
			want: []string{
				"  THOR Lens " + version.Version + " | workstation mode | this system only, no login\n",
				"  http://127.0.0.1:8080\n",
				"Claude Code    claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp\n",
				"Codex          codex mcp add thor-lens --url http://127.0.0.1:8080/mcp\n",
				"Status         works once a case is open\n",
			},
			wantNot: []string{"Access token", "service mode", "Authorization", "Send THOR scans"},
		},
		{
			// The receiver alone makes it a service, whoever reaches the web interface.
			name: "loopback with the receiver",
			cfg:  server.Config{Port: 8080, MCPPort: -1, IngestListen: "0.0.0.0:9443", IngestCase: "live-x"},
			want: []string{
				"| service mode | this system only, no login\n",
				"  http://127.0.0.1:8080\n",
				// It listens on every interface and cannot name its address.
				"sudo ./thor-linux-64 --remote-log <THOR_LENS_HOST>:9443:JSON:TCP\n",
				"Host           Put the name or IP address of this system in place of <THOR_LENS_HOST>.\n",
				"               Start with --public-host <name> or --ingest-sender-address <name>:<port> for commands that are ready to copy.\n",
			},
			// A receiver opens its case by itself.
			wantNot: []string{"Access token", "workstation mode", "Load a THOR log"},
		},
		{
			name: "every interface with a new token",
			cfg:  newToken,
			want: []string{
				"| service mode | reachable from other systems\n",
				"  http://<THOR_LENS_HOST>:8080\n",
				"Start with --public-host <name> for commands that are ready to copy.\n",
				// The token stands on a line of its own, so that it can be
				// copied without the words around it, and is explained.
				"--- Access token ---",
				"\n  " + token + "\n  New token, kept in " + tokenFile + ".\n  Delete that file and restart for another one.\n",
				"It is the password of this service. There is no user name.\n",
				"Endpoint       http://<THOR_LENS_HOST>:8080/mcp\n",
				// No command holds the token; the clients read a variable.
				"Token          export THORLENS_AUTH_TOKEN=<access token>\n",
				"Claude Code    claude mcp add --transport http --scope project thor-lens http://<THOR_LENS_HOST>:8080/mcp --header 'Authorization: Bearer ${THORLENS_AUTH_TOKEN}'\n",
				"Codex          codex mcp add thor-lens --url http://<THOR_LENS_HOST>:8080/mcp --bearer-token-env-var THORLENS_AUTH_TOKEN\n",
				`curl -H 'Expect:' -H 'X-THOR-Lens-Request: 1' -H "Authorization: Bearer $THORLENS_AUTH_TOKEN" -F case_name=incident-1`,
			},
			wantNot: []string{"Show it"},
		},
		{
			name: "every interface with --public-host",
			cfg:  withPublicHost,
			want: []string{
				"  http://lens.example.org:8080\n",
				"Linux          sudo ./thor-linux-64 --remote-log lens.example.org:9443:JSON:TCP\n",
				"Endpoint       http://lens.example.org:8080/mcp\n",
			},
			wantNot: []string{server.HostPlaceholder, "--public-host"},
		},
		{
			name:        "the addresses of this system stand in for an unknown host",
			cfg:         everyInterface,
			environment: startEnvironment{addresses: []string{"10.20.3.17", "192.168.1.20"}},
			want:        []string{"Addresses of this system: 10.20.3.17, 192.168.1.20\n"},
		},
		{
			name:        "a container names its host and its environment variable",
			cfg:         everyInterface,
			environment: startEnvironment{inContainer: true},
			want: []string{
				"Put the name or IP address of the container host in place of <THOR_LENS_HOST>.\n",
				"Start with -e THORLENS_PUBLIC_HOST=<name> for commands that are ready to copy.\n",
				"Show it        docker exec <container> cat " + tokenFile + "\n",
			},
			wantNot: []string{"Addresses of this system"},
		},
		{
			name: "a token that an earlier start wrote, in kept output",
			cfg:  earlierToken,
			want: []string{
				"  http://192.0.2.10:8080\n",
				"Not shown here, it is kept in " + tokenFile + ".\n",
				// The start that showed the token may be out of reach.
				"Show it        cat " + tokenFile + "\n",
			},
			wantNot: []string{token, "New token", "docker exec"},
		},
		{
			name:        "a token that an earlier start wrote, on a terminal",
			cfg:         earlierToken,
			environment: startEnvironment{terminal: true},
			want:        []string{"\n  " + token + "\n  Kept in " + tokenFile + ".\n", "Stop with Ctrl+C\n"},
			wantNot:     []string{"Show it", "New token"},
		},
		{
			name:        "a container with the host name its runtime gave it",
			cfg:         earlierToken,
			environment: startEnvironment{inContainer: true, containerID: "3f2a9c1b7d4e"},
			want:        []string{"Show it        docker exec 3f2a9c1b7d4e cat " + tokenFile + "\n"},
			wantNot:     []string{token},
		},
		{
			// Whoever set the variable has the token; a terminal does not repeat it.
			name: "a token from the environment",
			cfg: server.Config{Port: 8080, MCPPort: -1, AuthToken: token,
				Access: server.AccessSetup{Resolved: true, Required: true}},
			environment: startEnvironment{terminal: true},
			want: []string{
				"| workstation mode | this system only, access token required\n",
				"  http://127.0.0.1:8080\n",
				"The one set in " + server.AccessTokenEnv + ".\n",
			},
			wantNot: []string{token, "Show it", "Kept in"},
		},
		{
			name: "every interface without a token",
			cfg: server.Config{Port: 8080, MCPPort: -1, BindAddress: "::", NoAuth: true,
				Access: server.AccessSetup{Resolved: true}},
			want: []string{
				"| service mode | local requests only (--no-auth)\n",
				"  http://[::1]:8080\n",
				"Only requests addressed to 127.0.0.1 or localhost are answered (--no-auth),\n",
			},
			wantNot: []string{"Access token", server.HostPlaceholder, "Authorization"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			printServeBanner(&stdout, &stderr, test.cfg, nil, test.environment)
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

// The start output is plain ASCII, so that a Windows console and a log
// collector show it as written, and its dividing lines have one length.
func TestPrintServeBannerIsPlainASCIIWithEvenDividers(t *testing.T) {
	cfg := server.Config{Port: 8080, MCPPort: -1, BindAddress: "0.0.0.0", IngestListen: "0.0.0.0:9443", IngestCase: "live-x",
		IngestLogTimezone: "Europe/Berlin", IngestAllowCIDRs: []string{"0.0.0.0/0"}, MCPLegacySSE: true, DataDir: "/data",
		CasesDir: "/data/cases", ScenarioDir: "/playbooks", QueryMemoryMiB: 2048, QueryTempDir: "/spill",
		AuthToken: "correct-horse-battery-staple",
		Access:    server.AccessSetup{Resolved: true, Required: true, Generated: true, TokenFile: "/data/config/auth-token"}}
	for _, caseDir := range []string{"", "/data/cases/demo"} {
		cfg.CaseDir = caseDir
		var stdout, stderr bytes.Buffer
		printServeBanner(&stdout, &stderr, cfg, nil, startEnvironment{terminal: true, addresses: []string{"10.20.3.17"}})
		text := stdout.String()
		for index, character := range text {
			if character > 126 || (character < 32 && character != '\n') {
				t.Fatalf("banner holds the non-ASCII or control character %q at byte %d:\n%s", character, index, text)
			}
		}
		dividers := 0
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "===") {
				dividers++
				if len(line) != bannerWidth {
					t.Errorf("divider %q has %d characters, want %d", line, len(line), bannerWidth)
				}
			}
			if line != strings.TrimRight(line, " ") {
				t.Errorf("line %q ends in blanks", line)
			}
		}
		if dividers < 6 {
			t.Errorf("banner has %d dividers, want the head, the sections and the end:\n%s", dividers, text)
		}
		if !strings.Contains(text, "Timezone       log times without a zone are read as Europe/Berlin\n") {
			t.Errorf("banner does not name the timezone that differs from the default:\n%s", text)
		}
	}
}
