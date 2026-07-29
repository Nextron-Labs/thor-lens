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

	t.Run(string(ProviderOpenRouter), func(t *testing.T) {
		testProviderLive(t, ProviderOpenRouter, ProviderConfig{
			APIKey:                  cfg.Providers.OpenRouter.APIKey,
			Model:                   cfg.Providers.OpenRouter.Model,
			BaseURL:                 cfg.Providers.OpenRouter.BaseURL,
			MaxTokens:               cfg.LLM.MaxOutputTokens,
			TimeoutSeconds:          cfg.LLM.TimeoutSeconds,
			RetryAttempts:           cfg.LLM.RetryAttempts,
			StructuredOutputRetries: cfg.LLM.StructuredOutputRetries,
		})
	})
	t.Run(string(ProviderOllama), func(t *testing.T) {
		testProviderLive(t, ProviderOllama, ProviderConfig{
			APIKey:                  cfg.Providers.Ollama.APIKey,
			Model:                   cfg.Providers.Ollama.Model,
			BaseURL:                 cfg.Providers.Ollama.BaseURL,
			Cloud:                   cfg.Providers.Ollama.Cloud,
			MaxTokens:               cfg.LLM.MaxOutputTokens,
			TimeoutSeconds:          cfg.LLM.TimeoutSeconds,
			RetryAttempts:           cfg.LLM.RetryAttempts,
			StructuredOutputRetries: cfg.LLM.StructuredOutputRetries,
		})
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
	t.Logf("%s Chat passed", provider)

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
	t.Logf("%s ParseMission passed", provider)

	event := EventData{
		EventID:     "synthetic-live-event",
		Timestamp:   "2026-07-21T08:00:00Z",
		TsPrecision: "second",
		ObjectType:  "File",
		TimeKind:    "CREATED",
		Title:       "Synthetic service.exe creation",
		Entity:      `C:\Windows\Temp\service.exe`,
		Score:       83,
		Hostname:    "synthetic-host",
		Details: map[string]interface{}{
			"path":   `C:\Windows\Temp\service.exe`,
			"source": "synthetic live-provider test",
		},
	}
	analysis, err := client.AnalyzeEvent(ctx, event, nil)
	if err != nil {
		t.Fatalf("%s AnalyzeEvent: %v", provider, err)
	}
	if analysis == nil || strings.TrimSpace(analysis.Summary) == "" || strings.TrimSpace(analysis.Severity) == "" {
		t.Fatalf("%s AnalyzeEvent returned incomplete structured output: %#v", provider, analysis)
	}
	t.Logf("%s AnalyzeEvent passed", provider)

	actionPlan, err := client.DecideActions(ctx, event, analysis, []GoalData{{
		ID:              "goal-live",
		Description:     "Triage the synthetic event",
		SuccessCriteria: "Return a structured action decision",
		Priority:        1,
	}})
	if err != nil {
		t.Fatalf("%s DecideActions: %v", provider, err)
	}
	if actionPlan == nil || strings.TrimSpace(actionPlan.Explanation) == "" {
		t.Fatalf("%s DecideActions returned incomplete structured output: %#v", provider, actionPlan)
	}
	t.Logf("%s DecideActions passed", provider)
}
