package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The cloud-approval setting is gone. Existing files and API clients that still
// send it must keep working, the value must have no effect, and saving must
// drop it instead of keeping a stale "true" that looks like a safeguard.

func TestRequireCloudExplicitInAFileIsAcceptedAndIgnored(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent_config.yaml")
			body := "default_provider: openai\n" +
				"providers:\n  openai:\n    enabled: true\n    api_key: sk-test\n" +
				"safety:\n  require_cloud_explicit: " + value + "\n  redaction:\n    strip_hostnames: true\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig() error = %v, want the deprecated key to be accepted", err)
			}
			if cfg.Safety.RequireCloudExplicit {
				t.Fatal("Safety.RequireCloudExplicit = true after load, want it cleared (the setting is ignored)")
			}
			if !cfg.Safety.Redaction.StripHostnames {
				t.Fatal("redaction settings in the same block were lost")
			}

			saved, err := yaml.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(saved), "require_cloud_explicit") {
				t.Fatalf("saved YAML still carries the deprecated key:\n%s", saved)
			}
		})
	}
}

func TestRequireCloudExplicitInAJSONBodyIsAcceptedAndDropped(t *testing.T) {
	var cfg Config
	decoder := json.NewDecoder(strings.NewReader(`{"safety":{"require_cloud_explicit":true,"redaction":{"strip_ips":true}}}`))
	decoder.DisallowUnknownFields() // the settings API decodes strictly
	if err := decoder.Decode(&cfg); err != nil {
		t.Fatalf("decoding a body that still sends the deprecated key: %v", err)
	}

	ApplyDefaults(&cfg)
	if cfg.Safety.RequireCloudExplicit {
		t.Fatal("ApplyDefaults kept the deprecated value, so a save would write it back")
	}
	if !cfg.Safety.Redaction.StripIPs {
		t.Fatal("redaction settings in the same block were lost")
	}

	out, err := json.Marshal(cfg.Safety)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "require_cloud_explicit") {
		t.Fatalf("GET response would still expose the deprecated key: %s", out)
	}
}
