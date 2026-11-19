package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// cliChildEnv makes the test binary behave like cmd/thorlens-agents. runCLI
// re-executes it that way, so a test sees what a user's terminal shows (fresh
// zerolog defaults, real stdout and stderr, real flag state and exit status)
// without touching the process-global command tree of the test process.
const cliChildEnv = "THORLENS_AGENTS_TEST_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(cliChildEnv) != "" {
		os.Exit(ExitCode(Execute()))
	}
	os.Exit(m.Run())
}

// runCLI runs thorlens-agents with args in a fresh process and returns what it
// wrote to stdout and stderr plus its exit code.
func runCLI(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	// An empty working directory keeps the default ./config/agent_config.yaml
	// lookup hermetic.
	return runCLIIn(t, t.TempDir(), args...)
}

// runCLIIn is runCLI with dir as the working directory, for tests that look at
// the files a run leaves there.
func runCLIIn(t *testing.T, dir string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), cliChildEnv+"=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut

	var exitErr *exec.ExitError
	switch err := cmd.Run(); {
	case err == nil:
	case errors.As(err, &exitErr):
		exitCode = exitErr.ExitCode()
	default:
		t.Fatalf("running thorlens-agents %v: %v", args, err)
	}
	return out.String(), errOut.String(), exitCode
}

// writeAgentConfig writes an agent config whose only provider is a local Ollama
// endpoint at llmURL, so a run can start without any real model.
func writeAgentConfig(t *testing.T, llmURL string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent_config.yaml")
	config := "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    model: test-model\n    base_url: " + llmURL + "\nllm:\n  timeout_seconds: 5\n  retry_attempts: 1\n  structured_output_retries: 1\n  max_output_tokens: 64\n"
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A normal run must not write MCP traffic to the terminal. zerolog's default
// level is trace, so before the root command configured logging every request
// and the complete response of each tool call ended up on stderr as JSON.
func TestRunDoesNotDumpMCPPayloadsToStderr(t *testing.T) {
	const marker = "payload-marker-b6e1"
	var calls atomic.Int64
	lens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"case_name\":\"` + marker + `\",\"events\":[]}"}]}}`))
	}))
	defer lens.Close()

	// The persistence sweep starts with literal searches, so it talks to MCP
	// without needing a model.
	scenario, err := filepath.Abs(filepath.Join("..", "..", "..", "scenarios", "built-in", "persistence-sweep.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	config := writeAgentConfig(t, "http://127.0.0.1:1")

	tests := []struct {
		name       string
		extraArgs  []string
		wantBanner bool
	}{
		{name: "default"},
		{name: "debug", extraArgs: []string{"--debug"}, wantBanner: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls.Store(0)
			args := append([]string{"run", "--server", lens.URL + "/mcp", "--config", config, "--scenario", scenario, "--dry-run"}, tt.extraArgs...)

			_, stderr, _ := runCLI(t, args...)

			if calls.Load() == 0 {
				t.Fatal("the run made no MCP calls, so the assertions below prove nothing")
			}
			if strings.Contains(stderr, marker) {
				t.Fatalf("MCP payload was written to stderr:\n%s", stderr)
			}
			if strings.Contains(stderr, `{"level"`) {
				t.Fatalf("stderr carries raw JSON log lines, want console output:\n%s", stderr)
			}
			if got := strings.Contains(stderr, "Debug logging enabled"); got != tt.wantBanner {
				t.Fatalf("debug banner on stderr = %t, want %t; stderr:\n%s", got, tt.wantBanner, stderr)
			}
		})
	}
}

// writeMissionScenario writes a minimal mission scenario that needs a model on
// its first step.
func writeMissionScenario(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenario.yaml")
	scenario := "version: 1\nid: cli-test\nname: CLI test scenario\ndescription: Hermetic scenario for CLI tests\nmission: |\n  Look at the highest scoring events and report anything suspicious.\n"
	if err := os.WriteFile(path, []byte(scenario), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// newFailingLLM answers every model request with HTTP 500 and a body that
// carries marker, so the engine fails on its first step.
func newFailingLLM(t *testing.T, marker string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, marker, http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	return server
}

// The run header names the endpoint the client really talks to, not the legacy
// spelling the user typed.
func TestRunHeaderShowsTheNormalizedServerURL(t *testing.T) {
	llm := newFailingLLM(t, "llm-unavailable")

	stdout, _, exitCode := runCLI(t, "run", "--server", "http://127.0.0.1:1/sse/", "--config", writeAgentConfig(t, llm.URL), "--scenario", writeMissionScenario(t), "--dry-run")

	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1 (the model is unavailable)", exitCode)
	}
	if want := "MCP Server: http://127.0.0.1:1/mcp\n"; !strings.Contains(stdout, want) {
		t.Fatalf("stdout does not show the normalized endpoint %q:\n%s", want, stdout)
	}
}

func TestRunRejectsServerURLsThatAreNotHTTP(t *testing.T) {
	scenario := filepath.Join(t.TempDir(), "nope.yaml")
	for _, server := range []string{"ftp://127.0.0.1:8080/mcp", "127.0.0.1:8080", ""} {
		t.Run(server, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, "run", "--server", server, "--scenario", scenario)

			// An invalid flag value is a mistake in the command line.
			if exitCode != 2 {
				t.Fatalf("exit code = %d, want 2", exitCode)
			}
			for _, want := range []string{"invalid --server", "http://"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr does not contain %q:\n%s", want, stderr)
				}
			}
			if strings.Contains(stdout, "Scenario Execution") {
				t.Fatalf("the run started although --server is invalid:\n%s", stdout)
			}
		})
	}
}

// A runtime error is one problem. Cobra used to follow it with the complete
// usage text, and for engine failures run had already printed the error itself.
func TestRuntimeErrorIsPrintedOnceWithoutUsage(t *testing.T) {
	llm := newFailingLLM(t, "llm-unavailable")

	tests := []struct {
		name       string
		args       []string
		wantReason string
	}{
		{
			name:       "scenario cannot be loaded",
			args:       []string{"run", "--scenario", filepath.Join(t.TempDir(), "nope.yaml")},
			wantReason: "failed to load scenario",
		},
		{
			name:       "engine fails",
			args:       []string{"run", "--server", "http://127.0.0.1:1/mcp", "--config", writeAgentConfig(t, llm.URL), "--scenario", writeMissionScenario(t), "--dry-run"},
			wantReason: "llm-unavailable",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, tt.args...)

			if exitCode != 1 {
				t.Fatalf("exit code = %d, want 1", exitCode)
			}
			output := stdout + stderr
			if n := strings.Count(output, tt.wantReason); n != 1 {
				t.Fatalf("%q appears %d times, want once:\n%s", tt.wantReason, n, output)
			}
			if strings.Contains(output, "Usage:") {
				t.Fatalf("usage text printed after a runtime error:\n%s", output)
			}
		})
	}
}

// Silencing the usage text must not take it away from command-line mistakes,
// where the flag list is exactly what the user needs.
func TestUsageIsStillPrintedForCommandLineMistakes(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "unknown flag", args: []string{"run", "--no-such-flag"}, wantErr: "unknown flag: --no-such-flag"},
		{name: "missing required flag", args: []string{"run"}, wantErr: `required flag(s) "scenario" not set`},
		{name: "missing flag group", args: []string{"validate"}, wantErr: "at least one of the flags in the group [scenario scenario-dir] is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, stderr, exitCode := runCLI(t, tt.args...)

			// As in thorlens, a mistake in the command line exits with 2.
			if exitCode != 2 {
				t.Fatalf("exit code = %d, want 2", exitCode)
			}
			for _, want := range []string{tt.wantErr, "Usage:"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr does not contain %q:\n%s", want, stderr)
				}
			}
		})
	}
}

// Help examples are the first thing a user copies: they have to name files that
// exist and the MCP endpoint itself (the old text pointed at /sse and at
// scenarios that were never shipped).
func TestHelpExamplesAreCurrent(t *testing.T) {
	scenarioRef := regexp.MustCompile(`\./scenarios/\S+\.yaml`)
	serverRef := regexp.MustCompile(`--server (\S+)`)
	repoRoot := filepath.Join("..", "..", "..")

	for name, help := range map[string]string{"root": rootCmd.Long, "run": runCmd.Long, "validate": validateCmd.Long, "list": listCmd.Long} {
		for _, ref := range scenarioRef.FindAllString(help, -1) {
			if _, err := os.Stat(filepath.Join(repoRoot, ref)); err != nil {
				t.Errorf("%s help names %s: %v", name, ref, err)
			}
		}
		for _, match := range serverRef.FindAllStringSubmatch(help, -1) {
			if !strings.HasSuffix(match[1], "/mcp") {
				t.Errorf("%s help shows --server %s, want the /mcp endpoint", name, match[1])
			}
		}
	}
}
