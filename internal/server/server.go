package server

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// staticFS holds the web UI. Vite (`make build`) writes it to static/dist,
// which Git ignores; static/placeholder is committed, so that a build without
// the UI, such as `go build` on a fresh clone, still compiles and says how to
// build it. See webUI.
//
//go:embed static
var staticFS embed.FS

const (
	webUIBuildDir       = "static/dist"
	webUIPlaceholderDir = "static/placeholder"
)

// Config holds server configuration
type Config struct {
	CaseDir             string
	CasesDir            string // Root used by the no-case launcher for imports and saved cases (default: <DataDir>/cases)
	Port                int
	MCPStdio            bool   // Enable MCP over stdio
	MCPPort             int    // MCP HTTP port (-1=default same as web UI, 0=disabled, N=separate loopback port)
	MCPLegacySSE        bool   // Also serve the legacy SSE transport at /mcp/sse and /mcp/message
	ScenarioDir         string // Optional: path to scenarios directory (default: <DataDir>/scenarios)
	MaxAgentRuns        int    // Agent runs that may be active at once (0: DefaultMaxAgentRuns)
	IngestListen        string
	IngestSenderAddress string
	IngestCase          string
	// IngestCaseAutomatic is set only when ApplyReceiverDefaults allocates the
	// case name for the receiver shorthand.
	IngestCaseAutomatic  bool
	IngestTLSCert        string
	IngestTLSKey         string
	IngestAllowCIDRs     []string
	IngestLogTimezone    string
	IngestMaxConnections int
	// Started, when set, is called once the service has bound its ports and
	// opened the network receiver and the case to open, before it serves.
	// receiver is nil without a receiver. serve prints its banner then.
	Started func(receiver *ReceiverStart)
	// IngestMaxConnectionsPerSource bounds the connections of one source
	// address; zero means half of IngestMaxConnections.
	IngestMaxConnectionsPerSource int
	IngestLimits                  IngestLimits

	// BindAddress is the IP address the web interface and MCP listen on; empty
	// means 127.0.0.1. Any other address than a loopback one needs the access
	// token, see ResolveAccess.
	BindAddress string
	// AuthToken is the access token every request must carry, as a bearer
	// token or as the password of HTTP Basic authentication; empty means none.
	// serve takes it from the environment and ResolveAccess from a file.
	AuthToken string
	// AuthTokenFile names the file to read AuthToken from.
	AuthTokenFile string
	// NoAuth serves an address beyond loopback without a token. The service
	// then still answers only requests addressed to a loopback host, as
	// through a local port forward.
	NoAuth bool
	// Access is how ResolveAccess settled the access token.
	Access AccessSetup
	// PublicHost is the name or IP address under which other systems reach
	// this one. A service that listens on every interface cannot name it; with
	// it the start output and the sender commands are complete. See Connection.
	PublicHost string

	// DataDir holds the agent configuration (config/), the scenarios
	// (scenarios/) and the default cases directory (cases/). The default is the
	// working directory. See ResolveRuntimePaths.
	DataDir string
	// QueryMemoryMiB caps the memory of each query engine; 0 is
	// storage.DefaultQueryMemoryMiB. QueryTempDir is where the engines spill
	// (default: the operating system's temporary directory).
	QueryMemoryMiB int64
	QueryTempDir   string
}

const (
	// DefaultIngestLogTimezone keeps live receiver imports deterministic across
	// machines. File imports retain their existing Local default.
	DefaultIngestLogTimezone = "UTC"
	defaultIngestCasePrefix  = "live-thor-network-"
)

// ApplyReceiverDefaults fills the receiver shorthand defaults. A receiver with
// no explicit source CIDRs accepts every source that can reach its listening
// socket. Operators can turn that open default into an allowlist by supplying
// one or more --ingest-allow-cidr values.
func ApplyReceiverDefaults(cfg Config) (Config, error) {
	return applyReceiverDefaults(cfg, time.Now())
}

func applyReceiverDefaults(cfg Config, now time.Time) (Config, error) {
	listen := strings.TrimSpace(cfg.IngestListen)
	if listen == "" {
		return cfg, nil
	}
	var err error
	cfg, err = resolveReceiverCaseDefault(cfg, now)
	if err != nil {
		return cfg, err
	}
	if strings.TrimSpace(cfg.IngestLogTimezone) == "" {
		cfg.IngestLogTimezone = DefaultIngestLogTimezone
	}

	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		// Preserve the existing validation error for malformed listen addresses.
		return cfg, nil
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if isLoopbackListenHost(host) || len(cfg.IngestAllowCIDRs) > 0 {
		return cfg, nil
	}
	cfg.IngestAllowCIDRs = defaultReceiverAllowCIDRs(host)
	return cfg, nil
}

func defaultReceiverAllowCIDRs(host string) []string {
	ip := net.ParseIP(host)
	if ip == nil {
		// Hostnames may resolve to either family.
		return []string{"0.0.0.0/0", "::/0"}
	}
	if ip.To4() != nil {
		if strings.Contains(host, ":") {
			// Keep an IPv4-mapped IPv6 listener compatible with either remote
			// address representation returned by the platform.
			return []string{"0.0.0.0/0", "::/0"}
		}
		return []string{"0.0.0.0/0"}
	}
	if ip.IsUnspecified() {
		// An IPv6 wildcard socket may be dual-stack depending on the platform.
		return []string{"0.0.0.0/0", "::/0"}
	}
	return []string{"::/0"}
}

// ValidateConfig validates combinations that affect the server topology. File
// existence for an explicitly opened case remains a CLI concern. An empty
// source-CIDR list is valid at this layer: ApplyReceiverDefaults resolves it to
// the universal prefixes before the lower-level receiver is opened.
func ValidateConfig(cfg Config) error {
	if !cfg.MCPStdio {
		if err := validateBindAddress(cfg); err != nil {
			return err
		}
	}
	if err := validatePublicHost(cfg); err != nil {
		return err
	}
	if cfg.MCPPort < -1 || cfg.MCPPort > 65535 {
		return fmt.Errorf("--mcp-port must be -1, 0, or a port between 1 and 65535")
	}
	if cfg.MCPLegacySSE && (cfg.MCPStdio || cfg.MCPPort == 0) {
		return fmt.Errorf("--mcp-legacy-sse needs MCP over HTTP; it cannot be used with --mcp-stdio or --mcp-port 0")
	}
	if cfg.QueryMemoryMiB < 0 {
		return fmt.Errorf("--query-memory-mib must be 0 (half of the memory) or a number of MiB")
	}
	if cfg.MaxAgentRuns < 0 || cfg.MaxAgentRuns > MaxAgentRunsLimit {
		return fmt.Errorf("--max-agent-runs must be between 1 and %d", MaxAgentRunsLimit)
	}
	if err := importer.ValidateLogTimezone(cfg.IngestLogTimezone); err != nil {
		return fmt.Errorf("invalid --ingest-log-timezone: %w", err)
	}
	listen := strings.TrimSpace(cfg.IngestListen)
	if listen == "" {
		if strings.TrimSpace(cfg.IngestSenderAddress) != "" || strings.TrimSpace(cfg.IngestCase) != "" || strings.TrimSpace(cfg.IngestTLSCert) != "" ||
			strings.TrimSpace(cfg.IngestTLSKey) != "" || len(cfg.IngestAllowCIDRs) > 0 {
			return fmt.Errorf("--ingest-listen is required when network ingestion options are used")
		}
		return nil
	}
	if cfg.MCPStdio {
		return fmt.Errorf("--ingest-listen cannot be used with --mcp-stdio")
	}
	if err := timeline.ValidateCaseName(cfg.IngestCase); err != nil {
		return fmt.Errorf("invalid --ingest-case: %w", err)
	}
	hasCert := cfg.IngestTLSCert != ""
	hasKey := cfg.IngestTLSKey != ""
	if hasCert != hasKey {
		return fmt.Errorf("--ingest-tls-cert and --ingest-tls-key must be provided together")
	}
	if cfg.IngestMaxConnections < 1 || cfg.IngestMaxConnections > 65536 {
		return fmt.Errorf("--ingest-max-connections must be between 1 and 65536")
	}
	if cfg.IngestMaxConnectionsPerSource < 0 || cfg.IngestMaxConnectionsPerSource > cfg.IngestMaxConnections {
		return fmt.Errorf("--ingest-max-connections-per-source must be between 1 and --ingest-max-connections (%d), or 0 for half of it", cfg.IngestMaxConnections)
	}
	if err := cfg.IngestLimits.validate(); err != nil {
		return err
	}
	_, portText, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("invalid --ingest-listen address %q: %w", listen, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid --ingest-listen port %q", portText)
	}
	senderAddress := strings.TrimSpace(cfg.IngestSenderAddress)
	if senderAddress != "" {
		senderHost, senderPortText, senderErr := net.SplitHostPort(senderAddress)
		if senderErr != nil {
			return fmt.Errorf("invalid --ingest-sender-address %q: %w", senderAddress, senderErr)
		}
		senderHost = strings.TrimSpace(strings.Trim(senderHost, "[]"))
		if senderHost == "" {
			return fmt.Errorf("invalid --ingest-sender-address %q: host is required", senderAddress)
		}
		senderPort, senderPortErr := strconv.Atoi(senderPortText)
		if senderPortErr != nil || senderPort < 1 || senderPort > 65535 {
			return fmt.Errorf("invalid --ingest-sender-address port %q", senderPortText)
		}
		if senderIP := net.ParseIP(senderHost); senderIP != nil && senderIP.IsUnspecified() {
			return fmt.Errorf("invalid --ingest-sender-address %q: wildcard hosts are not reachable sender targets", senderAddress)
		}
	}
	for _, allowed := range cfg.IngestAllowCIDRs {
		if _, _, err := net.ParseCIDR(strings.TrimSpace(allowed)); err != nil {
			return fmt.Errorf("invalid --ingest-allow-cidr %q", allowed)
		}
	}
	return nil
}

func isLoopbackListenHost(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func configuredMCPPort(cfg Config) (int, bool) {
	if cfg.MCPPort == 0 {
		return 0, false
	}
	if cfg.MCPPort > 0 {
		return cfg.MCPPort, true
	}
	return cfg.Port, true
}

// MCPEndpoint returns the Streamable HTTP endpoint at which a server with cfg
// serves MCP, or false when cfg disables MCP. It is the address on this
// system: loopback, also for a wildcard --bind-address, or the bind address
// itself. Other systems use an address of this one that they can reach.
func MCPEndpoint(cfg Config) (string, bool) {
	port, enabled := configuredMCPPort(cfg)
	if !enabled {
		return "", false
	}
	return "http://" + net.JoinHostPort(cfg.localServiceHost(), strconv.Itoa(port)) + "/mcp", true
}

func mcpServedOnWebPort(cfg Config) bool {
	port, enabled := configuredMCPPort(cfg)
	return enabled && port == cfg.Port
}

// separateMCPPort returns the port of the dedicated MCP listener, if the
// configuration asks for one instead of serving MCP on the web port.
func separateMCPPort(cfg Config) (int, bool) {
	port, enabled := configuredMCPPort(cfg)
	if !enabled || port == cfg.Port {
		return 0, false
	}
	return port, true
}

// Run starts the HTTP server
func Run(cfg Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, cfg)
}

func run(ctx context.Context, cfg Config) error {
	var err error
	cfg, err = ResolveRuntimePaths(cfg)
	if err != nil {
		return err
	}
	cfg, err = ApplyReceiverDefaults(cfg)
	if err != nil {
		return err
	}
	if err := ValidateConfig(cfg); err != nil {
		return err
	}
	// Stdio has no browser in which a case can be selected or imported, so it
	// intentionally keeps the historical requirement for an explicit case.
	if cfg.MCPStdio {
		if strings.TrimSpace(cfg.CaseDir) == "" {
			return fmt.Errorf("--mcp-stdio requires --case")
		}
		// The shared case lock, held until the session ends, lets a web
		// service and other sessions open the case but makes import
		// --replace refuse it.
		sharedLock, err := lockCaseShared(cfg.CaseDir)
		if err != nil {
			return err
		}
		defer sharedLock.Close()
		queryEngine, err := storage.NewDuckDBEngineWithOptions(cfg.CaseDir, cfg.QueryOptions())
		if err != nil {
			return fmt.Errorf("failed to initialize query engine: %w", err)
		}
		defer queryEngine.Close()

		annotations, err := storage.NewAnnotationsStore(cfg.CaseDir)
		if err != nil {
			return fmt.Errorf("failed to initialize annotations store: %w", err)
		}
		defer annotations.Close()
		if err := applyMutedReasons(context.Background(), queryEngine, annotations); err != nil {
			return fmt.Errorf("failed to apply the muted reasons: %w", err)
		}
		return mcp.RunStdio(queryEngine, annotations, cfg.CaseDir)
	}

	if cfg, err = ResolveAccess(cfg); err != nil {
		return err
	}

	// Bind the ports before any case state is touched. Opening a case marks its
	// pending and running agent runs as interrupted by a previous process, so a
	// start that cannot serve (typically a second instance on a busy port) has to
	// fail before it has changed anything.
	listeners, err := listenForService(cfg)
	if err != nil {
		return err
	}
	defer listeners.close()

	if written, err := seedBuiltInScenarios(cfg.ScenarioDir); err != nil {
		log.Warn().Err(err).Str("directory", cfg.ScenarioDir).
			Msg("Could not write the missing built-in scenarios; Agent Management lists the scenarios that are there")
	} else if written > 0 {
		log.Info().Int("written", written).Str("directory", cfg.ScenarioDir).Msg("Wrote the missing built-in scenarios")
	}
	host, err := newCaseHost(cfg)
	if err != nil {
		return err
	}
	defer host.Close()
	if strings.TrimSpace(cfg.IngestListen) != "" {
		receiverConfig := ingest.Config{
			ListenAddress:           cfg.IngestListen,
			CasesDir:                host.casesDir,
			CaseName:                cfg.IngestCase,
			CaseNameAutomatic:       cfg.IngestCaseAutomatic,
			TLSCertFile:             cfg.IngestTLSCert,
			TLSKeyFile:              cfg.IngestTLSKey,
			AllowedCIDRs:            append([]string(nil), cfg.IngestAllowCIDRs...),
			MaxConnections:          cfg.IngestMaxConnections,
			Finalize:                host.finalizeReceivedCase,
			MaxConnectionsPerSource: cfg.IngestMaxConnectionsPerSource,
		}
		cfg.IngestLimits.apply(&receiverConfig)
		receiver, err := ingest.Open(receiverConfig)
		if err != nil {
			return fmt.Errorf("initialize network ingestion receiver: %w", err)
		}
		transport := "tcp"
		if strings.TrimSpace(cfg.IngestTLSCert) != "" {
			transport = "tls"
		}
		service, serviceErr := newIngestionService(
			host, receiver, cfg.IngestCase, cfg.IngestListen, cfg.senderAddress(), transport,
		)
		if serviceErr != nil {
			_ = receiver.Close()
			return serviceErr
		}
		host.installIngestionService(service)
	}

	if strings.TrimSpace(cfg.CaseDir) != "" {
		if err := host.activateCase(cfg.CaseDir); err != nil {
			return err
		}
	}
	if cfg.Started != nil {
		cfg.Started(host.receiverStart())
	}

	mux := http.NewServeMux()
	host.registerRoutes(mux)

	// The browser/API listener stays on loopback unless --bind-address names
	// another address, also when the independent Syslog receiver is exposed
	// on a network interface. Beyond loopback it asks for the access token.
	addr := listeners.web.Addr().String()
	access := newAccessPolicy(cfg.AuthToken, cfg.OperatingMode())
	log.Info().Str("addr", addr).Bool("access_token", access.requiresToken()).Msg("Server listening")

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           logRequests(guardRequestsFor(access, mux)),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	var mcpServer *boundHTTPServer
	if mcpHTTPServer := newSeparateMCPHTTPServer(cfg, host); mcpHTTPServer != nil {
		log.Info().Str("addr", mcpHTTPServer.Addr).Msg("MCP server listening")
		mcpServer = &boundHTTPServer{server: mcpHTTPServer, listener: listeners.mcp}
	}
	return superviseServers(ctx, boundHTTPServer{server: httpServer, listener: listeners.web}, host.ingestion, host, mcpServer)
}

// serviceListeners are the sockets Run binds up front, on --bind-address.
type serviceListeners struct {
	web net.Listener
	mcp net.Listener // nil unless MCP has a port of its own
}

// listenForService binds the browser/API listener and, when --mcp-port asks for
// a separate port, the MCP listener.
func listenForService(cfg Config) (*serviceListeners, error) {
	web, err := listenOn(cfg.bindHost(), "web interface", "--port", cfg.Port)
	if err != nil {
		return nil, err
	}
	listeners := &serviceListeners{web: web}
	if mcpPort, separate := separateMCPPort(cfg); separate {
		if listeners.mcp, err = listenOn(cfg.bindHost(), "MCP", "--mcp-port", mcpPort); err != nil {
			listeners.close()
			return nil, err
		}
	}
	return listeners, nil
}

// close releases the sockets. A server that is serving on one closes it as well,
// and closing twice is harmless.
func (l *serviceListeners) close() {
	_ = l.web.Close()
	if l.mcp != nil {
		_ = l.mcp.Close()
	}
}

func listenLoopback(what, flag string, port int) (net.Listener, error) {
	return listenOn(defaultBindAddress, what, flag, port)
}

// listenOn binds port on host, the address of --bind-address.
func listenOn(host, what, flag string, port int) (net.Listener, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		if isAddrInUse(err) {
			return nil, fmt.Errorf("%s address %s is already in use: stop the process that is using it or choose another port with %s", what, addr, flag)
		}
		return nil, fmt.Errorf("listen for the %s on %s: %w", what, addr, err)
	}
	return listener, nil
}

// wsaeAddrInUse is Windows' WSAEADDRINUSE, which package syscall does not map
// onto EADDRINUSE.
const wsaeAddrInUse syscall.Errno = 10048

// isAddrInUse reports whether err is the operating system's "address already in
// use".
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, wsaeAddrInUse)
}

func newSeparateMCPHTTPServer(cfg Config, host *caseHost) *http.Server {
	mcpPort, separate := separateMCPPort(cfg)
	if !separate {
		return nil
	}
	mux := http.NewServeMux()
	host.registerMCPRoutes(mux)
	return &http.Server{
		Addr:              net.JoinHostPort(cfg.bindHost(), strconv.Itoa(mcpPort)),
		Handler:           logRequests(guardRequestsFor(newAccessPolicy(cfg.AuthToken, cfg.OperatingMode()), mux)),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
}

type supervisedServerResult struct {
	name string
	err  error
}

// boundHTTPServer is an HTTP server together with the listener it serves on.
// The listener is bound before the server is built, see Run.
type boundHTTPServer struct {
	server   *http.Server
	listener net.Listener
}

func superviseServers(ctx context.Context, web boundHTTPServer, ingestion *ingestionService, host *caseHost, mcp *boundHTTPServer) error {
	serviceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if ingestion != nil {
		ingestion.startProjection(serviceCtx)
	}

	webResults := make(chan supervisedServerResult, 1)
	go func() {
		webResults <- supervisedServerResult{name: "web", err: web.server.Serve(web.listener)}
	}()

	var mcpResults <-chan supervisedServerResult
	if mcp != nil {
		results := make(chan supervisedServerResult, 1)
		mcpResults = results
		go func() {
			results <- supervisedServerResult{name: "MCP", err: mcp.server.Serve(mcp.listener)}
		}()
	}

	// A recovered published or failed-finalization session intentionally has no
	// listener. Keep exposing its snapshot and finalize action through the local
	// UI without treating the lack of an accept loop as a server failure.
	var ingestionResults <-chan supervisedServerResult
	if ingestion != nil && ingestion.state().Accepting {
		results := make(chan supervisedServerResult, 1)
		ingestionResults = results
		go func() {
			results <- supervisedServerResult{name: "ingestion", err: ingestion.receiver.Serve(serviceCtx)}
		}()
	}

	var primary *supervisedServerResult
	for primary == nil {
		select {
		case <-ctx.Done():
			primary = &supervisedServerResult{name: "context", err: ctx.Err()}
		case result := <-webResults:
			primary = &result
		case result := <-mcpResults:
			primary = &result
		case result := <-ingestionResults:
			// Finalize closes receiver admission before running the importer. A
			// clean stop (or the equivalent lifecycle sentinel) is therefore
			// expected once the lifecycle is no longer open and must not tear
			// down the browser/API server that is serving the finalize request.
			// Stop receiving ends Serve while the session stays open.
			ingestionResults = nil
			snapshot := ingestion.receiver.Snapshot()
			expectedStop := result.err == nil || errors.Is(result.err, ingest.ErrClosed) ||
				errors.Is(result.err, ingest.ErrAlreadyFinalized) || errors.Is(result.err, ingest.ErrFinalizing)
			if expectedStop && (ctx.Err() != nil || snapshot.Lifecycle != ingest.LifecycleOpen || snapshot.ReceiptStopped) {
				continue
			}
			primary = &result
		}
	}

	cancel()
	// Persistent MCP transports are valid long-lived HTTP requests, so
	// http.Server.Shutdown waits for them rather than cancelling them. Begin the
	// runtime close phase first, without changing which case is activated; the
	// deferred host.Close still owns deactivation and resource disposal.
	// Browser uploads still being received are cut off for the same reason.
	if host != nil {
		host.cancelActiveCaseRequests()
		host.beginShutdown()
	}
	if ingestion != nil {
		if err := ingestion.Close(); err != nil && !errors.Is(err, ingest.ErrClosed) {
			log.Warn().Err(err).Msg("Network ingestion receiver did not close cleanly")
		}
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	shutdownErr := shutdownHTTPServer(shutdownCtx, "web", web.server)
	var mcpShutdownErr error
	if mcp != nil {
		mcpShutdownErr = shutdownHTTPServer(shutdownCtx, "MCP", mcp.server)
	}
	shutdownCancel()

	if primary.name == "context" {
		if shutdownErr != nil {
			return fmt.Errorf("shut down web server: %w", shutdownErr)
		}
		if mcpShutdownErr != nil {
			return fmt.Errorf("shut down MCP server: %w", mcpShutdownErr)
		}
		return nil
	}
	if (primary.name == "web" || primary.name == "MCP") && errors.Is(primary.err, http.ErrServerClosed) {
		primary.err = nil
	}
	if primary.err == nil {
		return fmt.Errorf("%s service stopped unexpectedly", primary.name)
	}
	return fmt.Errorf("%s service failed: %w", primary.name, primary.err)
}

// shutdownHTTPServer stops server gracefully. Connections whose requests are
// still running when ctx ends are closed: a stop has to end, and that is not a
// failure of the stop. Other errors are returned.
func shutdownHTTPServer(ctx context.Context, name string, server *http.Server) error {
	err := server.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	log.Warn().Str("server", name).Msg("Requests were still running when the shutdown timeout ran out; closing their connections")
	_ = server.Close()
	return nil
}

// getStaticHandler returns the web UI embedded in the binary, or the
// placeholder page in a binary built without it.
func getStaticHandler() (http.Handler, error) {
	staticContent, err := embeddedWebUI()
	if err != nil {
		return nil, err
	}
	log.Info().Msg("Serving frontend from embedded static files")
	return staticFileRules(http.FileServer(http.FS(staticContent))), nil
}

// embeddedWebUI returns the web UI embedded in this binary and logs a warning
// when that is the placeholder page.
func embeddedWebUI() (fs.FS, error) {
	ui, built, err := webUI(staticFS)
	if err == nil && !built {
		log.Warn().Msg("This binary was built without its web interface, so / serves a placeholder page; run `make build` to build THOR Lens with it")
	}
	return ui, err
}

// webUI returns the UI to serve from fsys, which is laid out like staticFS:
// the Vite build when it has an index document, otherwise the placeholder
// page. built reports which one it returns.
func webUI(fsys fs.FS) (ui fs.FS, built bool, err error) {
	if _, statErr := fs.Stat(fsys, webUIBuildDir+"/index.html"); statErr == nil {
		ui, err = fs.Sub(fsys, webUIBuildDir)
		return ui, true, err
	}
	ui, err = fs.Sub(fsys, webUIPlaceholderDir)
	return ui, false, err
}

// rejectUnknownAPIPaths answers an /api path that reached the static handler
// with a JSON 404. The mux routes /api/... to the case API, so this only sees
// paths it cannot route there, such as a percent-encoded slash (/api%2Fx).
func rejectUnknownAPIPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "API endpoint not found")
			return
		}
		next.ServeHTTP(w, r)
	})
}
