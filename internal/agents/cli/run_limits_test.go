package cli

import (
	"strings"
	"testing"
)

// A limit the run cannot keep as written is refused before the run starts,
// with a message that names it, instead of being rounded or replaced by the
// default.
func TestRunRefusesLimitsItCannotKeep(t *testing.T) {
	lens := newFakeLens(t, completeEmptyPage)
	config := writeAgentConfig(t, "http://127.0.0.1:1")

	tests := []struct {
		name       string
		limits     string
		flags      []string
		wantStderr string
	}{
		{name: "sub-second runtime", limits: "limits:\n  max_runtime: 500ms\n", wantStderr: `max_runtime "500ms"`},
		{name: "fractional runtime", limits: "limits:\n  max_runtime: 1500ms\n", wantStderr: `max_runtime "1500ms"`},
		{name: "negative runtime", limits: "limits:\n  max_runtime: -5m\n", wantStderr: `max_runtime "-5m"`},
		{name: "runtime over a day", limits: "limits:\n  max_runtime: 25h\n", wantStderr: `max_runtime "25h"`},
		{name: "negative call budget", limits: "limits:\n  max_llm_calls: -1\n", wantStderr: "max_llm_calls -1"},
		{name: "negative action budget", limits: "limits:\n  max_total_actions: -1\n", wantStderr: "max_total_actions -1"},
		{name: "call budget out of range", limits: "limits:\n  max_llm_calls: 1000000\n", wantStderr: "max_llm_calls 1000000"},
		{name: "negative --max-actions", flags: []string{"--max-actions", "-4"}, wantStderr: "--max-actions -4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"run", "--server", lens.URL + "/mcp", "--config", config,
				"--scenario", discoveryScenario(t, tt.limits), "--dry-run"}, tt.flags...)

			stdout, stderr, exitCode := runCLI(t, args...)

			if exitCode == 0 || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("exit code = %d, stderr does not refuse %q\nstdout:\n%s\nstderr:\n%s", exitCode, tt.wantStderr, stdout, stderr)
			}
			if strings.Contains(stdout, "Starting investigation engine") {
				t.Fatalf("the engine started:\n%s", stdout)
			}
		})
	}
}
