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
		if err := Execute(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runCLI runs thorlens-agents with args in a fresh process and returns what it
// wrote to stdout and stderr plus its exit code.
func runCLI(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Dir = t.TempDir() // keeps the default ./config/agent_config.yaml lookup hermetic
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
