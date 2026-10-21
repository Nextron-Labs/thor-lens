package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestAgentConfigRoundTripRedactsAndPreservesProviderKeys(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	handler := &APIHandler{agentService: &AgentService{}}
	cfg := agentconfig.Config{}
	agentconfig.ApplyDefaults(&cfg)
	cfg.Providers.OpenAI.Enabled = true
	cfg.Providers.OpenAI.APIKey = "openai-secret"
	cfg.Providers.Anthropic.Enabled = true
	cfg.Providers.Anthropic.APIKey = "anthropic-secret"
	cfg.Providers.OpenRouter.Enabled = true
	cfg.Providers.OpenRouter.APIKey = "openrouter-secret"
	cfg.Providers.Ollama.Enabled = true
	cfg.Providers.Ollama.Cloud = true
	cfg.Providers.Ollama.APIKey = "ollama-secret"
	cfg.DefaultProvider = "openrouter"
	cfg.LLM = agentconfig.LLMConfig{
		TimeoutSeconds:          240,
		RetryAttempts:           4,
		StructuredOutputRetries: 3,
		MaxOutputTokens:         8192,
	}

	postAgentConfig(t, handler, cfg)

	saved := loadSavedAgentConfig(t)
	if !saved.Providers.OpenRouter.Enabled {
		t.Fatal("saved config did not include enabled OpenRouter provider")
	}
	if saved.Providers.OpenRouter.Model != agentconfig.DefaultOpenRouterModel {
		t.Fatalf("OpenRouter model = %q, want %q", saved.Providers.OpenRouter.Model, agentconfig.DefaultOpenRouterModel)
	}
	if !saved.Providers.Ollama.Enabled || !saved.Providers.Ollama.Cloud {
		t.Fatalf("saved config did not preserve Ollama Cloud state: %#v", saved.Providers.Ollama)
	}
	if saved.Providers.Ollama.BaseURL != agentconfig.DefaultOllamaCloudURL {
		t.Fatalf("Ollama Cloud base URL = %q, want %q", saved.Providers.Ollama.BaseURL, agentconfig.DefaultOllamaCloudURL)
	}
	if saved.LLM != cfg.LLM {
		t.Fatalf("saved LLM config = %#v, want %#v", saved.LLM, cfg.LLM)
	}
	if saved.DefaultProvider != "openrouter" {
		t.Fatalf("saved default provider = %q, want openrouter", saved.DefaultProvider)
	}

	redacted := getAgentConfig(t, handler)
	if redacted.Providers.OpenAI.APIKey != "" ||
		redacted.Providers.Anthropic.APIKey != "" ||
		redacted.Providers.OpenRouter.APIKey != "" ||
		redacted.Providers.Ollama.APIKey != "" {
		t.Fatalf("GET /agents/config leaked API keys: %#v", redacted.Providers)
	}
	if !redacted.Providers.OpenRouter.Enabled {
		t.Fatal("redacted config lost OpenRouter enabled state")
	}
	if redacted.LLM != cfg.LLM {
		t.Fatalf("GET /agents/config LLM config = %#v, want %#v", redacted.LLM, cfg.LLM)
	}
	if redacted.DefaultProvider != "openrouter" {
		t.Fatalf("GET /agents/config default provider = %q, want openrouter", redacted.DefaultProvider)
	}

	postAgentConfig(t, handler, redacted)
	resaved := loadSavedAgentConfig(t)
	if resaved.Providers.OpenAI.APIKey != "openai-secret" {
		t.Fatalf("OpenAI key was not preserved: %q", resaved.Providers.OpenAI.APIKey)
	}
	if resaved.Providers.Anthropic.APIKey != "anthropic-secret" {
		t.Fatalf("Anthropic key was not preserved: %q", resaved.Providers.Anthropic.APIKey)
	}
	if resaved.Providers.OpenRouter.APIKey != "openrouter-secret" {
		t.Fatalf("OpenRouter key was not preserved: %q", resaved.Providers.OpenRouter.APIKey)
	}
	if resaved.Providers.Ollama.APIKey != "ollama-secret" {
		t.Fatalf("Ollama key was not preserved: %q", resaved.Providers.Ollama.APIKey)
	}
}

func TestAgentConfigSaveNormalizesLegacySparseConfig(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	handler := &APIHandler{agentService: &AgentService{}}
	postAgentConfig(t, handler, agentconfig.Config{})

	saved := loadSavedAgentConfig(t)
	if saved.Providers.OpenAI.Enabled || saved.Providers.Anthropic.Enabled ||
		saved.Providers.OpenRouter.Enabled || saved.Providers.Ollama.Enabled ||
		saved.Providers.Gemini.Enabled {
		t.Fatalf("sparse config save enabled a provider: %#v", saved.Providers)
	}
	if saved.Providers.OpenRouter.Model != agentconfig.DefaultOpenRouterModel {
		t.Fatalf("OpenRouter model = %q, want %q", saved.Providers.OpenRouter.Model, agentconfig.DefaultOpenRouterModel)
	}
	if saved.LLM.TimeoutSeconds != agentconfig.DefaultLLMTimeoutSeconds ||
		saved.LLM.RetryAttempts != agentconfig.DefaultLLMRetryAttempts ||
		saved.LLM.StructuredOutputRetries != agentconfig.DefaultStructuredOutputRetries ||
		saved.LLM.MaxOutputTokens != agentconfig.DefaultLLMMaxOutputTokens {
		t.Fatalf("sparse config LLM defaults = %#v", saved.LLM)
	}

	raw, err := os.ReadFile(filepath.Join("config", "agent_config.yaml"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(raw), "openrouter:") {
		t.Fatalf("saved sparse config did not include openrouter section:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "llm:") || !strings.Contains(string(raw), "structured_output_retries: 1") {
		t.Fatalf("saved sparse config did not include LLM reliability settings:\n%s", string(raw))
	}
}

func TestAgentConfigSaveRejectsInvalidLLMReliability(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	handler := &APIHandler{agentService: &AgentService{}}
	cfg := agentconfig.Config{}
	agentconfig.ApplyDefaults(&cfg)
	cfg.LLM.StructuredOutputRetries = agentconfig.MaxStructuredOutputRetries + 1

	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agents/config", bytes.NewReader(body))
	res := httptest.NewRecorder()
	handler.HandleSaveAgentConfig(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("save invalid config status = %d body=%s, want %d", res.Code, res.Body.String(), http.StatusBadRequest)
	}
	if !strings.Contains(res.Body.String(), "structured_output_retries") {
		t.Fatalf("save invalid config response did not identify the field: %s", res.Body.String())
	}
}

func TestAgentConfigSaveRejectsDisabledDefaultProvider(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	handler := &APIHandler{agentService: &AgentService{}}
	cfg := agentconfig.Config{}
	agentconfig.ApplyDefaults(&cfg)
	cfg.Providers.OpenRouter.Enabled = true
	cfg.DefaultProvider = "ollama"

	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agents/config", bytes.NewReader(body))
	res := httptest.NewRecorder()
	handler.HandleSaveAgentConfig(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("save invalid default provider status = %d body=%s, want %d", res.Code, res.Body.String(), http.StatusBadRequest)
	}
	if !strings.Contains(res.Body.String(), "default_provider") {
		t.Fatalf("save invalid default provider response did not identify the field: %s", res.Body.String())
	}
}

func TestAgentConfigLoadMigratesLegacyDefaultProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.yaml")
	legacy := `providers:
  openrouter:
    enabled: true
    model: test-openrouter
  ollama:
    enabled: true
    model: test-ollama
`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	cfg, err := agentconfig.LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() legacy error = %v", err)
	}
	if cfg.DefaultProvider != "openrouter" {
		t.Fatalf("legacy default provider = %q, want openrouter", cfg.DefaultProvider)
	}
}

func TestAgentConfigKeepsLiteralDollarAcrossSaves(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	handler := &APIHandler{agentService: &AgentService{}}
	cfg := agentconfig.Config{}
	agentconfig.ApplyDefaults(&cfg)
	cfg.Providers.OpenAI.Enabled = true
	cfg.DefaultProvider = "openai"
	cfg.Providers.OpenAI.APIKey = "ab$cd-rest"
	postAgentConfig(t, handler, cfg)

	// Workers read the key through GetConfig, which must not treat the dollar
	// sign as the start of a variable.
	loaded, err := handler.agentService.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig() error = %v", err)
	}
	if loaded.Providers.OpenAI.APIKey != "ab$cd-rest" {
		t.Fatalf("GetConfig() api_key = %q, want the key as typed", loaded.Providers.OpenAI.APIKey)
	}

	// A later save from the UI sends a blank key and keeps the stored one.
	postAgentConfig(t, handler, getAgentConfig(t, handler))
	if got := loadSavedAgentConfig(t).Providers.OpenAI.APIKey; got != "ab$cd-rest" {
		t.Fatalf("api_key after a second save = %q, want the key as typed", got)
	}
}

func postAgentConfig(t *testing.T, handler *APIHandler, cfg agentconfig.Config) {
	t.Helper()
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agents/config", bytes.NewReader(body))
	res := httptest.NewRecorder()
	handler.HandleSaveAgentConfig(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("save config status = %d body=%s", res.Code, res.Body.String())
	}
}

func getAgentConfig(t *testing.T, handler *APIHandler) agentconfig.Config {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/agents/config", nil)
	res := httptest.NewRecorder()
	handler.HandleGetAgentConfig(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("get config status = %d body=%s", res.Code, res.Body.String())
	}
	var cfg agentconfig.Config
	if err := json.Unmarshal(res.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return cfg
}

func loadSavedAgentConfig(t *testing.T) agentconfig.Config {
	t.Helper()
	cfg, err := agentconfig.LoadConfig(filepath.Join("config", "agent_config.yaml"))
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	return *cfg
}

func chdirTemp(t *testing.T) func() {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("get cwd: %v", err)
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir temp: %v", err)
	}
	return func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	}
}
