package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A start is refused with 400, and records no run, when the stored
// configuration names no provider the worker can use. Such a run used to be
// accepted and then failed at once. Resolving the provider sends nothing to
// it.
func TestAgentRunStartRefusesAProviderItCannotResolve(t *testing.T) {
	const setUp = "; set one up in Agent Management, Configure LLM"
	for _, test := range []struct {
		name, config, wantError string
	}{
		{"no provider", "", "no default LLM provider is configured" + setUp},
		{"OpenAI without a key", "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n",
			"default LLM provider OpenAI has no API key configured" + setUp},
		{"key from an unset variable",
			"default_provider: anthropic\nproviders:\n  anthropic:\n    enabled: true\n    api_key: \"${THORLENS_TEST_UNSET_KEY}\"\n",
			"default LLM provider Anthropic has no API key configured" + setUp},
		{"Ollama Cloud without a key", "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    cloud: true\n",
			"default LLM provider Ollama Cloud has no API key configured" + setUp},
		{"endpoint that is not a URL",
			"default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    base_url: \"ollama-box:11434\"\n",
			"default LLM provider Ollama has no usable endpoint: base_url is not an absolute URL"},
		{"endpoint of another scheme",
			"default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    base_url: \"ftp://127.0.0.1:11434\"\n",
			"default LLM provider Ollama has no usable endpoint: base_url must use http or https"},
	} {
		t.Run(test.name, func(t *testing.T) {
			isolateAgentConfig(t)
			t.Setenv("THORLENS_TEST_UNSET_KEY", "")
			writeAgentConfigFile(t, test.config)
			handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)

			want, err := json.Marshal(map[string]string{"error": test.wantError})
			if err != nil {
				t.Fatal(err)
			}
			single, batch := startBothWays(handler)
			requireAgentAnswer(t, "single start", single, http.StatusBadRequest, string(want))
			requireAgentStatus(t, "batch start", batch, http.StatusBadRequest)
			if runs, err := service.ListRuns("", 10); err != nil || len(runs) != 0 {
				t.Errorf("runs after the refused starts = %+v (err %v), want none", runs, err)
			}
		})
	}
}
