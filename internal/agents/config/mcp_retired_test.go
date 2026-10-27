package config

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The mcp block (server_url, timeout_seconds, retry_attempts) had no reader:
// the agents CLI takes --server, the server hands its own endpoint to workers,
// and the MCP client has a fixed timeout and no retries. Every save still wrote
// it, with the stale /sse URL as default. Files and API clients that carry it
// must keep working, but neither a save nor the settings API carries it on.

func TestRetiredMCPBlockInAFileIsAcceptedAndDropped(t *testing.T) {
	path := writeConfig(t, "default_provider: openai\n"+
		"providers:\n  openai:\n    enabled: true\n    api_key: sk-test\n"+
		"mcp:\n  server_url: http://127.0.0.1:8080/sse\n  timeout_seconds: 30\n  retry_attempts: 3\n")

	for name, load := range map[string]func(string) (*Config, error){"LoadConfig": LoadConfig, "LoadConfigRaw": LoadConfigRaw} {
		t.Run(name, func(t *testing.T) {
			cfg, err := load(path)
			if err != nil {
				t.Fatalf("%s() error = %v, want a file with the mcp block to load", name, err)
			}
			if !cfg.Providers.OpenAI.Enabled || cfg.Providers.OpenAI.APIKey != "sk-test" {
				t.Fatalf("%s() lost the settings next to the mcp block: %+v", name, cfg.Providers.OpenAI)
			}
			assertNoMCPBlock(t, cfg)
		})
	}
}

func TestDefaultConfigHasNoMCPBlock(t *testing.T) {
	var cfg Config
	ApplyDefaults(&cfg)
	assertNoMCPBlock(t, &cfg)
}

func TestRetiredMCPBlockInAJSONBodyIsAcceptedAndDropped(t *testing.T) {
	var cfg Config
	decoder := json.NewDecoder(strings.NewReader(`{"mcp":{"server_url":"http://127.0.0.1:8080/sse","timeout_seconds":30,"retry_attempts":3},"safety":{"redaction":{"strip_ips":true}}}`))
	decoder.DisallowUnknownFields() // the settings API decodes strictly
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatalf("decoding a body that still sends the mcp block: %v", err)
	}

	ApplyDefaults(&cfg)
	if !cfg.Safety.Redaction.StripIPs {
		t.Fatal("settings next to the mcp block were lost")
	}
	assertNoMCPBlock(t, &cfg)
}

// assertNoMCPBlock fails if a save (YAML) or the settings API (JSON) would
// write the mcp block for cfg.
func assertNoMCPBlock(t *testing.T, cfg *Config) {
	t.Helper()
	saved, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "mcp:") || strings.Contains(string(saved), "server_url") {
		t.Errorf("saved YAML still carries the mcp block:\n%s", saved)
	}
	response, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(response), `"mcp"`) || strings.Contains(string(response), "server_url") {
		t.Errorf("settings API response still carries the mcp block: %s", response)
	}
}
