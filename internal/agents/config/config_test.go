package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestApplyDefaultsUsesCurrentSupportedModels(t *testing.T) {
	cfg := &Config{}

	ApplyDefaults(cfg)

	if cfg.Providers.OpenAI.Enabled || cfg.Providers.Anthropic.Enabled ||
		cfg.Providers.OpenRouter.Enabled || cfg.Providers.Ollama.Enabled ||
		cfg.Providers.Gemini.Enabled {
		t.Fatalf("ApplyDefaults enabled a provider: %#v", cfg.Providers)
	}
	if cfg.Providers.OpenAI.Model != DefaultOpenAIModel {
		t.Fatalf("OpenAI model = %q, want %q", cfg.Providers.OpenAI.Model, DefaultOpenAIModel)
	}
	if cfg.Providers.Anthropic.Model != DefaultAnthropicModel {
		t.Fatalf("Anthropic model = %q, want %q", cfg.Providers.Anthropic.Model, DefaultAnthropicModel)
	}
	if cfg.Providers.OpenRouter.Model != DefaultOpenRouterModel {
		t.Fatalf("OpenRouter model = %q, want %q", cfg.Providers.OpenRouter.Model, DefaultOpenRouterModel)
	}
	if cfg.Providers.OpenRouter.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("OpenRouter base URL = %q", cfg.Providers.OpenRouter.BaseURL)
	}
	if cfg.Providers.Ollama.Model != DefaultOllamaModel {
		t.Fatalf("Ollama model = %q, want %q", cfg.Providers.Ollama.Model, DefaultOllamaModel)
	}
	if cfg.Providers.Ollama.BaseURL != DefaultOllamaBaseURL {
		t.Fatalf("Ollama base URL = %q, want %q", cfg.Providers.Ollama.BaseURL, DefaultOllamaBaseURL)
	}
	if cfg.LLM.TimeoutSeconds != DefaultLLMTimeoutSeconds {
		t.Fatalf("LLM timeout = %d, want %d", cfg.LLM.TimeoutSeconds, DefaultLLMTimeoutSeconds)
	}
	if cfg.LLM.RetryAttempts != DefaultLLMRetryAttempts {
		t.Fatalf("LLM retry attempts = %d, want %d", cfg.LLM.RetryAttempts, DefaultLLMRetryAttempts)
	}
	if cfg.LLM.StructuredOutputRetries != DefaultStructuredOutputRetries {
		t.Fatalf("structured output retries = %d, want %d", cfg.LLM.StructuredOutputRetries, DefaultStructuredOutputRetries)
	}
	if cfg.LLM.MaxOutputTokens != DefaultLLMMaxOutputTokens {
		t.Fatalf("LLM max output tokens = %d, want %d", cfg.LLM.MaxOutputTokens, DefaultLLMMaxOutputTokens)
	}
}

func TestApplyDefaultsPreservesConfiguredModels(t *testing.T) {
	cfg := &Config{}
	cfg.Providers.OpenAI.Model = "custom-openai-model"
	cfg.Providers.Anthropic.Model = "custom-anthropic-model"
	cfg.Providers.OpenRouter.Model = "custom-openrouter-model"
	cfg.Providers.OpenRouter.BaseURL = "https://openrouter.example/api/v1"
	cfg.Providers.Ollama.Model = "custom-ollama-model"

	ApplyDefaults(cfg)

	if cfg.Providers.OpenAI.Model != "custom-openai-model" {
		t.Fatalf("OpenAI model was overwritten: %q", cfg.Providers.OpenAI.Model)
	}
	if cfg.Providers.Anthropic.Model != "custom-anthropic-model" {
		t.Fatalf("Anthropic model was overwritten: %q", cfg.Providers.Anthropic.Model)
	}
	if cfg.Providers.OpenRouter.Model != "custom-openrouter-model" {
		t.Fatalf("OpenRouter model was overwritten: %q", cfg.Providers.OpenRouter.Model)
	}
	if cfg.Providers.OpenRouter.BaseURL != "https://openrouter.example/api/v1" {
		t.Fatalf("OpenRouter base URL was overwritten: %q", cfg.Providers.OpenRouter.BaseURL)
	}
	if cfg.Providers.Ollama.Model != "custom-ollama-model" {
		t.Fatalf("Ollama model was overwritten: %q", cfg.Providers.Ollama.Model)
	}
}

func TestApplyDefaultsConfiguresOllamaCloud(t *testing.T) {
	cfg := &Config{}
	cfg.Providers.Ollama.Cloud = true

	ApplyDefaults(cfg)

	if cfg.Providers.Ollama.BaseURL != DefaultOllamaCloudURL {
		t.Fatalf("Ollama Cloud base URL = %q, want %q", cfg.Providers.Ollama.BaseURL, DefaultOllamaCloudURL)
	}
	if cfg.Providers.Ollama.Model != DefaultOllamaCloudModel {
		t.Fatalf("Ollama Cloud model = %q, want %q", cfg.Providers.Ollama.Model, DefaultOllamaCloudModel)
	}
	if cfg.Providers.Ollama.Enabled {
		t.Fatal("Ollama Cloud defaults enabled provider unexpectedly")
	}
}

func TestApplyDefaultsDetectsOllamaCloudBaseURL(t *testing.T) {
	cfg := &Config{}
	cfg.Providers.Ollama.BaseURL = "https://ollama.com"

	ApplyDefaults(cfg)

	if !cfg.Providers.Ollama.Cloud {
		t.Fatal("Ollama Cloud was not detected from base URL")
	}
	if cfg.Providers.Ollama.BaseURL != DefaultOllamaCloudURL {
		t.Fatalf("Ollama Cloud base URL = %q, want %q", cfg.Providers.Ollama.BaseURL, DefaultOllamaCloudURL)
	}
}

func TestLLMConfigJSONAndYAMLRoundTrip(t *testing.T) {
	want := Config{LLM: LLMConfig{
		TimeoutSeconds:          240,
		RetryAttempts:           4,
		StructuredOutputRetries: 3,
		MaxOutputTokens:         8192,
	}}

	jsonData, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	var fromJSON Config
	if err := json.Unmarshal(jsonData, &fromJSON); err != nil {
		t.Fatalf("unmarshal JSON: %v", err)
	}
	if fromJSON.LLM != want.LLM {
		t.Fatalf("JSON LLM config = %#v, want %#v", fromJSON.LLM, want.LLM)
	}

	yamlData, err := yaml.Marshal(want)
	if err != nil {
		t.Fatalf("marshal YAML: %v", err)
	}
	var fromYAML Config
	if err := yaml.Unmarshal(yamlData, &fromYAML); err != nil {
		t.Fatalf("unmarshal YAML: %v", err)
	}
	if fromYAML.LLM != want.LLM {
		t.Fatalf("YAML LLM config = %#v, want %#v", fromYAML.LLM, want.LLM)
	}
}

func TestApplyDefaultsPreservesConfiguredLLMReliability(t *testing.T) {
	cfg := &Config{LLM: LLMConfig{
		TimeoutSeconds:          300,
		RetryAttempts:           7,
		StructuredOutputRetries: 3,
		MaxOutputTokens:         16384,
	}}

	ApplyDefaults(cfg)

	if cfg.LLM.TimeoutSeconds != 300 || cfg.LLM.RetryAttempts != 7 ||
		cfg.LLM.StructuredOutputRetries != 3 || cfg.LLM.MaxOutputTokens != 16384 {
		t.Fatalf("configured LLM reliability values were overwritten: %#v", cfg.LLM)
	}
}

func TestValidateLLMReliabilityBounds(t *testing.T) {
	valid := &Config{}
	ApplyDefaults(valid)
	if err := Validate(valid); err != nil {
		t.Fatalf("Validate(defaults) error = %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "negative timeout", mutate: func(cfg *Config) { cfg.LLM.TimeoutSeconds = -1 }},
		{name: "excessive timeout", mutate: func(cfg *Config) { cfg.LLM.TimeoutSeconds = MaxLLMTimeoutSeconds + 1 }},
		{name: "negative request attempts", mutate: func(cfg *Config) { cfg.LLM.RetryAttempts = -1 }},
		{name: "excessive request attempts", mutate: func(cfg *Config) { cfg.LLM.RetryAttempts = MaxLLMRetryAttempts + 1 }},
		{name: "negative structured retries", mutate: func(cfg *Config) { cfg.LLM.StructuredOutputRetries = -1 }},
		{name: "excessive structured retries", mutate: func(cfg *Config) { cfg.LLM.StructuredOutputRetries = MaxStructuredOutputRetries + 1 }},
		{name: "negative output tokens", mutate: func(cfg *Config) { cfg.LLM.MaxOutputTokens = -1 }},
		{name: "excessive output tokens", mutate: func(cfg *Config) { cfg.LLM.MaxOutputTokens = MaxLLMOutputTokens + 1 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := *valid
			tt.mutate(&cfg)
			if err := Validate(&cfg); err == nil {
				t.Fatalf("Validate() accepted invalid config: %#v", cfg.LLM)
			}
		})
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent_config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadConfigKeepsLiteralDollar(t *testing.T) {
	// The variable exists, so any expansion without braces would show.
	t.Setenv("DOLLAR_TEST", "expanded")

	tests := []struct {
		name  string
		value string
	}{
		{"dollar inside a key", "ab$cd-rest"},
		{"bare name of a set variable", "$DOLLAR_TEST"},
		{"double dollar", "pa$$word"},
		{"trailing dollar", "secret$"},
		{"lone dollar", "$"},
		{"unterminated reference", "${DOLLAR_TEST"},
		{"empty reference", "${}"},
		{"name starting with a digit", "${1DOLLAR}"},
		{"shell default syntax", "${DOLLAR_TEST:-fallback}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, "providers:\n  openai:\n    api_key: '"+tt.value+"'\n")

			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig() error = %v", err)
			}
			if cfg.Providers.OpenAI.APIKey != tt.value {
				t.Fatalf("api_key = %q, want it unchanged: %q", cfg.Providers.OpenAI.APIKey, tt.value)
			}
		})
	}
}

func TestLoadConfigExpandsBracedEnvOnly(t *testing.T) {
	t.Setenv("EXPAND_TEST_KEY", "sk-from-env")
	t.Setenv("EXPAND_TEST_HOST", "gateway.example")
	t.Setenv("EXPAND_TEST_MODEL", "env-model")
	t.Setenv("EXPAND_TEST_UNSET", "")
	if err := os.Unsetenv("EXPAND_TEST_UNSET"); err != nil {
		t.Fatalf("unset variable: %v", err)
	}
	path := writeConfig(t, `default_provider: openai
providers:
  openai:
    enabled: true
    api_key: "${EXPAND_TEST_KEY}"
    model: "${EXPAND_TEST_MODEL}"
    base_url: "https://${EXPAND_TEST_HOST}/v1"
  anthropic:
    api_key: "${EXPAND_TEST_UNSET}"
    model: "${EXPAND_TEST_UNSET}"
  openrouter:
    api_key: "$EXPAND_TEST_KEY"
  ollama:
    api_key: "${EXPAND_TEST_KEY}-${EXPAND_TEST_HOST}"
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if got := cfg.Providers.OpenAI.APIKey; got != "sk-from-env" {
		t.Fatalf("OpenAI api_key = %q, want the environment value", got)
	}
	if got := cfg.Providers.OpenAI.Model; got != "env-model" {
		t.Fatalf("OpenAI model = %q, want the environment value", got)
	}
	if got := cfg.Providers.OpenAI.BaseURL; got != "https://gateway.example/v1" {
		t.Fatalf("OpenAI base_url = %q, want the reference replaced inside the URL", got)
	}
	if got := cfg.Providers.Ollama.APIKey; got != "sk-from-env-gateway.example" {
		t.Fatalf("Ollama api_key = %q, want both references replaced", got)
	}
	// An unset variable becomes empty, and the usual default then applies.
	if got := cfg.Providers.Anthropic.APIKey; got != "" {
		t.Fatalf("Anthropic api_key = %q, want empty for an unset variable", got)
	}
	if got := cfg.Providers.Anthropic.Model; got != DefaultAnthropicModel {
		t.Fatalf("Anthropic model = %q, want the default %q", got, DefaultAnthropicModel)
	}
	// A name without braces is not a reference.
	if got := cfg.Providers.OpenRouter.APIKey; got != "$EXPAND_TEST_KEY" {
		t.Fatalf("OpenRouter api_key = %q, want the bare name kept", got)
	}
}

func TestLoadConfigExpandsEveryStringSetting(t *testing.T) {
	t.Setenv("EXPAND_TEST_PROVIDER", "openai")
	t.Setenv("EXPAND_TEST_VALUE", "from-env")
	path := writeConfig(t, `default_provider: "${EXPAND_TEST_PROVIDER}"
providers:
  openai: {enabled: true, api_key: "${EXPAND_TEST_VALUE}", model: "${EXPAND_TEST_VALUE}", base_url: "${EXPAND_TEST_VALUE}"}
  anthropic: {api_key: "${EXPAND_TEST_VALUE}", model: "${EXPAND_TEST_VALUE}", base_url: "${EXPAND_TEST_VALUE}"}
  openrouter: {api_key: "${EXPAND_TEST_VALUE}", model: "${EXPAND_TEST_VALUE}", base_url: "${EXPAND_TEST_VALUE}"}
  ollama: {api_key: "${EXPAND_TEST_VALUE}", model: "${EXPAND_TEST_VALUE}", base_url: "${EXPAND_TEST_VALUE}"}
  gemini: {api_key: "${EXPAND_TEST_VALUE}", model: "${EXPAND_TEST_VALUE}", base_url: "${EXPAND_TEST_VALUE}"}
mcp:
  server_url: "${EXPAND_TEST_VALUE}"
`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.DefaultProvider != "openai" {
		t.Fatalf("default_provider = %q, want the environment value", cfg.DefaultProvider)
	}
	providers := map[string]ProviderConfig{
		"openai":     cfg.Providers.OpenAI,
		"anthropic":  cfg.Providers.Anthropic,
		"openrouter": cfg.Providers.OpenRouter,
		"ollama":     cfg.Providers.Ollama,
		"gemini":     cfg.Providers.Gemini,
	}
	for name, provider := range providers {
		if provider.APIKey != "from-env" || provider.Model != "from-env" || provider.BaseURL != "from-env" {
			t.Errorf("%s = %+v, want every string setting expanded", name, provider)
		}
	}
	if cfg.MCP.ServerURL != "from-env" {
		t.Errorf("mcp.server_url = %q, want the environment value", cfg.MCP.ServerURL)
	}
}

func TestLoadConfigEnvValueCannotChangeConfigStructure(t *testing.T) {
	// The value is substituted after parsing, so its YAML syntax is just text.
	injected := "sk-1\nllm:\n  timeout_seconds: 5\n"
	t.Setenv("EXPAND_TEST_KEY", injected)
	path := writeConfig(t, "providers:\n  openai:\n    api_key: ${EXPAND_TEST_KEY}\n")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Providers.OpenAI.APIKey != injected {
		t.Fatalf("api_key = %q, want the whole environment value %q", cfg.Providers.OpenAI.APIKey, injected)
	}
	if cfg.LLM.TimeoutSeconds != DefaultLLMTimeoutSeconds {
		t.Fatalf("llm.timeout_seconds = %d: the environment value changed the configuration", cfg.LLM.TimeoutSeconds)
	}
}

func TestLoadConfigRawKeepsEnvReferences(t *testing.T) {
	t.Setenv("RAW_TEST_KEY", "sk-from-env")
	t.Setenv("RAW_TEST_MODEL", "env-model")
	t.Setenv("RAW_TEST_HOST", "gateway.example")
	path := writeConfig(t, `default_provider: openai
providers:
  openai:
    enabled: true
    api_key: "${RAW_TEST_KEY}"
    model: "${RAW_TEST_MODEL}"
    base_url: "https://${RAW_TEST_HOST}/v1"
`)

	raw, err := LoadConfigRaw(path)
	if err != nil {
		t.Fatalf("LoadConfigRaw() error = %v", err)
	}
	openai := raw.Providers.OpenAI
	if openai.APIKey != "${RAW_TEST_KEY}" || openai.Model != "${RAW_TEST_MODEL}" || openai.BaseURL != "https://${RAW_TEST_HOST}/v1" {
		t.Fatalf("LoadConfigRaw() expanded the references: %+v", openai)
	}
	// Defaults still fill in whatever the file leaves out.
	if raw.LLM.TimeoutSeconds != DefaultLLMTimeoutSeconds || raw.Providers.Anthropic.Model != DefaultAnthropicModel {
		t.Fatalf("LoadConfigRaw() did not apply defaults: llm=%+v anthropic=%+v", raw.LLM, raw.Providers.Anthropic)
	}

	expanded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	openai = expanded.Providers.OpenAI
	if openai.APIKey != "sk-from-env" || openai.Model != "env-model" || openai.BaseURL != "https://gateway.example/v1" {
		t.Fatalf("LoadConfig() did not expand the references: %+v", openai)
	}
}

func TestLoadConfigRawDecidesLikeLoadConfig(t *testing.T) {
	t.Run("default provider from the environment", func(t *testing.T) {
		tests := []struct {
			name     string
			provider string
			wantErr  bool
			want     string
		}{
			{"enabled provider", "openai", false, "openai"},
			{"empty or unset falls back to the first enabled provider", "", false, "openai"},
			{"unsupported provider", "nonsense", true, ""},
			{"disabled provider", "anthropic", true, ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Setenv("RAW_TEST_PROVIDER", tt.provider)
				path := writeConfig(t, "default_provider: \"${RAW_TEST_PROVIDER}\"\nproviders:\n  openai:\n    enabled: true\n")

				expanded, expandedErr := LoadConfig(path)
				raw, rawErr := LoadConfigRaw(path)

				if (expandedErr != nil) != tt.wantErr || (rawErr != nil) != tt.wantErr {
					t.Fatalf("LoadConfig() error = %v, LoadConfigRaw() error = %v, want an error: %v", expandedErr, rawErr, tt.wantErr)
				}
				if tt.wantErr {
					return
				}
				if expanded.DefaultProvider != tt.want {
					t.Fatalf("LoadConfig() default_provider = %q, want %q", expanded.DefaultProvider, tt.want)
				}
				if raw.DefaultProvider != "${RAW_TEST_PROVIDER}" {
					t.Fatalf("LoadConfigRaw() default_provider = %q, want the reference kept", raw.DefaultProvider)
				}
			})
		}
	})

	t.Run("unreadable files", func(t *testing.T) {
		tests := []struct {
			name string
			body string
		}{
			{"malformed YAML", "providers: ["},
			{"value out of range", "llm:\n  timeout_seconds: 99999\n"},
			{"disabled default provider", "default_provider: ollama\n"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				path := writeConfig(t, tt.body)
				if _, err := LoadConfig(path); err == nil {
					t.Fatal("LoadConfig() accepted the file")
				}
				if _, err := LoadConfigRaw(path); err == nil {
					t.Fatal("LoadConfigRaw() accepted the file")
				}
			})
		}

		missing := filepath.Join(t.TempDir(), "missing.yaml")
		if _, err := LoadConfigRaw(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("LoadConfigRaw() on a missing file error = %v, want fs.ErrNotExist", err)
		}
	})
}

func TestLoadDefaultConfigRawKeepsEnvReferences(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("RAW_TEST_KEY", "sk-from-env")

	// Without a file both forms return the defaults.
	for name, load := range map[string]func() (*Config, error){
		"LoadDefaultConfig":    LoadDefaultConfig,
		"LoadDefaultConfigRaw": LoadDefaultConfigRaw,
	} {
		cfg, err := load()
		if err != nil {
			t.Fatalf("%s() without a file error = %v", name, err)
		}
		if cfg.LLM.TimeoutSeconds != DefaultLLMTimeoutSeconds {
			t.Fatalf("%s() without a file did not return the defaults: %+v", name, cfg.LLM)
		}
	}

	dir := filepath.Join(home, ".thorlens-agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	body := "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n    api_key: \"${RAW_TEST_KEY}\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	raw, err := LoadDefaultConfigRaw()
	if err != nil {
		t.Fatalf("LoadDefaultConfigRaw() error = %v", err)
	}
	if raw.Providers.OpenAI.APIKey != "${RAW_TEST_KEY}" {
		t.Fatalf("LoadDefaultConfigRaw() api_key = %q, want the reference kept", raw.Providers.OpenAI.APIKey)
	}
	expanded, err := LoadDefaultConfig()
	if err != nil {
		t.Fatalf("LoadDefaultConfig() error = %v", err)
	}
	if expanded.Providers.OpenAI.APIKey != "sk-from-env" {
		t.Fatalf("LoadDefaultConfig() api_key = %q, want the environment value", expanded.Providers.OpenAI.APIKey)
	}
}
