package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

func TestAgentWorkerSelectsSupportedProviderExplicitly(t *testing.T) {
	worker := &AgentWorker{config: &config.Config{}}
	worker.config.Providers.Ollama.Enabled = true
	worker.config.Providers.Ollama.BaseURL = "http://localhost:11434"
	worker.config.Providers.Ollama.Model = "test"

	provider, providerConfig, err := worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() error = %v", err)
	}
	if provider != llm.ProviderOllama || providerConfig.Model != "test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}

	worker.config.Providers.Ollama.Cloud = true
	if _, _, err := worker.getLLMProviderConfig(); err == nil {
		t.Fatal("getLLMProviderConfig() accepted Ollama Cloud without an API key")
	}
	worker.config.Providers.Ollama.APIKey = "test-key"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() Ollama Cloud error = %v", err)
	}
	if provider != llm.ProviderOllama || !providerConfig.Cloud || providerConfig.APIKey != "test-key" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}

	worker.config.Providers.Ollama.Enabled = false
	worker.config.Providers.Ollama.Cloud = false
	worker.config.Providers.Anthropic.Enabled = true
	if _, _, err := worker.getLLMProviderConfig(); err == nil {
		t.Fatal("getLLMProviderConfig() accepted Anthropic without an API key")
	}

	worker.config.Providers.Anthropic.APIKey = "test-key"
	worker.config.Providers.Anthropic.Model = "claude-test"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() Anthropic error = %v", err)
	}
	if provider != llm.ProviderAnthropic || providerConfig.Model != "claude-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}

	worker.config.Providers.Anthropic.Enabled = false
	worker.config.Providers.OpenRouter.Enabled = true
	worker.config.Providers.OpenRouter.APIKey = "test-key"
	worker.config.Providers.OpenRouter.Model = "openrouter-test"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() OpenRouter error = %v", err)
	}
	if provider != llm.ProviderOpenRouter || providerConfig.Model != "openrouter-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
}

func TestResolveScenarioPathRejectsTraversalAndSymlinks(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside.yaml")
	if err := os.WriteFile(inside, []byte("id: test"), 0600); err != nil {
		t.Fatalf("write inside scenario: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	if err := os.WriteFile(outside, []byte("id: test"), 0600); err != nil {
		t.Fatalf("write outside scenario: %v", err)
	}
	service := &AgentService{scenarioDir: root}

	resolved, err := service.resolveScenarioPath(inside)
	wantResolved, evalErr := filepath.EvalSymlinks(inside)
	if evalErr != nil {
		t.Fatalf("resolve expected path: %v", evalErr)
	}
	if err != nil || resolved != wantResolved {
		t.Fatalf("resolve inside = %q, %v", resolved, err)
	}
	if _, err := service.resolveScenarioPath(outside); err == nil {
		t.Fatal("resolveScenarioPath() accepted a path outside the scenario directory")
	}
	symlink := filepath.Join(root, "link.yaml")
	if err := os.Symlink(outside, symlink); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := service.resolveScenarioPath(symlink); err == nil {
		t.Fatal("resolveScenarioPath() accepted a symlink escaping the scenario directory")
	}
}
