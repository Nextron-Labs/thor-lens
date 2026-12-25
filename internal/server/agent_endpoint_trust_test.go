package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// trustStoredConfig is a stored configuration with a key for every provider
// but Gemini; Anthropic's is an environment reference, and OpenAI uses its
// default endpoint.
const trustStoredConfig = `default_provider: openrouter
providers:
  openai:
    enabled: false
    api_key: sk-openai-stored
  anthropic:
    enabled: false
    api_key: "${THORLENS_TEST_ANTHROPIC_KEY}"
    base_url: https://anthropic-gateway.example
  openrouter:
    enabled: true
    api_key: sk-openrouter-stored
  ollama:
    enabled: false
    api_key: sk-ollama-stored
    base_url: http://127.0.0.1:11434
`

// postAgentConfigJSON sends body to the settings API as it is.
func postAgentConfigJSON(handler *APIHandler, body []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/agents/config", bytes.NewReader(body))
	response := httptest.NewRecorder()
	handler.HandleSaveAgentConfig(response, request)
	return response
}

// getAgentConfigJSON answers GET /api/agents/config as generic JSON.
func getAgentConfigJSON(t *testing.T, handler *APIHandler) (map[string]any, string) {
	t.Helper()
	response := httptest.NewRecorder()
	handler.HandleGetAgentConfig(response, httptest.NewRequest(http.MethodGet, "/api/agents/config", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("get config: status = %d, body %s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return body, response.Body.String()
}

// providerJSON returns one provider block of a GET /api/agents/config answer.
func providerJSON(t *testing.T, config map[string]any, name string) map[string]any {
	t.Helper()
	providers, _ := config["providers"].(map[string]any)
	provider, ok := providers[name].(map[string]any)
	if !ok {
		t.Fatalf("config has no provider %q: %v", name, config["providers"])
	}
	return provider
}

// storedProviders returns the provider blocks of the saved file as written.
func storedProviders(t *testing.T) agentconfig.ProvidersConfig {
	t.Helper()
	cfg, err := agentconfig.LoadConfigRaw(getConfigPath())
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	return cfg.Providers
}

// H-02: a stored key belongs to the endpoint it was saved for. A save that
// moves a provider to another scheme, host or port without a key clears the
// stored one and says so; any other save keeps it. Before, the key was kept
// and sent to the new host.
func TestAgentConfigSaveClearsAStoredKeyWhenTheEndpointMoves(t *testing.T) {
	type keys struct{ openai, anthropic, openrouter, ollama string }
	stored := keys{"sk-openai-stored", "${THORLENS_TEST_ANTHROPIC_KEY}", "sk-openrouter-stored", "sk-ollama-stored"}
	for _, test := range []struct {
		name        string
		change      func(*agentconfig.ProvidersConfig)
		wantKeys    keys
		wantCleared []string
	}{
		{"model only", func(p *agentconfig.ProvidersConfig) { p.OpenRouter.Model = "other/model" }, stored, nil},
		{"path on the same host", func(p *agentconfig.ProvidersConfig) {
			p.OpenRouter.BaseURL = "https://openrouter.ai/api/v2/"
		}, stored, nil},
		{"same host with its default port", func(p *agentconfig.ProvidersConfig) {
			p.OpenRouter.BaseURL = "https://OpenRouter.ai:443/api/v1"
		}, stored, nil},
		{"a trailing slash", func(p *agentconfig.ProvidersConfig) {
			p.Anthropic.BaseURL = "https://anthropic-gateway.example/"
		}, stored, nil},
		{"OpenAI's default endpoint written out", func(p *agentconfig.ProvidersConfig) {
			p.OpenAI.BaseURL = "https://api.openai.com/v1"
		}, stored, nil},
		{"OpenAI off its default endpoint", func(p *agentconfig.ProvidersConfig) {
			p.OpenAI.BaseURL = "https://gateway.example/v1"
		}, keys{"", stored.anthropic, stored.openrouter, stored.ollama}, []string{"openai"}},
		{"another host", func(p *agentconfig.ProvidersConfig) {
			p.OpenRouter.BaseURL = "https://gateway.example/v1"
		}, keys{stored.openai, stored.anthropic, "", stored.ollama}, []string{"openrouter"}},
		{"another port", func(p *agentconfig.ProvidersConfig) {
			p.Ollama.BaseURL = "http://127.0.0.1:11435"
		}, keys{stored.openai, stored.anthropic, stored.openrouter, ""}, []string{"ollama"}},
		{"another scheme", func(p *agentconfig.ProvidersConfig) {
			p.Ollama.BaseURL = "https://127.0.0.1:11434"
		}, keys{stored.openai, stored.anthropic, stored.openrouter, ""}, []string{"ollama"}},
		{"an environment reference moves with its endpoint", func(p *agentconfig.ProvidersConfig) {
			p.Anthropic.BaseURL = ""
		}, keys{stored.openai, "", stored.openrouter, stored.ollama}, []string{"anthropic"}},
		{"two providers move", func(p *agentconfig.ProvidersConfig) {
			p.OpenRouter.BaseURL = "https://gateway.example/v1"
			p.Ollama.BaseURL = "http://localhost:4000/v1"
		}, keys{stored.openai, stored.anthropic, "", ""}, []string{"openrouter", "ollama"}},
		{"a new key for the new host", func(p *agentconfig.ProvidersConfig) {
			p.OpenRouter.BaseURL = "https://gateway.example/v1"
			p.OpenRouter.APIKey = "sk-gateway-new"
		}, keys{stored.openai, stored.anthropic, "sk-gateway-new", stored.ollama}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			restoreCWD := chdirTemp(t)
			defer restoreCWD()
			writeAgentConfigFile(t, trustStoredConfig)
			handler := &APIHandler{agentService: &AgentService{}}

			cfg := getAgentConfig(t, handler)
			test.change(&cfg.Providers)
			body, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			response := postAgentConfigJSON(handler, body)
			if response.Code != http.StatusOK {
				t.Fatalf("save: status = %d, body %s", response.Code, response.Body.String())
			}
			var answer struct {
				Status  string   `json:"status"`
				Cleared []string `json:"cleared_api_keys"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || answer.Status != "ok" ||
				!slices.Equal(answer.Cleared, test.wantCleared) {
				t.Errorf("save answer = %s (decode error %v), want status ok and cleared_api_keys %v",
					response.Body.String(), err, test.wantCleared)
			}
			saved := storedProviders(t)
			got := keys{saved.OpenAI.APIKey, saved.Anthropic.APIKey, saved.OpenRouter.APIKey, saved.Ollama.APIKey}
			if got != test.wantKeys {
				t.Errorf("stored keys = %+v, want %+v", got, test.wantKeys)
			}
		})
	}
}

// H-02: a base URL that a save sets or changes must be https, or http to the
// loopback interface, and must not carry a user name or password. Before, any
// string was stored.
func TestAgentConfigSaveAcceptsOnlySafeBaseURLs(t *testing.T) {
	for _, test := range []struct {
		name, baseURL string
		want          int
	}{
		{"https", "https://gateway.example/v1", http.StatusOK},
		{"https with a port", "https://gateway.example:8443", http.StatusOK},
		{"http to localhost", "http://localhost:4000/v1", http.StatusOK},
		{"http to 127.0.0.0/8", "http://127.0.0.2:11434", http.StatusOK},
		{"http to ::1", "http://[::1]:11434", http.StatusOK},
		{"empty, the provider's default", "", http.StatusOK},
		{"http to another host", "http://gateway.example/v1", http.StatusBadRequest},
		{"http to a private address", "http://192.168.1.10:11434", http.StatusOK},
		{"http to a link-local address", "http://169.254.169.254/v1", http.StatusBadRequest},
		{"http to a name that starts like localhost", "http://localhost.gateway.example", http.StatusBadRequest},
		{"user name and password", "https://user:secret@gateway.example/v1", http.StatusBadRequest},
		{"user name only", "http://user@127.0.0.1:11434", http.StatusBadRequest},
		{"another scheme", "ftp://gateway.example/v1", http.StatusBadRequest},
		{"no scheme", "gateway.example/v1", http.StatusBadRequest},
		{"no host", "https:///v1", http.StatusBadRequest},
		{"blank around the URL", " https://gateway.example/v1", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			restoreCWD := chdirTemp(t)
			defer restoreCWD()
			handler := &APIHandler{agentService: &AgentService{}}
			cfg := agentconfig.Config{}
			agentconfig.ApplyDefaults(&cfg)
			cfg.Providers.Anthropic.BaseURL = test.baseURL
			body, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}

			response := postAgentConfigJSON(handler, body)
			if response.Code != test.want {
				t.Fatalf("save: status = %d, want %d; body %s", response.Code, test.want, response.Body.String())
			}
			if test.want == http.StatusOK {
				return
			}
			if !strings.Contains(response.Body.String(), "providers.anthropic.base_url") {
				t.Errorf("answer %s does not name the setting", response.Body.String())
			}
			if strings.Contains(response.Body.String(), "secret") {
				t.Errorf("answer %s repeats the password", response.Body.String())
			}
			if _, err := os.Stat(getConfigPath()); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused save wrote the configuration file (stat error %v)", err)
			}
		})
	}
}

// A base URL written into the file by hand is the operator's and stays as it
// is when a save from the UI does not change it, even where the API would not
// accept it as a new value.
func TestAgentConfigSaveKeepsAnUnchangedStoredBaseURL(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	writeAgentConfigFile(t, "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n"+
		"    api_key: sk-lan-stored\n    base_url: http://192.168.1.10:11434\n")
	handler := &APIHandler{agentService: &AgentService{}}

	cfg := getAgentConfig(t, handler)
	cfg.Providers.Ollama.Model = "other-model"
	postAgentConfig(t, handler, cfg)
	if saved := storedProviders(t).Ollama; saved.BaseURL != "http://192.168.1.10:11434" || saved.APIKey != "sk-lan-stored" {
		t.Errorf("stored ollama = %+v, want the base URL and key unchanged", saved)
	}
}

// H-02: the settings API cannot add a ${NAME} reference outside api_key,
// where the server would expand it from its environment. A reference in
// api_key is stored as written.
func TestAgentConfigSaveRefusesEnvReferencesOutsideAPIKeys(t *testing.T) {
	for _, test := range []struct {
		name    string
		change  func(*agentconfig.Config)
		setting string
	}{
		{"model", func(c *agentconfig.Config) { c.Providers.OpenAI.Model = "${HOME}" }, "providers.openai.model"},
		{"base URL", func(c *agentconfig.Config) {
			c.Providers.OpenRouter.BaseURL = "https://${THORLENS_TEST_GATEWAY}/v1"
		}, "providers.openrouter.base_url"},
	} {
		t.Run(test.name, func(t *testing.T) {
			restoreCWD := chdirTemp(t)
			defer restoreCWD()
			handler := &APIHandler{agentService: &AgentService{}}
			cfg := agentconfig.Config{}
			agentconfig.ApplyDefaults(&cfg)
			test.change(&cfg)
			body, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			response := postAgentConfigJSON(handler, body)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), test.setting) {
				t.Errorf("save: status = %d, body %s; want 400 that names %s", response.Code, response.Body.String(), test.setting)
			}
		})
	}

	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	handler := &APIHandler{agentService: &AgentService{}}
	cfg := agentconfig.Config{}
	agentconfig.ApplyDefaults(&cfg)
	cfg.Providers.OpenAI.Enabled = true
	cfg.DefaultProvider = "openai"
	cfg.Providers.OpenAI.APIKey = "${OPENAI_API_KEY}"
	postAgentConfig(t, handler, cfg)
	if got := storedProviders(t).OpenAI.APIKey; got != "${OPENAI_API_KEY}" {
		t.Errorf("stored api_key = %q, want the reference as written", got)
	}
}

// H-02: GET /api/agents/runs/{id} reports the model as configured. Before, a
// stored model of "${NAME}" was expanded, so the run record carried the value
// of a variable of the server's environment. The stored file with such a
// model no longer loads, and the start says why.
func TestAgentRunRecordNeverHoldsAnExpandedModel(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	t.Setenv("THORLENS_TEST_AGENT_MODEL", "model-from-env")
	lens := newAgentTestLens(t, lifecycleCompletePage)
	handler, service := newAgentStartTestHandler(t, map[string]string{"lifecycle.yaml": lifecycleScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")
	writeAgentConfigFile(t, "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n"+
		"    model: ${THORLENS_TEST_AGENT_MODEL}\n    base_url: http://127.0.0.1:1\n")

	response := serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"scenario_path":"lifecycle.yaml","dry_run":true}`)
	waitForAgentWorkers(t, service)
	runs, err := service.ListRuns("", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if record := getLifecycleRun(t, handler, run.RunID); strings.Contains(record.LLMModel, "model-from-env") {
			t.Errorf("run %s llm_model = %q, the value of the environment variable", run.RunID, record.LLMModel)
		}
	}
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "providers.ollama.model") ||
		strings.Contains(response.Body.String(), "model-from-env") {
		t.Errorf("start: status = %d, body %s; want 500 that names providers.ollama.model", response.Code, response.Body.String())
	}
}

// M-43: GET /api/agents/config tells per provider whether a key is stored,
// and never the key. A reference counts as a stored key.
func TestAgentConfigReportsWhichProvidersHaveAStoredKey(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	t.Setenv("THORLENS_TEST_ANTHROPIC_KEY", "sk-anthropic-from-env")
	writeAgentConfigFile(t, trustStoredConfig)
	handler := &APIHandler{agentService: &AgentService{}}

	config, raw := getAgentConfigJSON(t, handler)
	for name, want := range map[string]bool{
		"openai": true, "anthropic": true, "openrouter": true, "ollama": true, "gemini": false,
	} {
		if got, ok := providerJSON(t, config, name)["has_key"].(bool); !ok || got != want {
			t.Errorf("providers.%s.has_key = %v (present %v), want %v", name, got, ok, want)
		}
	}
	if strings.Contains(raw, "sk-") || strings.Contains(raw, "api_key") || strings.Contains(raw, "THORLENS_TEST_ANTHROPIC_KEY") {
		t.Errorf("GET /api/agents/config shows a key: %s", raw)
	}
}

// M-43: a save removes a stored key when it says has_key false and sends no
// key. A save that sends back has_key true, or no has_key, keeps the key.
func TestAgentConfigSaveRemovesAStoredKeyOnRequest(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	writeAgentConfigFile(t, trustStoredConfig)
	handler := &APIHandler{agentService: &AgentService{}}

	config, _ := getAgentConfigJSON(t, handler)
	providerJSON(t, config, "openrouter")["has_key"] = false
	delete(providerJSON(t, config, "ollama"), "has_key")
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if response := postAgentConfigJSON(handler, body); response.Code != http.StatusOK {
		t.Fatalf("save: status = %d, body %s", response.Code, response.Body.String())
	}
	saved := storedProviders(t)
	if saved.OpenRouter.APIKey != "" {
		t.Errorf("openrouter api_key = %q, want it removed", saved.OpenRouter.APIKey)
	}
	if saved.Ollama.APIKey != "sk-ollama-stored" || saved.Anthropic.APIKey != "${THORLENS_TEST_ANTHROPIC_KEY}" {
		t.Errorf("ollama api_key = %q, anthropic api_key = %q; want both kept", saved.Ollama.APIKey, saved.Anthropic.APIKey)
	}
	if after, _ := getAgentConfigJSON(t, handler); providerJSON(t, after, "openrouter")["has_key"] != false {
		t.Errorf("providers.openrouter.has_key after the removal = %v, want false", providerJSON(t, after, "openrouter")["has_key"])
	}
}

// M-43: a key is stored without the blanks around it, and a key with blanks
// or control characters inside is refused. Before, either was stored as typed
// and failed only at the first model request.
func TestAgentConfigSaveTrimsAndChecksKeys(t *testing.T) {
	for _, test := range []struct {
		name, key, want string
		status          int
	}{
		{"blanks around the key", "  sk-trimmed\n", "sk-trimmed", http.StatusOK},
		{"a space inside", "sk-first sk-second", "", http.StatusBadRequest},
		{"a tab inside", "sk-first\tsk-second", "", http.StatusBadRequest},
		{"a control character", "sk-bell\a", "", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			restoreCWD := chdirTemp(t)
			defer restoreCWD()
			handler := &APIHandler{agentService: &AgentService{}}
			cfg := agentconfig.Config{}
			agentconfig.ApplyDefaults(&cfg)
			cfg.Providers.OpenAI.APIKey = test.key
			body, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			response := postAgentConfigJSON(handler, body)
			if response.Code != test.status {
				t.Fatalf("save: status = %d, want %d; body %s", response.Code, test.status, response.Body.String())
			}
			if test.status != http.StatusOK {
				if !strings.Contains(response.Body.String(), "providers.openai.api_key") || strings.Contains(response.Body.String(), "sk-") {
					t.Errorf("answer %s; want it to name the setting and not to repeat the key", response.Body.String())
				}
				return
			}
			if got := storedProviders(t).OpenAI.APIKey; got != test.want {
				t.Errorf("stored api_key = %q, want %q", got, test.want)
			}
		})
	}
}
