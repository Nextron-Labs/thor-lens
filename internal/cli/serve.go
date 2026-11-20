package cli

import (
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	serveCase                 string
	serveCasesDir             string
	servePort                 int
	serveMCPStdio             bool
	serveMCPPort              int
	serveMCPLegacySSE         bool
	serveScenarioDir          string
	serveDataDir              string
	serveMaxAgentRuns         int
	serveIngestListen         string
	serveIngestSenderAddress  string
	serveIngestCase           string
	serveIngestTLSCert        string
	serveIngestTLSKey         string
	serveIngestAllowCIDRs     []string
	serveIngestLogTimezone    string
	serveIngestMaxConnections int

	serveIngestMaxConnectionsPerSource int

	serveBindAddress   string
	serveAuthTokenFile string
	serveNoAuth        bool
	servePublicHost    string
)

// The receiver limits, see server.IngestLimits; byte limits in MiB.
var (
	serveIngestMaxScans              int
	serveIngestMaxScansPerConnection int
	serveIngestMaxDiagnosticsMiB     int64
	serveIngestMaxSessionMiB         int64
	serveIngestMinFreeMiB            int64
)

// The query engine's resources, see server.Config.QueryOptions.
var (
	serveQueryMemoryMiB int64
	serveQueryTempDir   string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the web interface",
	Long: `Serve starts a local web server on 127.0.0.1. Without --case, the web
interface lets you import one or more THOR logs or open an existing case. With
--case, the specified case opens immediately for exploring and annotating
timeline events.

The start output says what to do next without the web interface: the address,
how a THOR log gets in (an upload with curl, or the THOR call that sends a
scan to the receiver) and the commands that connect an AI client.

The server provides:
  - Timeline histogram with bucketed aggregations
  - Paged event list with filtering
  - Event detail view with JSON tree
  - Annotation controls (tags, comments, bookmarks)
  - MCP server for compatible AI clients while a case is open
  - With --ingest-listen, a receiver for THOR Syslog JSON sent over the network

MCP:
  - Streamable HTTP at /mcp (preferred) on the web UI port
  - --mcp-legacy-sse also serves the legacy SSE transport at /mcp/sse and
    /mcp/message for older clients; it is off by default
  - --mcp-port N serves them on a separate port of --bind-address, 0
    disables MCP
  - --mcp-stdio serves MCP over stdio for the --case only, without the web
    server

Modes:
  - Workstation, the default: imported THOR logs, with the web interface and
    MCP on 127.0.0.1 without a login, for the analyst on this system
  - Service: --ingest-listen, --bind-address or both, as the container image
    sets them. Other systems send THOR scans to the receiver, or reach MCP
    and the web interface with the access token

Network access:
  - --bind-address 0.0.0.0 makes the web interface and MCP reachable from
    other systems, as a container needs it. Every request then needs the
    access token: a browser asks for it on a sign-in page, MCP clients send
    "Authorization: Bearer <token>"
  - The token comes from THORLENS_AUTH_TOKEN, from --auth-token-file, or
    from <data-dir>/config/auth-token, which serve writes with a new token
    when the file is missing. The start output shows a new token, and the
    token of the file whenever it goes to a terminal
  - --public-host names this system for other systems, so that a service on
    0.0.0.0 shows complete addresses and commands
  - The connection is not encrypted; put a TLS reverse proxy in front of it
    on a network that is not trusted`,
	Example: `  thorlens serve
  thorlens serve --cases-dir ./investigations
  thorlens serve --case ./cases/demo
  thorlens serve --case ./cases/demo --port 9090
  thorlens serve --case ./cases/demo --mcp-stdio
  thorlens serve --case ./cases/demo --mcp-port 0
  thorlens serve --case ./cases/demo --port 8080 --mcp-port 9091
  thorlens serve --ingest-listen 192.168.1.20:9443
  thorlens serve --ingest-listen 127.0.0.1:9443
  thorlens serve --bind-address 0.0.0.0 --ingest-listen 0.0.0.0:9443 \
    --public-host lens.example.org
  thorlens serve --ingest-listen 0.0.0.0:9443 \
    --ingest-sender-address lens.example.org:9443 \
    --ingest-tls-cert ./receiver.crt --ingest-tls-key ./receiver.key \
    --ingest-allow-cidr 10.20.0.0/16`,
	Args: noArguments("open a case with --case"),
	RunE: runServe,
}

func init() {
	serveCmd.Flags().StringVarP(&serveCase, "case", "c", "", "Path to a case directory to open immediately")
	serveCmd.Flags().StringVar(&serveCasesDir, "cases-dir", "", "Directory containing cases and receiving browser imports (default: <data-dir>/cases)")
	serveCmd.Flags().IntVarP(&servePort, "port", "p", 8080, "HTTP server port")
	serveCmd.Flags().StringVar(&serveBindAddress, "bind-address", "127.0.0.1", "IP address the web interface and MCP listen on; 0.0.0.0 or :: for every interface, as in a container. Any address beyond loopback needs the access token")
	serveCmd.Flags().StringVar(&servePublicHost, "public-host", "", "Name or IP address under which other systems reach this one, such as lens.example.org. A service that listens on every interface cannot name it; with it the start output and the web interface show complete addresses and THOR commands")
	serveCmd.Flags().StringVar(&serveAuthTokenFile, "auth-token-file", "", "File with the access token every request must carry, as a bearer token or from the sign-in page of the web interface (at least 16 characters; "+server.AccessTokenEnv+" in the environment sets it too). Default beyond loopback: <data-dir>/config/auth-token, written with a new token when it is missing")
	serveCmd.Flags().BoolVar(&serveNoAuth, "no-auth", false, "Serve a --bind-address beyond loopback without the access token. Only requests addressed to 127.0.0.1 or localhost are answered, as through a published container port (-p 127.0.0.1:8080:8080) or an SSH tunnel")
	serveCmd.Flags().BoolVar(&serveMCPStdio, "mcp-stdio", false, "Enable MCP server over stdio for compatible MCP clients. When enabled, only MCP is available, no HTTP server.")
	serveCmd.Flags().IntVar(&serveMCPPort, "mcp-port", -1, "MCP HTTP port (default=same as the web UI, 0=disabled, N=separate port on --bind-address). Preferred endpoint: http://127.0.0.1:<port>/mcp")
	serveCmd.Flags().BoolVar(&serveMCPLegacySSE, "mcp-legacy-sse", false, "Also serve the legacy MCP SSE transport at /mcp/sse and /mcp/message for older clients (off by default; prefer /mcp)")
	serveCmd.Flags().StringVar(&serveScenarioDir, "scenario-dir", "", "Path to scenarios directory (default: <data-dir>/scenarios)")
	serveCmd.Flags().StringVar(&serveDataDir, "data-dir", "", "Directory for the agent configuration (config/), the scenarios (scenarios/) and the cases (cases/) (default: the working directory)")
	serveCmd.Flags().IntVar(&serveMaxAgentRuns, "max-agent-runs", server.DefaultMaxAgentRuns, fmt.Sprintf("Agent runs that may be active at once (1-%d); a start over it is refused with 429", server.MaxAgentRunsLimit))
	serveCmd.Flags().StringVar(&serveIngestListen, "ingest-listen", "", "Listen address for receiving THOR Syslog JSON/SYSLOGJSON (accepts every reachable source over TCP without TLS encryption by default)")
	serveCmd.Flags().StringVar(&serveIngestSenderAddress, "ingest-sender-address", "", "Address THOR senders should connect to when it differs from the listen address, for example with Docker, NAT, or port forwarding")
	serveCmd.Flags().StringVar(&serveIngestCase, "ingest-case", "", "Case name for received logs (default: resume one unfinished automatic session or create live-thor-network-YYYY-MM-DD[-N])")
	serveCmd.Flags().StringVar(&serveIngestTLSCert, "ingest-tls-cert", "", "TLS certificate for the network ingestion service")
	serveCmd.Flags().StringVar(&serveIngestTLSKey, "ingest-tls-key", "", "TLS private key for the network ingestion service")
	serveCmd.Flags().StringSliceVar(&serveIngestAllowCIDRs, "ingest-allow-cidr", nil, "Restrict network ingestion to this source CIDR instead of accepting every reachable source (repeatable)")
	serveCmd.Flags().StringVar(&serveIngestLogTimezone, "ingest-log-timezone", server.DefaultIngestLogTimezone, "Timezone for zone-less timestamps extracted from received log lines (also accepts Local or an IANA name)")
	serveCmd.Flags().IntVar(&serveIngestMaxConnections, "ingest-max-connections", 1024, "Maximum concurrent THOR sender connections (1-65536)")
	serveCmd.Flags().IntVar(&serveIngestMaxConnectionsPerSource, "ingest-max-connections-per-source", 0, "Maximum concurrent THOR sender connections from one source IP address (1 to --ingest-max-connections; 0, the default, means half of --ingest-max-connections)")
	serveCmd.Flags().IntVar(&serveIngestMaxScans, "ingest-max-scans", ingest.DefaultMaxScans, "Maximum THOR scans one receive session holds; records of further scans are refused, kept as diagnostics and counted")
	serveCmd.Flags().IntVar(&serveIngestMaxScansPerConnection, "ingest-max-scans-per-connection", ingest.DefaultMaxScansPerConnection, "Maximum THOR scans one sender connection carries; records of further scans are refused, kept as diagnostics and counted. The connection of a Thunderstorm service is exempt")
	serveCmd.Flags().Int64Var(&serveIngestMaxDiagnosticsMiB, "ingest-max-diagnostics-mib", ingest.DefaultMaxDiagnosticBytes>>20, "MiB of rejected frames a receive session keeps as diagnostics; later ones are only counted")
	serveCmd.Flags().Int64Var(&serveIngestMaxSessionMiB, "ingest-max-session-mib", 0, "MiB a receive session may store before receipt pauses until scans are removed (0: no limit)")
	serveCmd.Flags().Int64Var(&serveIngestMinFreeMiB, "ingest-min-free-mib", 1024, "Free MiB to leave on the disk of the cases directory; below it receipt pauses until there is room again (0: no check)")
	serveCmd.Flags().Int64Var(&serveQueryMemoryMiB, "query-memory-mib", 0, "MiB of memory each query engine may hold before it spills to --query-temp-dir (0: half of the machine's memory)")
	serveCmd.Flags().StringVar(&serveQueryTempDir, "query-temp-dir", "", "Directory for the temporary files of queries that do not fit into memory (default: the operating system's temporary directory)")
}

func runServe(cmd *cobra.Command, args []string) error {
	// A server.Config without the setting gets the default; the flag must
	// name a cap.
	if serveMaxAgentRuns < 1 {
		return usageErrorf("--max-agent-runs must be between 1 and %d", server.MaxAgentRunsLimit)
	}
	cfg, err := server.ResolveRuntimePaths(buildServerConfig())
	if err != nil {
		return err
	}
	cfg, err = server.ApplyReceiverDefaults(cfg)
	if err != nil {
		return err
	}
	if err := validateServeConfig(cfg); err != nil {
		return err
	}
	// The start output names the access token setup and may show the token.
	if cfg, err = server.ResolveAccess(cfg); err != nil {
		return &usageError{err: err}
	}

	logEvent := log.Info().
		Str("cases_dir", cfg.CasesDir).
		Int("port", servePort).
		Bool("mcp_stdio", serveMCPStdio)
	if serveCase != "" {
		logEvent = logEvent.Str("case", serveCase)
	}
	logEvent.Msg("Starting server")

	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	environment := detectStartEnvironment(stdout)
	if cfg.MCPStdio {
		printServeBanner(stdout, stderr, cfg, nil, environment)
	} else {
		// The start output waits for the receiver, to say whether it listens.
		bannerCfg := cfg
		cfg.Started = func(receiver *server.ReceiverStart) {
			printServeBanner(stdout, stderr, bannerCfg, receiver, environment)
		}
	}

	return server.Run(cfg)
}

func validateServeOptions(caseDir string, mcpStdio bool) error {
	if caseDir == "" {
		if mcpStdio {
			return usageErrorf("--case is required when --mcp-stdio is used")
		}
		return nil
	}

	metaPath := filepath.Join(caseDir, "meta.json")
	if _, err := os.Stat(metaPath); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing meta.json)", caseDir)
	}

	eventsDir := filepath.Join(caseDir, "events")
	if _, err := os.Stat(eventsDir); os.IsNotExist(err) {
		return fmt.Errorf("case not found: %s (missing events/)", caseDir)
	}

	return nil
}

func validateServeConfig(cfg server.Config) error {
	if err := validateServeOptions(cfg.CaseDir, cfg.MCPStdio); err != nil {
		return err
	}
	if err := server.ValidateConfig(cfg); err != nil {
		return &usageError{err: err}
	}
	if strings.TrimSpace(cfg.IngestListen) != "" {
		// As for import --case, a new case must also be a valid Windows folder
		// name; a receive session or case that already uses the name keeps it.
		if err := ingest.ValidateReceiverCaseName(cfg.CasesDir, cfg.IngestCase); err != nil {
			return usageErrorf("invalid --ingest-case: %w", err)
		}
	}
	return nil
}

func buildServerConfig() server.Config {
	return server.Config{
		CaseDir:              serveCase,
		CasesDir:             serveCasesDir,
		Port:                 servePort,
		MCPStdio:             serveMCPStdio,
		MCPPort:              serveMCPPort,
		MCPLegacySSE:         serveMCPLegacySSE,
		ScenarioDir:          serveScenarioDir,
		DataDir:              serveDataDir,
		BindAddress:          serveBindAddress,
		AuthToken:            os.Getenv(server.AccessTokenEnv),
		AuthTokenFile:        serveAuthTokenFile,
		NoAuth:               serveNoAuth,
		PublicHost:           servePublicHost,
		MaxAgentRuns:         serveMaxAgentRuns,
		IngestListen:         serveIngestListen,
		IngestSenderAddress:  serveIngestSenderAddress,
		IngestCase:           serveIngestCase,
		IngestTLSCert:        serveIngestTLSCert,
		IngestTLSKey:         serveIngestTLSKey,
		IngestAllowCIDRs:     append([]string(nil), serveIngestAllowCIDRs...),
		IngestLogTimezone:    serveIngestLogTimezone,
		IngestMaxConnections: serveIngestMaxConnections,

		IngestMaxConnectionsPerSource: serveIngestMaxConnectionsPerSource,
		IngestLimits: server.IngestLimits{
			MaxScans: serveIngestMaxScans, MaxScansPerConnection: serveIngestMaxScansPerConnection,
			MaxDiagnosticBytes: mebibytes(serveIngestMaxDiagnosticsMiB),
			MaxSessionBytes:    mebibytes(serveIngestMaxSessionMiB),
			MinFreeBytes:       mebibytes(serveIngestMinFreeMiB),
		},
		QueryMemoryMiB: serveQueryMemoryMiB,
		QueryTempDir:   serveQueryTempDir,
	}
}

// mebibytes converts a count of MiB to bytes. A count too large to convert
// is passed on negative, so that validation refuses it.
func mebibytes(count int64) int64 {
	if count > math.MaxInt64>>20 {
		return -1
	}
	return count << 20
}

func receiverAcceptsAnyReachableSource(listen string, allowedCIDRs []string) bool {
	if len(allowedCIDRs) == 0 {
		return false
	}
	hasIPv4All := false
	hasIPv6All := false
	for _, allowed := range allowedCIDRs {
		ip, network, err := net.ParseCIDR(strings.TrimSpace(allowed))
		if err != nil {
			continue
		}
		ones, bits := network.Mask.Size()
		if ones != 0 {
			continue
		}
		if bits == 32 && ip.To4() != nil {
			hasIPv4All = true
		}
		if bits == 128 && ip.To4() == nil {
			hasIPv6All = true
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return false
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	ip := net.ParseIP(host)
	if ip == nil {
		return hasIPv4All && hasIPv6All
	}
	if ip.To4() != nil {
		if strings.Contains(host, ":") {
			return hasIPv4All && hasIPv6All
		}
		return hasIPv4All
	}
	if ip.IsUnspecified() {
		return hasIPv4All && hasIPv6All
	}
	return hasIPv6All
}
