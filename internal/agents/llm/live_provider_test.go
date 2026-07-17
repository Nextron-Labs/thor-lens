package llm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestLiveConfiguredProviders(t *testing.T) {
	if os.Getenv("THOR_LENS_LIVE_LLM") != "1" {
		t.Skip("set THOR_LENS_LIVE_LLM=1 to run live provider checks")
	}

	configPath := os.Getenv("THOR_LENS_AGENT_CONFIG")
	if configPath == "" {
		t.Fatal("THOR_LENS_AGENT_CONFIG is required for live provider checks")
	}

	cfg, err := agentconfig.LoadConfig(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.Providers.OpenRouter.APIKey == "" {
		t.Fatal("OpenRouter API key is not configured")
	}
	if cfg.Providers.Ollama.APIKey == "" || !cfg.Providers.Ollama.Cloud {
		t.Fatal("Ollama Cloud API key/cloud config is not configured")
	}

	testProviderLive(t, ProviderOpenRouter, ProviderConfig{
		APIKey:  cfg.Providers.OpenRouter.APIKey,
		Model:   cfg.Providers.OpenRouter.Model,
		BaseURL: cfg.Providers.OpenRouter.BaseURL,
	})
	testProviderLive(t, ProviderOllama, ProviderConfig{
		APIKey:  cfg.Providers.Ollama.APIKey,
		Model:   cfg.Providers.Ollama.Model,
		BaseURL: cfg.Providers.Ollama.BaseURL,
		Cloud:   cfg.Providers.Ollama.Cloud,
	})
}

func testProviderLive(t *testing.T, provider Provider, providerConfig ProviderConfig) {
	t.Helper()

	client, err := NewClient(provider, providerConfig)
	if err != nil {
		t.Fatalf("%s NewClient: %v", provider, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	reply, err := client.Chat(ctx, "Reply with exactly: thorlens-live-ok", "Return the required text.")
	if err != nil {
		t.Fatalf("%s Chat: %v", provider, err)
	}
	if !strings.Contains(strings.ToLower(reply), "thorlens-live-ok") {
		t.Fatalf("%s Chat reply did not include marker: %q", provider, reply)
	}

	plan, err := client.ParseMission(ctx, "Get a small set of seed events with score >= 70 for initial forensic triage.")
	if err != nil {
		t.Fatalf("%s ParseMission: %v", provider, err)
	}
	if plan == nil || len(plan.InitialTodos) == 0 {
		t.Fatalf("%s ParseMission returned no initial todos: %#v", provider, plan)
	}
	firstQuery := strings.ToLower(strings.TrimSpace(plan.InitialTodos[0].Query))
	if !strings.HasPrefix(firstQuery, "get_high_score_events(") && !strings.HasPrefix(firstQuery, "search_events(") {
		t.Fatalf("%s ParseMission returned unsupported first query %q", provider, plan.InitialTodos[0].Query)
	}
}
