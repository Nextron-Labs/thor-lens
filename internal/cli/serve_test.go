package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/spf13/cobra"
)

func TestValidateServeOptionsAllowsHTTPWithoutCase(t *testing.T) {
	if err := validateServeOptions("", false); err != nil {
		t.Fatalf("validateServeOptions() error = %v, want nil", err)
	}
}

func TestValidateServeOptionsRequiresCaseForMCPStdio(t *testing.T) {
	err := validateServeOptions("", true)
	if err == nil || !strings.Contains(err.Error(), "--case is required when --mcp-stdio is used") {
		t.Fatalf("validateServeOptions() error = %v, want clear --case requirement", err)
	}
}

func TestValidateServeOptionsValidatesExplicitCase(t *testing.T) {
	caseDir := t.TempDir()

	err := validateServeOptions(caseDir, false)
	if err == nil || !strings.Contains(err.Error(), "missing meta.json") {
		t.Fatalf("validateServeOptions() error = %v, want missing meta.json", err)
	}

	writeEmptyFile(t, filepath.Join(caseDir, "meta.json"))
	err = validateServeOptions(caseDir, false)
	if err == nil || !strings.Contains(err.Error(), "missing events/") {
		t.Fatalf("validateServeOptions() error = %v, want missing events/", err)
	}

	if err := os.Mkdir(filepath.Join(caseDir, "events"), 0755); err != nil {
		t.Fatalf("create events directory: %v", err)
	}
	if err := validateServeOptions(caseDir, false); err != nil {
		t.Fatalf("validateServeOptions() error = %v, want nil", err)
	}
}

func TestBuildServerConfigIncludesCasesDir(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()

	serveCase = "/tmp/cases/demo"
	serveCasesDir = "/tmp/cases"
	servePort = 9090
	serveIngestListen = "127.0.0.1:9443"
	serveIngestSenderAddress = "lens.example.org:9443"
	serveIngestCase = "incoming"
	serveIngestTLSCert = "receiver.crt"
	serveIngestTLSKey = "receiver.key"
	serveIngestAllowCIDRs = []string{"127.0.0.0/8"}
	serveIngestLogTimezone = "Europe/Berlin"
	serveIngestMaxConnections = 2048
	serveMCPLegacySSE = true

	cfg := buildServerConfig()
	if cfg.CaseDir != serveCase || cfg.CasesDir != serveCasesDir || cfg.Port != servePort || !cfg.MCPLegacySSE {
		t.Fatalf("buildServerConfig() = %#v, want case, cases directory, port, and --mcp-legacy-sse forwarded", cfg)
	}
	if cfg.IngestListen != serveIngestListen || cfg.IngestSenderAddress != serveIngestSenderAddress ||
		cfg.IngestCase != serveIngestCase ||
		cfg.IngestTLSCert != serveIngestTLSCert || cfg.IngestTLSKey != serveIngestTLSKey ||
		len(cfg.IngestAllowCIDRs) != 1 || cfg.IngestAllowCIDRs[0] != "127.0.0.0/8" ||
		cfg.IngestLogTimezone != "Europe/Berlin" ||
		cfg.IngestMaxConnections != 2048 {
		t.Fatalf("buildServerConfig() ingestion fields = %#v", cfg)
	}
}

func TestValidateServeConfigNetworkIngestionSafety(t *testing.T) {
	tests := []struct {
		name    string
		cfg     server.Config
		wantErr string
	}{
		{name: "loopback TCP without TLS", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 1024}},
		{name: "sender hostname", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "lens.example.org:9443", IngestCase: "incoming", IngestMaxConnections: 1024}},
		{name: "sender IPv6", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "[2001:db8::10]:9443", IngestCase: "incoming", IngestMaxConnections: 1024}},
		{name: "sender address requires listener", cfg: server.Config{IngestSenderAddress: "lens.example.org:9443"}, wantErr: "--ingest-listen"},
		{name: "sender address rejects scheme", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "tls://lens.example.org:9443", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "invalid --ingest-sender-address"},
		{name: "sender address requires host", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: ":9443", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "host is required"},
		{name: "sender address rejects zero port", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "lens.example.org:0", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "invalid --ingest-sender-address port"},
		{name: "sender address rejects excessive port", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "lens.example.org:65536", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "invalid --ingest-sender-address port"},
		{name: "sender address rejects IPv4 wildcard", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "0.0.0.0:9443", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "wildcard hosts are not reachable"},
		{name: "sender address rejects IPv6 wildcard", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestSenderAddress: "[::]:9443", IngestCase: "incoming", IngestMaxConnections: 1024}, wantErr: "wildcard hosts are not reachable"},
		{name: "case required", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestMaxConnections: 1024}, wantErr: "--ingest-case"},
		{name: "tls pair", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestTLSCert: "receiver.crt", IngestMaxConnections: 1024}, wantErr: "provided together"},
		{name: "non-loopback uses open default", cfg: server.Config{IngestListen: "0.0.0.0:9443", IngestCase: "incoming", IngestTLSCert: "receiver.crt", IngestTLSKey: "receiver.key", IngestMaxConnections: 1024}},
		{name: "non-loopback TCP without TLS", cfg: server.Config{IngestListen: "0.0.0.0:9443", IngestCase: "incoming", IngestAllowCIDRs: []string{"10.0.0.0/8"}, IngestMaxConnections: 1024}},
		{name: "invalid cidr", cfg: server.Config{IngestListen: "0.0.0.0:9443", IngestCase: "incoming", IngestTLSCert: "receiver.crt", IngestTLSKey: "receiver.key", IngestAllowCIDRs: []string{"not-a-cidr"}, IngestMaxConnections: 1024}, wantErr: "invalid --ingest-allow-cidr"},
		{name: "invalid log timezone", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestLogTimezone: "Mars/Olympus", IngestMaxConnections: 1024}, wantErr: "--ingest-log-timezone"},
		{name: "invalid log timezone without receiver", cfg: server.Config{IngestLogTimezone: "Mars/Olympus"}, wantErr: "--ingest-log-timezone"},
		{name: "zero max connections", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming"}, wantErr: "--ingest-max-connections"},
		{name: "excessive max connections", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 65537}, wantErr: "--ingest-max-connections"},
		{name: "per-source limit above max connections", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 8, IngestMaxConnectionsPerSource: 9}, wantErr: "--ingest-max-connections-per-source"},
		{name: "negative per-source limit", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 8, IngestMaxConnectionsPerSource: -1}, wantErr: "--ingest-max-connections-per-source"},
		{name: "per-source limit of max connections", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 8, IngestMaxConnectionsPerSource: 8}},
		{name: "more scans per connection than per session", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 1024, IngestLimits: server.IngestLimits{MaxScans: 10, MaxScansPerConnection: 11}}, wantErr: "--ingest-max-scans-per-connection"},
		{name: "negative free space", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 1024, IngestLimits: server.IngestLimits{MinFreeBytes: mebibytes(-1)}}, wantErr: "--ingest-min-free-mib"},
		{name: "free space beyond the byte range", cfg: server.Config{IngestListen: "127.0.0.1:9443", IngestCase: "incoming", IngestMaxConnections: 1024, IngestLimits: server.IngestLimits{MinFreeBytes: mebibytes(1 << 50)}}, wantErr: "--ingest-min-free-mib"},
		{name: "max agent runs above the limit", cfg: server.Config{MaxAgentRuns: 65}, wantErr: "--max-agent-runs must be between 1 and 64"},
		{name: "negative max agent runs", cfg: server.Config{MaxAgentRuns: -1}, wantErr: "--max-agent-runs must be between 1 and 64"},
		{name: "max agent runs at the limit", cfg: server.Config{MaxAgentRuns: 64}},
		{name: "secured non-loopback", cfg: server.Config{IngestListen: "0.0.0.0:9443", IngestCase: "incoming", IngestTLSCert: "receiver.crt", IngestTLSKey: "receiver.key", IngestAllowCIDRs: []string{"10.0.0.0/8"}, IngestMaxConnections: 65536}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateServeConfig(test.cfg)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateServeConfig() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateServeConfig() error = %v, want %q", err, test.wantErr)
			}
		})
	}
	if err := server.ValidateConfig(server.Config{
		CaseDir: "/case", MCPStdio: true,
		IngestListen: "127.0.0.1:9443", IngestCase: "incoming",
	}); err == nil || !strings.Contains(err.Error(), "cannot be used with --mcp-stdio") {
		t.Fatalf("stdio ingestion validation error = %v", err)
	}
}

// --ingest-case refuses a new case name that is not a valid Windows folder
// name, as import --case does, as a mistake in the command line. A name that a
// receive session or a case directory already uses keeps working.
func TestValidateServeConfigAppliesNewCaseNameRulesToIngestCase(t *testing.T) {
	casesDir := t.TempDir()
	cfg := server.Config{CasesDir: casesDir, IngestListen: "127.0.0.1:9443", IngestMaxConnections: 1024}
	for _, name := range []string{"CON", "a:b", "report."} {
		rule := timeline.ValidateNewCaseName(name)
		if rule == nil {
			t.Fatalf("timeline.ValidateNewCaseName(%q) = nil, want an error", name)
		}
		cfg.IngestCase = name
		err := validateServeConfig(cfg)
		var usage *usageError
		if want := "invalid --ingest-case: " + rule.Error(); err == nil || err.Error() != want || !errors.As(err, &usage) {
			t.Errorf("validateServeConfig() with new --ingest-case %q: error = %v, want the usage error %q", name, err, want)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, dir := range []string{filepath.Join(casesDir, ".incoming", "CON"), filepath.Join(casesDir, "a:b")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"CON", "a:b"} {
		cfg.IngestCase = name
		if err := validateServeConfig(cfg); err != nil {
			t.Errorf("validateServeConfig() with existing --ingest-case %q: error = %v, want nil", name, err)
		}
	}
}

func TestPrintServeBannerShowsSafeIngestionEndpoint(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{
		CasesDir:            "/evidence/cases",
		Port:                8080,
		MCPPort:             0,
		IngestListen:        "0.0.0.0:9443",
		IngestSenderAddress: "lens.example.org:9443",
		IngestCase:          "incoming",
		IngestTLSCert:       "/secrets/receiver.crt",
		IngestTLSKey:        "/secrets/receiver.key",
		IngestAllowCIDRs:    []string{"10.20.0.0/16"},
		IngestLogTimezone:   "UTC",
	}, nil, startEnvironment{})
	text := stdout.String()
	for _, want := range []string{
		"Status         receiver listening on 0.0.0.0:9443\n",
		// The THOR calls name the address senders reach, and TLS.
		"Linux          sudo ./thor-linux-64 --remote-log lens.example.org:9443:JSON:TCPTLS\n",
		`Windows        .\thor64.exe --remote-log lens.example.org:9443:JSON:TCPTLS` + "\n",
		"macOS          sudo ./thor-macosx --remote-log lens.example.org:9443:JSON:TCPTLS\n",
		"Case           incoming, opens with the first scan\n",
		// The received logs stay usable outside THOR Lens; the call names
		// the cases directory, which is not ./cases here.
		"Raw logs       kept as received, one file per scan; copy them with\n",
		"               thorlens export-logs --case incoming --out <folder> --cases-dir /evidence/cases\n",
		"Senders        10.20.0.0/16\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner does not show resolved receiver setting %q:\n%s", want, text)
		}
	}
	// Encrypted and restricted: nothing to warn about, and the default
	// timezone is not worth a line.
	for _, unwanted := range []string{"Warning", "Timezone", server.HostPlaceholder} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("banner holds %q:\n%s", unwanted, text)
		}
	}
	for _, secret := range []string{"/secrets/receiver.crt", "/secrets/receiver.key"} {
		if strings.Contains(text, secret) {
			t.Fatalf("banner leaked %q:\n%s", secret, text)
		}
	}
	if stderr.Len() != 0 {
		t.Fatalf("banner unexpectedly wrote to stderr: %s", stderr.String())
	}
}

// export-logs finds ./cases, and the cases a container's environment names,
// by itself, so the call the start output shows leaves the directory out.
func TestExportLogsCommandNamesTheCasesDirectoryOnlyWhenNeeded(t *testing.T) {
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const plain = "thorlens export-logs --case incoming --out <folder>"
	if got := exportLogsCommand(server.Config{IngestCase: "incoming", CasesDir: filepath.Join(working, "cases")}); got != plain {
		t.Errorf("command for ./cases = %q, want %q", got, plain)
	}
	if got := exportLogsCommand(server.Config{IngestCase: "incoming", CasesDir: "/srv/lens/cases"}); got != plain+" --cases-dir /srv/lens/cases" {
		t.Errorf("command for another cases directory = %q", got)
	}
	t.Setenv("THORLENS_DATA_DIR", "/srv/lens")
	if got := exportLogsCommand(server.Config{IngestCase: "incoming", CasesDir: "/srv/lens/cases"}); got != plain {
		t.Errorf("command with THORLENS_DATA_DIR = %q, want %q", got, plain)
	}
}

func TestPrintServeBannerMakesUnencryptedDefaultVisible(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{
		CasesDir:             "cases",
		Port:                 8080,
		MCPPort:              0,
		IngestListen:         "192.168.178.36:9443",
		IngestCase:           "live-thor-network-2026-08-23",
		IngestAllowCIDRs:     []string{"0.0.0.0/0"},
		IngestLogTimezone:    "UTC",
		IngestMaxConnections: 1024,
	}, nil, startEnvironment{})
	text := stdout.String()
	for _, want := range []string{
		"Status         receiver listening on 192.168.178.36:9443\n",
		"sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP\n",
		"Case           live-thor-network-2026-08-23, opens with the first scan\n",
		"Warning        not encrypted, and any system that reaches port 9443 may send\n",
		"               restrict with --ingest-allow-cidr <CIDR>\n",
		"               encrypt with --ingest-tls-cert and --ingest-tls-key\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner does not contain %q:\n%s", want, text)
		}
	}
	if stderr.Len() != 0 {
		t.Fatalf("banner unexpectedly wrote to stderr: %s", stderr.String())
	}
}

func TestPrintServeBannerWithoutCaseShowsBrowserWorkflow(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{
		CasesDir: "/evidence/cases",
		Port:     8080,
		MCPPort:  0,
	}, nil, startEnvironment{})

	text := stdout.String()
	for _, want := range []string{
		"--- Web interface ---",
		"  http://127.0.0.1:8080\n",
		"Cases          /evidence/cases\n",
		"Status         nothing is open yet\n",
		"Browser        open the web interface and import the file there\n",
		// One upload from a shell imports and opens the case.
		"Shell          curl -H 'Expect:' -H 'X-THOR-Lens-Request: 1' -F case_name=incident-1 -F file=@host1_thor_audit.jsonl.zst http://127.0.0.1:8080/api/imports\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "--- Case ") {
		t.Fatalf("no-case banner contains an empty Case section:\n%s", text)
	}
	if stderr.Len() != 0 {
		t.Fatalf("no-case HTTP banner unexpectedly wrote to stderr: %s", stderr.String())
	}
}

func TestPrintServeBannerAdvertisesPreferredMCPHTTPRoute(t *testing.T) {
	tests := []struct {
		name string
		cfg  server.Config
		want string
	}{
		{name: "same port", cfg: server.Config{Port: 8080, MCPPort: -1}, want: "Endpoint       http://127.0.0.1:8080/mcp\n"},
		{name: "explicit same port", cfg: server.Config{Port: 8080, MCPPort: 8080}, want: "Endpoint       http://127.0.0.1:8080/mcp\n"},
		{name: "separate port", cfg: server.Config{Port: 8080, MCPPort: 9091}, want: "Endpoint       http://127.0.0.1:9091/mcp\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			printServeBanner(&stdout, &stderr, test.cfg, nil, startEnvironment{})
			if !strings.Contains(stdout.String(), test.want) {
				t.Fatalf("banner does not contain %q:\n%s", test.want, stdout.String())
			}
			if strings.Contains(stdout.String(), "/mcp/sse") {
				t.Fatalf("banner still advertises the compatibility route:\n%s", stdout.String())
			}
		})
	}
}

func TestPrintServeBannerNamesTheLegacySSERouteOnlyWhenOptedIn(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{Port: 8080, MCPPort: 9091, MCPLegacySSE: true}, nil, startEnvironment{})
	if want := "Legacy SSE     http://127.0.0.1:9091/mcp/sse\n"; !strings.Contains(stdout.String(), want) {
		t.Fatalf("banner does not contain %q:\n%s", want, stdout.String())
	}
}

// The banner says whether the receiver listens, and why it does not.
func TestPrintServeBannerSaysWhetherTheReceiverListens(t *testing.T) {
	cfg := server.Config{Port: 8080, MCPPort: 0, IngestListen: "127.0.0.1:9443", IngestCase: "live-x"}
	for _, test := range []struct {
		receiver *server.ReceiverStart
		want     string
	}{
		{&server.ReceiverStart{Listening: true, Address: "127.0.0.1:9443"}, "  Status         receiver listening on 127.0.0.1:9443\n"},
		{
			&server.ReceiverStart{Reason: "its session is finalization failed; seal it again in Operations"},
			"  Status         receiver NOT listening on 127.0.0.1:9443: its session is finalization failed; seal it again in Operations\n",
		},
	} {
		var stdout, stderr bytes.Buffer
		printServeBanner(&stdout, &stderr, cfg, test.receiver, startEnvironment{})
		if !strings.Contains(stdout.String(), test.want) {
			t.Errorf("banner does not contain %q:\n%s", test.want, stdout.String())
		}
	}
}

func TestPrintServeBannerOmitsDisabledMCP(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{Port: 8080, MCPPort: 0, CaseDir: "/evidence/cases/incident"}, nil, startEnvironment{})
	if strings.Contains(stdout.String(), "MCP") || strings.Contains(stdout.String(), "/mcp") {
		t.Fatalf("banner advertises MCP although it is disabled:\n%s", stdout.String())
	}
}

func TestPrintServeBannerExplainsReceiverCaseActivation(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{
		Port:         8080,
		MCPPort:      -1,
		IngestListen: "127.0.0.1:9443",
		IngestCase:   "live-receiver",
	}, nil, startEnvironment{})

	banner := stdout.String()
	for _, want := range []string{
		"Case           live-receiver, opens with the first scan\n",
		"Senders        this system only\n",
		"Status         works once the first scan has arrived\n",
		"Endpoint       http://127.0.0.1:8080/mcp\n",
	} {
		if !strings.Contains(banner, want) {
			t.Fatalf("receiver banner does not contain %q:\n%s", want, banner)
		}
	}
}

func TestServeFlagDefaults(t *testing.T) {
	for name, want := range map[string]string{
		"port":                   "8080",
		"cases-dir":              "",
		"scenario-dir":           "",
		"data-dir":               "",
		"query-memory-mib":       "0",
		"query-temp-dir":         "",
		"ingest-sender-address":  "",
		"ingest-log-timezone":    "UTC",
		"ingest-max-connections": "1024",
		"max-agent-runs":         "4",
	} {
		flag := serveCmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("serve flag --%s is missing", name)
		}
		if flag.DefValue != want {
			t.Fatalf("serve --%s default = %q, want %q", name, flag.DefValue, want)
		}
	}
	for _, name := range []string{"ingest-listen", "ingest-sender-address", "ingest-case", "ingest-tls-cert", "ingest-tls-key", "ingest-allow-cidr", "ingest-log-timezone", "ingest-max-connections"} {
		if serveCmd.Flags().Lookup(name) == nil {
			t.Fatalf("serve flag --%s is missing", name)
		}
	}
	for name, want := range map[string]string{
		"ingest-max-scans": "10000", "ingest-max-scans-per-connection": "1000", "ingest-max-diagnostics-mib": "64",
		"ingest-max-session-mib": "0", "ingest-min-free-mib": "1024",
	} {
		if flag := serveCmd.Flags().Lookup(name); flag == nil || flag.DefValue != want {
			t.Fatalf("serve flag --%s = %+v, want the default %s", name, flag, want)
		}
	}
	if usage := serveCmd.Flags().Lookup("mcp-port").Usage; !strings.Contains(usage, "separate port on --bind-address") ||
		!strings.Contains(usage, "/mcp") {
		t.Fatalf("serve --mcp-port help does not explain the preferred endpoint and listener scope: %q", usage)
	}
	if usage := serveCmd.Flags().Lookup("ingest-allow-cidr").Usage; !strings.Contains(usage, "Restrict network ingestion") ||
		!strings.Contains(usage, "every reachable source") {
		t.Fatalf("serve --ingest-allow-cidr help does not explain the open default: %q", usage)
	}
	for _, name := range []string{"ingest-allow-insecure", "ingest-advertise-address", "ingest-stale-after", "web-dir"} {
		if serveCmd.Flags().Lookup(name) != nil {
			t.Fatalf("obsolete serve flag --%s is still exposed", name)
		}
	}

	caseFlag := serveCmd.Flags().Lookup("case")
	if caseFlag == nil {
		t.Fatal("serve flag --case is missing")
	}
	if _, required := caseFlag.Annotations[cobra.BashCompOneRequiredFlag]; required {
		t.Fatal("serve --case is still marked as required")
	}
}

// The legacy SSE transport is an explicit opt-in: --mcp-legacy-sse is off by
// default and its help names the routes it adds.
func TestServeLegacySSEFlagIsOffByDefault(t *testing.T) {
	flag := serveCmd.Flags().Lookup("mcp-legacy-sse")
	if flag == nil {
		t.Fatal("serve flag --mcp-legacy-sse is missing")
	}
	if flag.Value.Type() != "bool" || flag.DefValue != "false" {
		t.Fatalf("serve --mcp-legacy-sse = %s, default %q; want a bool that defaults to false", flag.Value.Type(), flag.DefValue)
	}
	if !strings.Contains(flag.Usage, "/mcp/sse") || !strings.Contains(flag.Usage, "/mcp/message") {
		t.Fatalf("serve --mcp-legacy-sse help does not name the routes it adds: %q", flag.Usage)
	}
}

func TestImportCasesDirDefaultsToSharedLocation(t *testing.T) {
	flag := importCmd.Flags().Lookup("cases-dir")
	if flag == nil {
		t.Fatal("import flag --cases-dir is missing")
	}
	if flag.DefValue != defaultCasesDir {
		t.Fatalf("import --cases-dir default = %q, want %q", flag.DefValue, defaultCasesDir)
	}
}

// The help texts describe what the commands accept and do.
func TestHelpTextsDescribeTheCommands(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want []string
	}{
		{
			name: "thorlens",
			text: rootCmd.Long,
			want: []string{
				"audit trails and standard THOR JSON logs",
				"network receiver",
				"two modes", "Workstation:", "Service:",
				"thorlens serve --bind-address 0.0.0.0 --ingest-listen 0.0.0.0:9443",
				"Exit status: 0 on success, 1 when the command fails, 2 when the command line is wrong",
			},
		},
		{
			name: "serve",
			text: serveCmd.Long,
			want: []string{"/mcp (preferred)", "--mcp-legacy-sse", "/mcp/sse and /mcp/message", "off by default", "separate port of --bind-address", "--ingest-listen", "--bind-address 0.0.0.0", "THORLENS_AUTH_TOKEN", "--auth-token-file", "not encrypted",
				"Modes:", "Workstation, the default: imported THOR logs", "Service: --ingest-listen, --bind-address or both"},
		},
		{
			name: "import --log-timezone",
			text: importCmd.Flags().Lookup("log-timezone").Usage,
			want: []string{"zone-less timestamps extracted from log lines"},
		},
	} {
		// Compare the words, whatever the line breaks.
		words := strings.Join(strings.Fields(test.text), " ")
		for _, want := range test.want {
			if !strings.Contains(words, want) {
				t.Errorf("%s help does not contain %q:\n%s", test.name, want, test.text)
			}
		}
		for _, line := range strings.Split(test.text, "\n") {
			if line != strings.TrimRight(line, " \t") {
				t.Errorf("%s help has a line with trailing whitespace: %q", test.name, line)
			}
		}
	}
}

func captureServeFlags() func() {
	oldCase := serveCase
	oldCasesDir := serveCasesDir
	oldPort := servePort
	oldMCPStdio := serveMCPStdio
	oldMCPPort := serveMCPPort
	oldMCPLegacySSE := serveMCPLegacySSE
	oldScenarioDir := serveScenarioDir
	oldDataDir := serveDataDir
	oldQueryMemoryMiB, oldQueryTempDir := serveQueryMemoryMiB, serveQueryTempDir
	oldBindAddress, oldAuthTokenFile, oldNoAuth, oldPublicHost := serveBindAddress, serveAuthTokenFile, serveNoAuth, servePublicHost
	oldIngestListen := serveIngestListen
	oldIngestSenderAddress := serveIngestSenderAddress
	oldIngestCase := serveIngestCase
	oldIngestTLSCert := serveIngestTLSCert
	oldIngestTLSKey := serveIngestTLSKey
	oldIngestAllowCIDRs := append([]string(nil), serveIngestAllowCIDRs...)
	oldIngestLogTimezone := serveIngestLogTimezone
	oldIngestMaxConnections := serveIngestMaxConnections
	return func() {
		serveCase = oldCase
		serveCasesDir = oldCasesDir
		servePort = oldPort
		serveMCPStdio = oldMCPStdio
		serveMCPPort = oldMCPPort
		serveMCPLegacySSE = oldMCPLegacySSE
		serveScenarioDir = oldScenarioDir
		serveDataDir = oldDataDir
		serveQueryMemoryMiB, serveQueryTempDir = oldQueryMemoryMiB, oldQueryTempDir
		serveBindAddress, serveAuthTokenFile, serveNoAuth, servePublicHost = oldBindAddress, oldAuthTokenFile, oldNoAuth, oldPublicHost
		serveIngestListen = oldIngestListen
		serveIngestSenderAddress = oldIngestSenderAddress
		serveIngestCase = oldIngestCase
		serveIngestTLSCert = oldIngestTLSCert
		serveIngestTLSKey = oldIngestTLSKey
		serveIngestAllowCIDRs = append([]string(nil), oldIngestAllowCIDRs...)
		serveIngestLogTimezone = oldIngestLogTimezone
		serveIngestMaxConnections = oldIngestMaxConnections
	}
}
