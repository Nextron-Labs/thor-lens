package cli

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/logging"
	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/NextronSystems/thor-lens/internal/version"
)

// The start output of serve tells a person who never opens the web interface
// what to do next: where the web interface is, how THOR sends scans here, how
// a log file gets in and how an AI client connects. It is plain ASCII, so
// that a Windows console and a log collector show it as written, and every
// command stands on a line of its own, so that it can be copied.

const (
	// bannerWidth is the length of the dividing lines. A command may be
	// longer; it is not wrapped.
	bannerWidth = 78
	// bannerLabelWidth is the width of the label column of a row.
	bannerLabelWidth = 15
	// accessTokenVariable is the environment variable the client commands
	// read the access token from, so that no command holds the token itself.
	accessTokenVariable = server.AccessTokenEnv
)

// startEnvironment is what the start output takes from the system serve runs
// on, as opposed to its options.
type startEnvironment struct {
	// terminal is set when the output goes to a terminal: the person who
	// started serve reads it, and no log keeps it.
	terminal bool
	// inContainer is set in a container, where the addresses of this system
	// are not the ones other systems use.
	inContainer bool
	// containerID is the ID of the container when its host name still is the
	// one the runtime gave it, which `docker exec` accepts.
	containerID string
	// addresses are the addresses of this system that other systems may
	// reach; empty in a container.
	addresses []string
}

// serviceState is what the start output says about the service beyond its
// options. serve prints it for the service it has just started; info
// describes one that may or may not run.
type serviceState struct {
	// described is set by info, which starts nothing.
	described bool
	// running is set when the service answers; serve sets it.
	running bool
	// version is the version of the running service that info asked.
	version string
	// caseOpen is set while a case is open: MCP answers, and an upload is
	// refused.
	caseOpen bool
	// receiver is the state of the network receiver, or nil when it is not
	// known.
	receiver *server.ReceiverStart
}

var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

// detectStartEnvironment reads the startEnvironment of this process, whose
// start output goes to stdout.
func detectStartEnvironment(stdout io.Writer) startEnvironment {
	environment := startEnvironment{terminal: logging.IsTerminal(stdout)}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			environment.inContainer = true
		}
	}
	if environment.inContainer {
		if name, err := os.Hostname(); err == nil && containerIDPattern.MatchString(name) {
			environment.containerID = name
		}
		return environment
	}
	environment.addresses = systemAddresses()
	return environment
}

// systemAddresses returns up to four addresses of this system that another
// system may reach: its IPv4 addresses, or its IPv6 ones when it has no other.
func systemAddresses() []string {
	interfaceAddresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var ipv4, ipv6 []string
	for _, address := range interfaceAddresses {
		network, ok := address.(*net.IPNet)
		if !ok || !network.IP.IsGlobalUnicast() {
			continue
		}
		if network.IP.To4() != nil {
			ipv4 = append(ipv4, network.IP.String())
		} else {
			ipv6 = append(ipv6, network.IP.String())
		}
	}
	addresses := ipv4
	if len(addresses) == 0 {
		addresses = ipv6
	}
	if len(addresses) > 4 {
		addresses = addresses[:4]
	}
	return addresses
}

// banner writes the parts of the start output.
type banner struct{ out io.Writer }

func (b banner) rule() { fmt.Fprintln(b.out, strings.Repeat("=", bannerWidth)) }

// section starts a part with a titled dividing line.
func (b banner) section(title string) {
	line := "--- " + title + " "
	if rest := bannerWidth - len(line); rest > 0 {
		line += strings.Repeat("-", rest)
	}
	fmt.Fprintf(b.out, "\n%s\n\n", line)
}

func (b banner) line(text string) { fmt.Fprintf(b.out, "  %s\n", text) }

// row writes a labelled line; an empty label continues the row above.
func (b banner) row(label, text string) {
	fmt.Fprintf(b.out, "  %-*s%s\n", bannerLabelWidth, label, text)
}

// printServeBanner prints the start output of serve. receiver is the state
// of the network receiver once it was opened, or nil before.
func printServeBanner(stdout, stderr io.Writer, cfg server.Config, receiver *server.ReceiverStart, environment startEnvironment) {
	printServiceOutput(stdout, stderr, cfg, serviceState{running: true, caseOpen: cfg.CaseDir != "", receiver: receiver}, environment)
}

// printServiceOutput prints what the service serves and how to use it.
func printServiceOutput(stdout, stderr io.Writer, cfg server.Config, state serviceState, environment startEnvironment) {
	if cfg.MCPStdio {
		fmt.Fprintf(stderr, "\nTHOR Lens %s | MCP server over stdio\n", version.Version)
		fmt.Fprintf(stderr, "  Case: %s\n\n", cfg.CaseDir)
		return
	}

	b := banner{out: stdout}
	connection := cfg.Connection()
	fmt.Fprintln(stdout)
	b.rule()
	b.line(fmt.Sprintf("THOR Lens %s | %s mode | %s", version.Version, cfg.OperatingMode(), reachSummary(cfg)))
	if state.described {
		b.line(runningSummary(state))
	}
	b.rule()

	printWebSection(b, cfg, connection, environment)
	printAccessTokenSection(b, cfg, environment)
	if cfg.CaseDir != "" {
		caseDir := cfg.CaseDir
		if absolute, err := filepath.Abs(caseDir); err == nil {
			caseDir = absolute
		}
		b.section("Case")
		b.line(caseDir)
	}
	if cfg.ReceivesScans() {
		printReceiverSection(b, cfg, connection, state, environment)
	} else if !state.caseOpen {
		// A receiver opens its case by itself; an upload is refused once a
		// case is open.
		printLoadSection(b, cfg, connection, state)
	}
	printMCPSection(b, cfg, connection, state)
	if !state.caseOpen {
		printCasesElsewhereSection(b, server.FindCasesElsewhere(cfg))
	}
	printDataSection(b, cfg, state, environment)

	fmt.Fprintln(stdout)
	b.rule()
	fmt.Fprintln(stdout)
}

// webBeyondLoopback reports whether the web interface and MCP listen on an
// address other systems can reach.
func webBeyondLoopback(cfg server.Config) bool {
	bind := strings.Trim(strings.TrimSpace(cfg.BindAddress), "[]")
	ip := net.ParseIP(bind)
	return ip != nil && !ip.IsLoopback()
}

// notRunning is the status of a part of a service that info found not to run.
const notRunning = "the service is not running"

// runningSummary is the line info adds to the head: whether the service
// that the options describe answers on this system.
func runningSummary(state serviceState) string {
	if !state.running {
		return "Not running: this is what serve shows when it is started with these options."
	}
	summary := "Running"
	if state.version != "" && state.version != version.Version {
		summary += " as version " + state.version
	}
	if state.caseOpen {
		return summary + ", a case is open."
	}
	return summary + ", no case is open."
}

// reachSummary says in a few words who reaches the web interface and MCP.
func reachSummary(cfg server.Config) string {
	switch {
	case webBeyondLoopback(cfg) && cfg.NoAuth:
		return "local requests only (--no-auth)"
	case webBeyondLoopback(cfg):
		return "reachable from other systems"
	case cfg.Access.Required:
		return "this system only, access token required"
	default:
		return "this system only, no login"
	}
}

// hostHint explains HostPlaceholder and how to have THOR Lens name the host.
// write is banner.line, or a banner.row with its label.
func hostHint(write func(string), environment startEnvironment, option string) {
	system := "this system"
	if environment.inContainer {
		system = "the container host"
		option = "-e " + flagEnvName("public-host") + "=<name>"
	}
	write(fmt.Sprintf("Put the name or IP address of %s in place of %s.", system, server.HostPlaceholder))
	if len(environment.addresses) > 0 {
		write("Addresses of this system: " + strings.Join(environment.addresses, ", "))
	}
	write(fmt.Sprintf("Start with %s for commands that are ready to copy.", option))
}

func printWebSection(b banner, cfg server.Config, connection server.Connection, environment startEnvironment) {
	b.section("Web interface")
	b.line(connection.WebURL)
	switch {
	case !connection.WebHostKnown:
		hostHint(b.line, environment, "--public-host <name>")
	case webBeyondLoopback(cfg) && cfg.NoAuth:
		b.line("Only requests addressed to 127.0.0.1 or localhost are answered (--no-auth),")
		b.line("as through a published container port or an SSH tunnel.")
	}
}

// printAccessTokenSection says what the access token is and where it is. It
// shows the token itself when this start wrote it, and at every start whose
// output goes to a terminal. Output that is kept, such as a container log,
// gets the token only once.
func printAccessTokenSection(b banner, cfg server.Config, environment startEnvironment) {
	if !cfg.Access.Required {
		return
	}
	b.section("Access token")
	file := cfg.Access.TokenFile
	switch {
	case cfg.Access.Pending:
		b.line(fmt.Sprintf("None yet. The first start of serve writes one to %s and shows it.", file))
	case cfg.Access.Generated:
		b.line(cfg.AuthToken)
		b.line(fmt.Sprintf("New token, kept in %s.", file))
		b.line("Delete that file and restart for another one.")
	case file != "" && environment.terminal:
		b.line(cfg.AuthToken)
		b.line(fmt.Sprintf("Kept in %s.", file))
	case file != "":
		b.line(fmt.Sprintf("Not shown here, it is kept in %s.", file))
		command := "cat " + file
		switch {
		case environment.containerID != "":
			command = "docker exec " + environment.containerID + " " + command
		case environment.inContainer:
			command = "docker exec <container> " + command
		}
		b.row("Show it", command)
	default:
		b.line("The one set in " + server.AccessTokenEnv + ".")
	}
	b.line("It is the password of this service. There is no user name.")
}

// thorSenderCommands are the THOR calls that send a scan to endpoint, by
// platform, as the web interface shows them.
func thorSenderCommands(endpoint, protocol string) [][2]string {
	target := "--remote-log " + endpoint + ":JSON:" + protocol
	return [][2]string{
		{"Linux", "sudo ./thor-linux-64 " + target},
		{"Windows", `.\thor64.exe ` + target},
		{"macOS", "sudo ./thor-macosx " + target},
	}
}

func printReceiverSection(b banner, cfg server.Config, connection server.Connection, state serviceState, environment startEnvironment) {
	receiver := state.receiver
	b.section("Send THOR scans here")
	listen := strings.TrimSpace(cfg.IngestListen)
	caseNote := "Case"
	caseText := cfg.IngestCase
	if !state.caseOpen {
		caseText += ", opens with the first scan"
	}
	switch {
	case !state.running:
		b.row("Status", fmt.Sprintf("receiver for %s, %s", listen, notRunning))
	case receiver != nil && !receiver.Listening:
		b.row("Status", fmt.Sprintf("receiver NOT listening on %s: %s", listen, receiver.Reason))
		b.row(caseNote, cfg.IngestCase)
		return
	default:
		b.row("Status", "receiver listening on "+listen)
	}
	for _, command := range thorSenderCommands(connection.SenderEndpoint, connection.SenderProtocol) {
		b.row(command[0], command[1])
	}
	b.row("", "Keep your usual scan options; --remote-log adds this receiver as an output.")
	if !connection.SenderHostKnown && connection.WebHostKnown {
		// Otherwise the web interface part has explained the placeholder.
		label := "Host"
		hostHint(func(text string) { b.row(label, text); label = "" }, environment,
			"--public-host <name> or --ingest-sender-address <name>:<port>")
	}
	b.row(caseNote, caseText)
	// The scans stay usable outside THOR Lens: say where they are kept and
	// how to get them.
	b.row("Raw logs", "kept as received, one file per scan; copy them with")
	b.row("", exportLogsCommand(cfg))
	if cfg.IngestLogTimezone != "" && cfg.IngestLogTimezone != server.DefaultIngestLogTimezone {
		b.row("Timezone", "log times without a zone are read as "+cfg.IngestLogTimezone)
	}

	encrypted := connection.SenderProtocol == "TCPTLS"
	port := listen
	if _, listenPort, err := net.SplitHostPort(listen); err == nil {
		port = "port " + listenPort
	}
	const restrict, encrypt = "restrict with --ingest-allow-cidr <CIDR>", "encrypt with --ingest-tls-cert and --ingest-tls-key"
	switch {
	case receiverAcceptsAnyReachableSource(cfg.IngestListen, cfg.IngestAllowCIDRs) && !encrypted:
		b.row("Warning", fmt.Sprintf("not encrypted, and any system that reaches %s may send", port))
		b.row("", restrict)
		b.row("", encrypt)
	case receiverAcceptsAnyReachableSource(cfg.IngestListen, cfg.IngestAllowCIDRs):
		b.row("Warning", fmt.Sprintf("any system that reaches %s may send", port))
		b.row("", restrict)
	case len(cfg.IngestAllowCIDRs) > 0:
		b.row("Senders", strings.Join(cfg.IngestAllowCIDRs, ", "))
		if !encrypted {
			b.row("Warning", "not encrypted; "+encrypt)
		}
	default:
		b.row("Senders", "this system only")
	}
}

// exportLogsCommand is the call of export-logs that copies the logs of the
// receiver's case. It names the cases directory unless export-logs finds it
// by itself: in ./cases of the directory serve was started in, or through the
// environment that names it for serve.
func exportLogsCommand(cfg server.Config) string {
	command := "thorlens export-logs --case " + cfg.IngestCase + " --out <folder>"
	if os.Getenv(flagEnvName("data-dir")) != "" || os.Getenv(flagEnvName("cases-dir")) != "" {
		return command
	}
	if working, err := os.Getwd(); err == nil && cfg.CasesDir == filepath.Join(working, "cases") {
		return command
	}
	return command + " --cases-dir " + cfg.CasesDir
}

// bearerHeader is the curl option that presents the access token, or empty
// when the service asks for none.
func bearerHeader(cfg server.Config) string {
	if !cfg.Access.Required {
		return ""
	}
	return fmt.Sprintf(`-H "Authorization: Bearer $%s" `, accessTokenVariable)
}

// printLoadSection says how a log file gets in while no case is open: in the
// browser, or with one upload from a shell, which imports and opens it.
func printLoadSection(b banner, cfg server.Config, connection server.Connection, state serviceState) {
	b.section("Load a THOR log")
	if state.running {
		b.row("Status", "nothing is open yet")
	} else {
		b.row("Status", notRunning)
	}
	b.row("Browser", "open the web interface and import the file there")
	// case_name must come before the file; without "Expect:" an early
	// refusal can end in a broken pipe instead of the answer.
	b.row("Shell", "curl -H 'Expect:' -H 'X-THOR-Lens-Request: 1' "+bearerHeader(cfg)+
		"-F case_name=incident-1 -F file=@host1_thor_audit.jsonl.zst "+connection.WebURL+"/api/imports")
	if cfg.Access.Required {
		b.row("", fmt.Sprintf("with the access token in %s", accessTokenVariable))
	}
}

// mcpClientCommands are the commands that add endpoint to an MCP client, as
// the web interface shows them. With a token they name the environment
// variable the client reads it from.
func mcpClientCommands(endpoint string, needsToken bool) [][2]string {
	if needsToken {
		return [][2]string{
			{"Claude Code", fmt.Sprintf("claude mcp add --transport http --scope project thor-lens %s --header 'Authorization: Bearer ${%s}'", endpoint, accessTokenVariable)},
			{"Codex", fmt.Sprintf("codex mcp add thor-lens --url %s --bearer-token-env-var %s", endpoint, accessTokenVariable)},
		}
	}
	return [][2]string{
		{"Claude Code", "claude mcp add --transport http --scope project thor-lens " + endpoint},
		{"Codex", "codex mcp add thor-lens --url " + endpoint},
	}
}

func printMCPSection(b banner, cfg server.Config, connection server.Connection, state serviceState) {
	if connection.MCPEndpoint == "" {
		return
	}
	b.section("Connect an AI client (MCP)")
	switch {
	case !state.running:
		b.row("Status", notRunning)
	case state.caseOpen:
		b.row("Status", "ready")
	case cfg.ReceivesScans():
		b.row("Status", "works once the first scan has arrived")
	default:
		b.row("Status", "works once a case is open")
	}
	b.row("Endpoint", connection.MCPEndpoint)
	if cfg.MCPLegacySSE {
		b.row("Legacy SSE", connection.MCPEndpoint+"/sse")
	}
	if cfg.Access.Required {
		b.row("Token", fmt.Sprintf("export %s=<access token>", accessTokenVariable))
	}
	for _, command := range mcpClientCommands(connection.MCPEndpoint, cfg.Access.Required) {
		b.row(command[0], command[1])
	}
	other := "any client that speaks Streamable HTTP; see https://github.com/Nextron-Labs/thor-lens/blob/master/docs/MCP.md"
	if cfg.Access.Required {
		other = `any client that speaks Streamable HTTP and sends "Authorization: Bearer <access token>"`
	}
	b.row("Other clients", other)
}

// printCasesElsewhereSection says why the case list is empty after an upgrade:
// the cases are in the folder of the release used before.
func printCasesElsewhereSection(b banner, folders []server.CasesElsewhere) {
	if len(folders) == 0 {
		return
	}
	b.section("Cases of another THOR Lens folder")
	b.line("There are no cases here yet, but a folder next to this one has some.")
	b.line("To work with them, stop THOR Lens and start it with their folder:")
	for _, folder := range folders {
		noun := "cases"
		if folder.Cases == 1 {
			noun = "case"
		}
		fmt.Fprintln(b.out)
		b.row(fmt.Sprintf("%d %s", folder.Cases, noun), folder.DataDir)
		b.row("Start", folder.Command)
	}
}

// printDataSection says where the service keeps its files. Directories at
// their default place below the data directory are named together; one that
// an option moved gets a row.
func printDataSection(b banner, cfg server.Config, state serviceState, environment startEnvironment) {
	b.section("Data")
	if cfg.DataDir == "" {
		b.row("Cases", cfg.CasesDir)
	} else {
		var below []string
		var moved [][2]string
		if cfg.CasesDir == filepath.Join(cfg.DataDir, "cases") {
			below = append(below, "cases/")
		} else {
			moved = append(moved, [2]string{"Cases", cfg.CasesDir})
		}
		if cfg.ScenarioDir == filepath.Join(cfg.DataDir, "scenarios") {
			below = append(below, "scenarios/")
		} else {
			moved = append(moved, [2]string{"Scenarios", cfg.ScenarioDir})
		}
		below = append(below, "config/")
		b.line(fmt.Sprintf("%s  (%s)", cfg.DataDir, strings.Join(below, ", ")))
		for _, directory := range moved {
			b.row(directory[0], directory[1])
		}
	}
	movedTemp := cfg.QueryTempDir != "" && filepath.Clean(cfg.QueryTempDir) != filepath.Clean(os.TempDir())
	if cfg.QueryMemoryMiB > 0 || movedTemp {
		b.row("Queries", fmt.Sprintf("%d MiB of memory per engine, temporary files in %s", cfg.QueryMemoryLimitMiB(), cfg.QueryTempDir))
	}
	if environment.terminal && !state.described {
		b.line("Stop with Ctrl+C")
	}
}
