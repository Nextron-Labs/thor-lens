package cli

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/server"
)

// info describes the service that the options of serve start, so it takes
// every one of them, with the same default.
func TestInfoTakesTheOptionsOfServe(t *testing.T) {
	serveCmd.Flags().VisitAll(func(flag *pflag.Flag) {
		other := infoCmd.Flags().Lookup(flag.Name)
		if other == nil {
			t.Errorf("info lacks --%s", flag.Name)
			return
		}
		if other.DefValue != flag.DefValue || other.Shorthand != flag.Shorthand {
			t.Errorf("--%s of info has the default %q and the shorthand %q, serve has %q and %q",
				flag.Name, other.DefValue, other.Shorthand, flag.DefValue, flag.Shorthand)
		}
	})
}

// info reads the options the command line leaves out from the environment, as
// serve does: in a container they are nowhere else.
func TestInfoReadsItsOptionsFromTheEnvironment(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()
	t.Setenv("THORLENS_PUBLIC_HOST", "lens.example.org")
	defer func() {
		flag := infoCmd.Flags().Lookup("public-host")
		_ = flag.Value.Set(flag.DefValue)
		flag.Changed = false
	}()
	if err := rootCmd.PersistentPreRunE(infoCmd, nil); err != nil {
		t.Fatalf("PersistentPreRunE(info) error = %v", err)
	}
	if servePublicHost != "lens.example.org" {
		t.Fatalf("--public-host of info = %q, want the value of THORLENS_PUBLIC_HOST", servePublicHost)
	}
}

// healthService answers /healthz as a THOR Lens service does and returns its
// port.
func healthService(t *testing.T, body string) int {
	t.Helper()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(service.Close)
	_, portText, err := net.SplitHostPort(service.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func runInfoForTest(t *testing.T, port int) string {
	t.Helper()
	servePort = port
	var stdout, stderr bytes.Buffer
	infoCmd.SetOut(&stdout)
	infoCmd.SetErr(&stderr)
	defer infoCmd.SetOut(nil)
	defer infoCmd.SetErr(nil)
	if err := runInfo(infoCmd, nil); err != nil {
		t.Fatalf("runInfo() error = %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("info wrote to stderr: %s", stderr.String())
	}
	return stdout.String()
}

// info says what the running service reports: an open case makes MCP ready
// and leaves no room for an upload.
func TestInfoDescribesTheRunningService(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()
	t.Chdir(t.TempDir())
	serveMCPPort, serveBindAddress, serveMaxAgentRuns, serveIngestMaxConnections = -1, "127.0.0.1", server.DefaultMaxAgentRuns, 1024

	text := runInfoForTest(t, healthService(t, `{"status":"ok","version":"0.7-older","case_active":true}`))
	for _, want := range []string{
		"| workstation mode | this system only, no login\n",
		"  Running as version 0.7-older, a case is open.\n",
		"Status         ready\n",
		"Claude Code    claude mcp add --transport http --scope project thor-lens http://127.0.0.1:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("info lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Load a THOR log", "Stop with Ctrl+C", "Not running"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("info holds %q:\n%s", unwanted, text)
		}
	}

	text = runInfoForTest(t, healthService(t, `{"status":"ok","version":"0.8","case_active":false}`))
	for _, want := range []string{", no case is open.\n", "Status         nothing is open yet\n", "Status         works once a case is open\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("info lacks %q:\n%s", want, text)
		}
	}
}

// Without a service info shows what serve would, says that nothing runs, and
// writes nothing: not even the token that serve would write.
func TestInfoDescribesAServiceThatDoesNotRun(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()
	dataDir := t.TempDir()
	t.Chdir(dataDir)
	serveMCPPort, serveMaxAgentRuns, serveIngestMaxConnections = -1, server.DefaultMaxAgentRuns, 1024
	serveBindAddress, serveIngestListen, serveIngestCase, serveIngestLogTimezone = "0.0.0.0", "0.0.0.0:9443", "live-x", "UTC"

	// A listener that is closed again leaves a port on which nothing answers.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	text := runInfoForTest(t, port)
	for _, want := range []string{
		"  Not running: this is what serve shows when it is started with these options.\n",
		"None yet. The first start of serve writes one to ",
		"Status         receiver for 0.0.0.0:9443, the service is not running\n",
		"sudo ./thor-linux-64 --remote-log <THOR_LENS_HOST>:9443:JSON:TCP\n",
		"Status         the service is not running\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("info lacks %q:\n%s", want, text)
		}
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("info wrote %d entries to the data directory, want none", len(entries))
	}
}

// The receiver of a running service listens while its session is open and
// its socket is; otherwise info says why not.
func TestDescribedServiceStateReadsTheReceiver(t *testing.T) {
	if state := describedServiceState(server.Health{}, errors.New("connection refused")); state.running || !state.described {
		t.Errorf("state without an answer = %+v, want a described service that does not run", state)
	}
	type receiver = struct {
		lifecycle, transport string
		listening            bool
	}
	for _, test := range []receiver{
		{string(ingest.LifecycleOpen), "tcp", true},
		{string(ingest.LifecycleOpen), string(ingest.TransportClosed), false},
		{string(ingest.LifecyclePublished), string(ingest.TransportClosed), false},
	} {
		health := server.Health{Status: "ok", Version: "0.8", CaseActive: true}
		health.Receiver = &server.ReceiverHealth{Lifecycle: test.lifecycle, Transport: test.transport}
		state := describedServiceState(health, nil)
		if !state.running || !state.caseOpen || state.receiver == nil || state.receiver.Listening != test.listening {
			t.Errorf("state for %+v = %+v with the receiver %+v", test, state, state.receiver)
		}
		if !test.listening && !strings.Contains(state.receiver.Reason, test.lifecycle) {
			t.Errorf("reason for %+v = %q, want one that names the session", test, state.receiver.Reason)
		}
	}
}
