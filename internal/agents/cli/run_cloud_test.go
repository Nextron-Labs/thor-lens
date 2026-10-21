package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Cloud providers no longer need explicit approval: enabling and selecting one
// is the decision. `run` used to stop before contacting anything with
// "<provider> requires explicit cloud approval; rerun with --allow-cloud" when
// safety.require_cloud_explicit was set.
func TestRunDoesNotRequireApprovalForCloudProviders(t *testing.T) {
	var requests atomic.Int64
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"test endpoint"}}`))
	}))
	defer endpoint.Close()

	scenarioPath := filepath.Join("..", "..", "..", "scenarios", "built-in", "top-score-neighborhood.yaml")
	if _, err := os.Stat(scenarioPath); err != nil {
		t.Fatalf("built-in scenario missing: %v", err)
	}

	providers := map[string]string{
		"openai":     "openai",
		"anthropic":  "anthropic",
		"openrouter": "openrouter",
		"ollama":     "ollama",
	}
	for name, key := range providers {
		t.Run(name, func(t *testing.T) {
			extra := ""
			if name == "ollama" {
				extra = "    cloud: true\n"
			}
			config := fmt.Sprintf(`default_provider: %s
providers:
  %s:
    enabled: true
    api_key: sk-test
    base_url: %s
%sllm:
  timeout_seconds: 5
  retry_attempts: 1
  structured_output_retries: 1
safety:
  require_cloud_explicit: true
`, key, key, endpoint.URL, extra)
			configPath := filepath.Join(t.TempDir(), "agent_config.yaml")
			if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}

			// runDebug is deliberately left alone (it is false): runExecute starts a
			// goroutine that prints thinking entries and reads it, and that goroutine
			// can still be running when the next subtest starts, so writing it here
			// would be a data race under -race.
			prevServer, prevConfig, prevScenario := runServer, runConfig, runScenario
			prevDryRun, prevMaxActions := runDryRun, runMaxActions
			t.Cleanup(func() {
				runServer, runConfig, runScenario = prevServer, prevConfig, prevScenario
				runDryRun, runMaxActions = prevDryRun, prevMaxActions
			})
			runServer, runConfig, runScenario = endpoint.URL+"/mcp", configPath, scenarioPath
			runDryRun, runMaxActions = true, 0

			requests.Store(0)
			err := runExecute(runCmd, nil)

			if err != nil && strings.Contains(err.Error(), "explicit cloud approval") {
				t.Fatalf("run still asks for cloud approval: %v", err)
			}
			if requests.Load() == 0 {
				t.Fatalf("run never reached the provider or the server (err = %v): provider selection must not stop it", err)
			}
		})
	}
}

// --allow-cloud used to approve the transfer. Scripts that still pass it must
// keep working: it is accepted, hidden from help, and says it is ignored.
func TestAllowCloudFlagIsAcceptedHiddenAndDeprecated(t *testing.T) {
	flag := runCmd.Flags().Lookup("allow-cloud")
	if flag == nil {
		t.Fatal("--allow-cloud was removed; existing scripts that pass it would fail with an unknown flag")
	}
	if !flag.Hidden {
		t.Error("--allow-cloud is still listed in the help")
	}
	if flag.Deprecated == "" {
		t.Error("--allow-cloud does not say that it is deprecated")
	}

	var out bytes.Buffer
	runCmd.SetOut(&out)
	runCmd.SetErr(&out)
	t.Cleanup(func() {
		runCmd.SetOut(nil)
		runCmd.SetErr(nil)
		_ = flag.Value.Set("false")
		flag.Changed = false
	})

	if err := runCmd.ParseFlags([]string{"--allow-cloud"}); err != nil {
		t.Fatalf("parsing --allow-cloud failed: %v", err)
	}
	if !strings.Contains(out.String(), "deprecated") || !strings.Contains(out.String(), "ignored") {
		t.Errorf("using --allow-cloud printed %q, want a note that it is deprecated and ignored", out.String())
	}

	var help bytes.Buffer
	runCmd.SetOut(&help)
	if err := runCmd.Help(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(help.String(), "allow-cloud") {
		t.Errorf("run --help still mentions --allow-cloud:\n%s", help.String())
	}
}
