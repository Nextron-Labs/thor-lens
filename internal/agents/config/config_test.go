package config

import "testing"

func TestApplyDefaultsUsesCurrentSupportedModels(t *testing.T) {
	cfg := &Config{}

	ApplyDefaults(cfg)

	if cfg.Providers.OpenAI.Model != DefaultOpenAIModel {
		t.Fatalf("OpenAI model = %q, want %q", cfg.Providers.OpenAI.Model, DefaultOpenAIModel)
	}
	if cfg.Providers.Ollama.Model != DefaultOllamaModel {
		t.Fatalf("Ollama model = %q, want %q", cfg.Providers.Ollama.Model, DefaultOllamaModel)
	}
}

func TestApplyDefaultsPreservesConfiguredModels(t *testing.T) {
	cfg := &Config{}
	cfg.Providers.OpenAI.Model = "custom-openai-model"
	cfg.Providers.Ollama.Model = "custom-ollama-model"

	ApplyDefaults(cfg)

	if cfg.Providers.OpenAI.Model != "custom-openai-model" {
		t.Fatalf("OpenAI model was overwritten: %q", cfg.Providers.OpenAI.Model)
	}
	if cfg.Providers.Ollama.Model != "custom-ollama-model" {
		t.Fatalf("Ollama model was overwritten: %q", cfg.Providers.Ollama.Model)
	}
}
