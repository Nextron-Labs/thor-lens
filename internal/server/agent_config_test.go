package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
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

func TestSaveBlankKeyKeepsEnvReference(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	t.Setenv("KEEP_REF_KEY", "sk-live-secret")
	t.Setenv("KEEP_REF_URL", "https://gateway.example/v1")
	t.Setenv("KEEP_REF_MODEL", "gateway-model")
	writeAgentConfigFile(t, `default_provider: openai
providers:
  openai:
    enabled: true
    api_key: "${KEEP_REF_KEY}"
    model: "${KEEP_REF_MODEL}"
    base_url: "${KEEP_REF_URL}"
`)
	handler := &APIHandler{agentService: &AgentService{}}

	// The UI is shown what is stored: no key, and the references as written.
	shown := getAgentConfig(t, handler)
	if shown.Providers.OpenAI.APIKey != "" {
		t.Fatalf("GET /agents/config leaked the API key: %q", shown.Providers.OpenAI.APIKey)
	}
	if shown.Providers.OpenAI.Model != "${KEEP_REF_MODEL}" || shown.Providers.OpenAI.BaseURL != "${KEEP_REF_URL}" {
		t.Errorf("GET /agents/config resolved the references: model=%q base_url=%q",
			shown.Providers.OpenAI.Model, shown.Providers.OpenAI.BaseURL)
	}

	// Saving it unchanged must not replace the references with their values.
	postAgentConfig(t, handler, shown)
	saved := readAgentConfigFile(t)
	for _, reference := range []string{"${KEEP_REF_KEY}", "${KEEP_REF_MODEL}", "${KEEP_REF_URL}"} {
		if !strings.Contains(saved, reference) {
			t.Errorf("saved config lost %s:\n%s", reference, saved)
		}
	}
	for _, value := range []string{"sk-live-secret", "gateway-model", "gateway.example"} {
		if strings.Contains(saved, value) {
			t.Errorf("saved config contains the resolved value %q:\n%s", value, saved)
		}
	}

	// Workers keep receiving the resolved values.
	resolved, err := handler.agentService.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig() error = %v", err)
	}
	openai := resolved.Providers.OpenAI
	if openai.APIKey != "sk-live-secret" || openai.Model != "gateway-model" || openai.BaseURL != "https://gateway.example/v1" {
		t.Fatalf("GetConfig() did not resolve the references: %+v", openai)
	}
}

func TestSaveBlankKeyKeepsEnvReferenceFromHomeConfig(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	// With no ./config/agent_config.yaml the server shows, and a save builds
	// on, ~/.thorlens-agents/config.yaml; its references must survive too.
	t.Setenv("KEEP_REF_KEY", "sk-live-secret")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home dir: %v", err)
	}
	homeConfig := filepath.Join(home, ".thorlens-agents", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(homeConfig), 0o755); err != nil {
		t.Fatalf("create home config dir: %v", err)
	}
	body := "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n    api_key: \"${KEEP_REF_KEY}\"\n"
	if err := os.WriteFile(homeConfig, []byte(body), 0o600); err != nil {
		t.Fatalf("write home config: %v", err)
	}
	handler := &APIHandler{agentService: &AgentService{}}

	postAgentConfig(t, handler, getAgentConfig(t, handler))

	saved := readAgentConfigFile(t)
	if !strings.Contains(saved, "${KEEP_REF_KEY}") || strings.Contains(saved, "sk-live-secret") {
		t.Fatalf("saved config did not keep the home config's reference:\n%s", saved)
	}
}

func TestSaveConfigIsAtomicAndKeepsBackup(t *testing.T) {
	t.Run("unreadable file is copied to .bak once", func(t *testing.T) {
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		const precious = "default_provider: openai\nproviders:\n  openai:\n    enabled: true\n    api_key: \"sk-precious\"\n    model: my-model\nllm:\n  timeout_seconds: 99999\n"
		writeAgentConfigFile(t, precious)
		handler := &APIHandler{agentService: &AgentService{}}

		// The settings screen shows defaults for a file it cannot load, and the
		// analyst saves from there.
		shown := getAgentConfig(t, handler)
		if shown.Providers.OpenAI.Enabled {
			t.Fatalf("GET /agents/config returned settings from an unreadable file: %+v", shown.Providers.OpenAI)
		}
		shown.Providers.Ollama.Enabled = true
		shown.DefaultProvider = "ollama"
		postAgentConfig(t, handler, shown)

		backupPath := getConfigPath() + ".bak"
		backup, err := os.ReadFile(backupPath)
		if err != nil {
			t.Fatalf("read backup: %v", err)
		}
		if string(backup) != precious {
			t.Fatalf("backup = %q, want the original file %q", backup, precious)
		}
		if runtime.GOOS != "windows" {
			assertFileMode(t, backupPath, 0o600)
		}
		if saved := loadSavedAgentConfig(t); !saved.Providers.Ollama.Enabled {
			t.Fatalf("save did not write the new settings: %+v", saved.Providers)
		}

		// The first backup wins: a later unreadable file does not replace it.
		writeAgentConfigFile(t, "providers: [")
		postAgentConfig(t, handler, shown)
		backup, err = os.ReadFile(backupPath)
		if err != nil {
			t.Fatalf("read backup: %v", err)
		}
		if string(backup) != precious {
			t.Fatalf("second save replaced the backup with %q", backup)
		}
	})

	t.Run("a file that cannot be backed up is not replaced", func(t *testing.T) {
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		// A directory in place of the file cannot be read, so it cannot be
		// copied either, and the save has to stop instead of destroying it.
		if err := os.MkdirAll(getConfigPath(), 0o755); err != nil {
			t.Fatalf("create config directory: %v", err)
		}
		kept := filepath.Join(getConfigPath(), "kept.txt")
		if err := os.WriteFile(kept, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write kept file: %v", err)
		}
		handler := &APIHandler{agentService: &AgentService{}}
		cfg := agentconfig.Config{}
		agentconfig.ApplyDefaults(&cfg)
		body, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal config: %v", err)
		}

		res := httptest.NewRecorder()
		handler.HandleSaveAgentConfig(res, httptest.NewRequest(http.MethodPost, "/api/agents/config", bytes.NewReader(body)))

		if res.Code != http.StatusInternalServerError || !strings.Contains(res.Body.String(), "back up") {
			t.Fatalf("save status = %d body=%s, want a 500 that mentions the backup", res.Code, res.Body.String())
		}
		if got, err := os.ReadFile(kept); err != nil || string(got) != "keep" {
			t.Fatalf("save touched the unreadable config: kept.txt = %q (err %v)", got, err)
		}
	})

	t.Run("readable and missing files are not backed up", func(t *testing.T) {
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		handler := &APIHandler{agentService: &AgentService{}}
		cfg := agentconfig.Config{}
		agentconfig.ApplyDefaults(&cfg)
		postAgentConfig(t, handler, cfg) // no file yet
		postAgentConfig(t, handler, cfg) // a readable file

		if _, err := os.Stat(getConfigPath() + ".bak"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("stat backup error = %v, want it not to exist", err)
		}
	})

	t.Run("save replaces the file instead of rewriting it in place", func(t *testing.T) {
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		handler := &APIHandler{agentService: &AgentService{}}
		cfg := agentconfig.Config{}
		agentconfig.ApplyDefaults(&cfg)
		postAgentConfig(t, handler, cfg)
		before := readAgentConfigFile(t)

		// A second name for the old file keeps showing what was there: an
		// in-place rewrite would change it, a replacement does not.
		link := filepath.Join(filepath.Dir(getConfigPath()), "old-config-link.yaml")
		if err := os.Link(getConfigPath(), link); err != nil {
			t.Skipf("hard links are not available: %v", err)
		}
		cfg.LLM.TimeoutSeconds = 240
		postAgentConfig(t, handler, cfg)

		if readAgentConfigFile(t) == before {
			t.Fatal("save did not change the configuration")
		}
		kept, err := os.ReadFile(link)
		if err != nil {
			t.Fatalf("read old file: %v", err)
		}
		if string(kept) != before {
			t.Fatalf("save rewrote the file in place; the old file now reads:\n%s", kept)
		}
	})

	t.Run("existing permissions are kept and a new file is private", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("permission bits are not meaningful on Windows")
		}
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		handler := &APIHandler{agentService: &AgentService{}}
		cfg := agentconfig.Config{}
		agentconfig.ApplyDefaults(&cfg)
		postAgentConfig(t, handler, cfg)
		assertFileMode(t, getConfigPath(), 0o600)

		if err := os.Chmod(getConfigPath(), 0o640); err != nil {
			t.Fatalf("chmod config: %v", err)
		}
		cfg.LLM.TimeoutSeconds = 240
		postAgentConfig(t, handler, cfg)
		assertFileMode(t, getConfigPath(), 0o640)
	})

	t.Run("a symlinked file stays a symlink", func(t *testing.T) {
		restoreCWD := chdirTemp(t)
		defer restoreCWD()

		handler := &APIHandler{agentService: &AgentService{}}
		cfg := agentconfig.Config{}
		agentconfig.ApplyDefaults(&cfg)
		postAgentConfig(t, handler, cfg)
		target := filepath.Join(t.TempDir(), "real-config.yaml")
		if err := os.Rename(getConfigPath(), target); err != nil {
			t.Fatalf("move config: %v", err)
		}
		if err := os.Symlink(target, getConfigPath()); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}

		cfg.LLM.TimeoutSeconds = 240
		postAgentConfig(t, handler, cfg)

		if info, err := os.Lstat(getConfigPath()); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("save replaced the symlink (err %v)", err)
		}
		saved, err := agentconfig.LoadConfig(target)
		if err != nil {
			t.Fatalf("load target: %v", err)
		}
		if saved.LLM.TimeoutSeconds != 240 {
			t.Fatalf("target timeout = %d, want the saved value", saved.LLM.TimeoutSeconds)
		}
	})
}

func TestGetConfigWarnsWhenExistingFileCannotBeLoaded(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()

	service := &AgentService{}
	getters := map[string]func() (*agentconfig.Config, error){
		"GetConfig":    service.GetConfig,
		"GetConfigRaw": service.GetConfigRaw,
	}
	logs := captureLog(t)

	// A missing file is the normal first-run state and stays quiet.
	for name, get := range getters {
		if _, err := get(); err != nil {
			t.Fatalf("%s() without a file error = %v", name, err)
		}
	}
	if logs.Len() != 0 {
		t.Fatalf("a missing config was logged: %s", logs.String())
	}

	// The settings API replaces an existing file that fails to load by
	// defaults, which the operator needs to be told about. A run does not
	// start with them: GetConfig returns the error.
	writeAgentConfigFile(t, "llm:\n  timeout_seconds: 99999\n")
	cfg, err := service.GetConfigRaw()
	if err != nil {
		t.Fatalf("GetConfigRaw() with an unusable file error = %v", err)
	}
	if cfg.LLM.TimeoutSeconds != agentconfig.DefaultLLMTimeoutSeconds {
		t.Fatalf("GetConfigRaw() did not fall back to the defaults: %+v", cfg.LLM)
	}
	for _, want := range []string{`"level":"warn"`, "agent_config.yaml", "timeout_seconds"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("GetConfigRaw() log lacks %q: %s", want, logs.String())
		}
	}
	if cfg, err := service.GetConfig(); err == nil || !strings.Contains(err.Error(), "agent_config.yaml") || !strings.Contains(err.Error(), "timeout_seconds") {
		t.Errorf("GetConfig() with an unusable file = %+v, %v; want an error naming the file and the reason", cfg, err)
	}
}

// GET /api/agents/config answers for a stored file that does not load with the
// fallback settings and load_error, naming the file and the reason, so that the
// settings dialog can say that saving replaces that file. A missing or valid
// file has no load_error.
func TestGetAgentConfigReportsAStoredFileThatDoesNotLoad(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	captureLog(t)
	handler := &APIHandler{agentService: &AgentService{}}

	get := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/agents/config", nil)
		res := httptest.NewRecorder()
		handler.HandleGetAgentConfig(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("get config status = %d body=%s", res.Code, res.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode config: %v", err)
		}
		return body
	}

	if body := get(); body["load_error"] != nil {
		t.Fatalf("a missing file has load_error %v", body["load_error"])
	}

	for _, tc := range []struct {
		name, content, reason string
	}{
		{"value out of range", "llm:\n  timeout_seconds: 99999\n", "timeout_seconds"},
		{"invalid YAML", "providers: [\n", "parse config YAML"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeAgentConfigFile(t, tc.content)
			body := get()
			loadError, _ := body["load_error"].(string)
			if !strings.Contains(loadError, "agent_config.yaml") || !strings.Contains(loadError, tc.reason) {
				t.Fatalf("load_error = %q, want the file and %q", loadError, tc.reason)
			}
			llm, _ := body["llm"].(map[string]any)
			if llm["timeout_seconds"] != float64(agentconfig.DefaultLLMTimeoutSeconds) {
				t.Fatalf("settings are not the fallback: llm = %v", llm)
			}
		})
	}

	// Saving the fallback replaces the file, which then loads.
	postAgentConfig(t, handler, getAgentConfig(t, handler))
	if body := get(); body["load_error"] != nil {
		t.Fatalf("a saved file has load_error %v", body["load_error"])
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	previous := log.Logger
	log.Logger = zerolog.New(logs)
	t.Cleanup(func() { log.Logger = previous })
	return logs
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %v, want %v", path, got, want)
	}
}

func writeAgentConfigFile(t *testing.T, body string) {
	t.Helper()
	path := getConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func readAgentConfigFile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(getConfigPath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	return string(raw)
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

// A start without "config" runs with the stored configuration. A file that
// exists but does not load refuses the start with the reason. Before, the run
// started with the next file in line or with the defaults, which enable no
// provider, and failed with "no default LLM provider is configured".
func TestAgentRunStartRefusesAStoredConfigThatDoesNotLoad(t *testing.T) {
	for _, test := range []struct {
		name string
		path func(home string) string
	}{
		{"stored file", func(string) string { return getConfigPath() }},
		{"home-directory file without a stored one", func(home string) string {
			return filepath.Join(home, ".thorlens-agents", "config.yaml")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A temporary working directory and home directory.
			restoreCWD := chdirTemp(t)
			defer restoreCWD()
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := test.path(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("llm:\n  timeout_seconds: 99999\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)
			golden, err := json.Marshal(map[string]string{"error": "Failed to load config: " + path +
				": invalid agent config: llm.timeout_seconds must be between 1 and 3600"})
			if err != nil {
				t.Fatal(err)
			}

			requireAgentAnswer(t, "single start", serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost,
				"/api/agents/runs", "", `{"scenario_path":"mission.yaml","dry_run":true}`), http.StatusInternalServerError, string(golden))
			requireAgentAnswer(t, "batch start", serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost,
				"/api/agents/runs/batch", "", `{"scenario_paths":["mission.yaml"],"dry_run":true}`), http.StatusInternalServerError, string(golden))
			if runs, err := service.ListRuns("", 10); err != nil || len(runs) != 0 {
				t.Errorf("runs = %d (error %v), want none", len(runs), err)
			}
		})
	}
}
