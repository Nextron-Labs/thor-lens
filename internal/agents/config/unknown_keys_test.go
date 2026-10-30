package config

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// A key the configuration does not know, a misspelled one included, is
// ignored, so the setting it was meant for silently keeps its default. Such a
// file still loads, but the loader says which keys it ignored.
func TestLoadConfigWarnsAboutUnknownKeys(t *testing.T) {
	path := writeConfig(t, "llm:\n  timeout_secs: 10\n  retry_attempt: 9\nproviders:\n  openai:\n    apikey: sk-typo\n")
	loaders := map[string]func(string) (*Config, error){
		"LoadConfig":    LoadConfig,
		"LoadConfigRaw": LoadConfigRaw,
	}
	for name, load := range loaders {
		t.Run(name, func(t *testing.T) {
			logs := captureConfigLog(t)

			cfg, err := load(path)
			if err != nil {
				t.Fatalf("%s() error = %v, want a file with unknown keys to load", name, err)
			}
			if cfg.LLM.TimeoutSeconds != DefaultLLMTimeoutSeconds || cfg.LLM.RetryAttempts != DefaultLLMRetryAttempts {
				t.Fatalf("%s() llm = %+v, want the defaults", name, cfg.LLM)
			}
			// JSON escapes the backslashes of a Windows path, so look for the name.
			for _, want := range []string{`"level":"warn"`, "agent_config.yaml", "timeout_secs", "retry_attempt", "apikey"} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("%s() log lacks %q: %s", name, want, logs.String())
				}
			}
		})
	}
}

// Every key the configuration knows loads without a warning, the deprecated
// ones that older versions wrote included.
func TestLoadConfigKnownKeysDoNotWarn(t *testing.T) {
	path := writeConfig(t, `default_provider: openai
providers:
  openai: {enabled: true, api_key: sk-1, model: m, base_url: "http://openai.test", cloud: false}
  anthropic: {enabled: false, api_key: "", model: m}
  openrouter: {enabled: false, model: m, base_url: "http://openrouter.test"}
  ollama: {enabled: false, model: m, base_url: "http://127.0.0.1:11434", cloud: false}
  gemini: {enabled: false, model: m}
llm: {timeout_seconds: 60, retry_attempts: 2, structured_output_retries: 1, max_output_tokens: 1024}
default_limits: {max_events_per_expansion: 10, max_context_tokens: 8000}
safety:
  require_cloud_explicit: true
  redaction: {strip_hostnames: true, strip_usernames: false, strip_paths: false, strip_ips: false}
mcp: {server_url: "http://127.0.0.1:8080/sse", timeout_seconds: 30, retry_attempts: 3}
`)
	logs := captureConfigLog(t)

	if _, err := LoadConfig(path); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("a file with known keys only was logged: %s", logs.String())
	}
}

// captureConfigLog sends the global logger to a buffer for the rest of the
// test. No goroutine of these tests logs.
func captureConfigLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	previous := log.Logger
	log.Logger = zerolog.New(logs)
	t.Cleanup(func() { log.Logger = previous })
	return logs
}
