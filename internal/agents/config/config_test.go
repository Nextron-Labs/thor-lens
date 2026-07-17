package config

import "testing"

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
