package config

import (
	"strings"
	"testing"
)

// ${NAME} references are expanded only in api_key. Before, every string
// setting was expanded, so a model name or base URL could carry the value of
// any variable of the server's environment into a model request and into the
// run record. A file with a reference outside api_key no longer loads, in
// either form, and the error names the setting.
func TestLoadConfigRefusesEnvReferencesOutsideAPIKeys(t *testing.T) {
	t.Setenv("ENV_SCOPE_TEST_VALUE", "value-from-env")
	for _, test := range []struct {
		name, body, setting string
	}{
		{"default provider", "default_provider: \"${ENV_SCOPE_TEST_VALUE}\"\nproviders:\n  openai:\n    enabled: true\n",
			"default_provider"},
		{"model", "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n    model: \"${ENV_SCOPE_TEST_VALUE}\"\n",
			"providers.openai.model"},
		{"reference inside a model name", "providers:\n  anthropic:\n    model: \"claude-${ENV_SCOPE_TEST_VALUE}\"\n",
			"providers.anthropic.model"},
		{"base URL", "providers:\n  openrouter:\n    base_url: \"https://${ENV_SCOPE_TEST_VALUE}/v1\"\n",
			"providers.openrouter.base_url"},
		{"base URL of a disabled provider", "providers:\n  ollama:\n    enabled: false\n    base_url: \"${ENV_SCOPE_TEST_VALUE}\"\n",
			"providers.ollama.base_url"},
		{"gemini block", "providers:\n  gemini:\n    model: \"${ENV_SCOPE_TEST_VALUE}\"\n",
			"providers.gemini.model"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeConfig(t, test.body)
			for name, load := range map[string]func(string) (*Config, error){"LoadConfig": LoadConfig, "LoadConfigRaw": LoadConfigRaw} {
				cfg, err := load(path)
				if err == nil {
					t.Fatalf("%s() loaded the file: %+v", name, cfg.Providers)
				}
				if !strings.Contains(err.Error(), test.setting) || !strings.Contains(err.Error(), "api_key") {
					t.Errorf("%s() error = %q, want it to name %s and say that references belong in api_key", name, err, test.setting)
				}
				if strings.Contains(err.Error(), "value-from-env") {
					t.Errorf("%s() error = %q, contains the variable's value", name, err)
				}
			}
		})
	}
}

// An api_key reference is still expanded for workers and kept as written for
// the settings API.
func TestLoadConfigExpandsAPIKeyReferences(t *testing.T) {
	t.Setenv("ENV_SCOPE_TEST_KEY", "sk-from-env")
	path := writeConfig(t, "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n    api_key: \"${ENV_SCOPE_TEST_KEY}\"\n    model: gpt-test\n")

	expanded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if got := expanded.Providers.OpenAI; got.APIKey != "sk-from-env" || got.Model != "gpt-test" {
		t.Errorf("LoadConfig() openai = %+v, want the key expanded and the model as written", got)
	}
	raw, err := LoadConfigRaw(path)
	if err != nil {
		t.Fatalf("LoadConfigRaw() error = %v", err)
	}
	if got := raw.Providers.OpenAI.APIKey; got != "${ENV_SCOPE_TEST_KEY}" {
		t.Errorf("LoadConfigRaw() api_key = %q, want the reference as written", got)
	}
}
