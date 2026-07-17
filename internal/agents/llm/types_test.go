package llm

import (
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestNewClientRejectsUnsupportedAndMisconfiguredProviders(t *testing.T) {
	if _, err := NewClient(ProviderOpenAI, ProviderConfig{}); err == nil {
		t.Fatal("NewClient() accepted OpenAI without an API key")
	}
	if _, err := NewClient(ProviderAnthropic, ProviderConfig{}); err == nil {
		t.Fatal("NewClient() accepted Anthropic without an API key")
	}
	if _, err := NewClient(ProviderOpenRouter, ProviderConfig{}); err == nil {
		t.Fatal("NewClient() accepted OpenRouter without an API key")
	}
	if _, err := NewClient(ProviderOllama, ProviderConfig{Cloud: true}); err == nil {
		t.Fatal("NewClient() accepted Ollama Cloud without an API key")
	}
	if _, err := NewClient(Provider("unknown"), ProviderConfig{}); err == nil {
		t.Fatal("NewClient() silently accepted unknown provider")
	}
}

func TestNewClientConfiguresAnthropic(t *testing.T) {
	client, err := NewClient(ProviderAnthropic, ProviderConfig{APIKey: "test-key", Model: "claude-test"})
	if err != nil {
		t.Fatalf("NewClient(Anthropic) error = %v", err)
	}
	anthropicClient, ok := client.(*AnthropicClient)
	if !ok {
		t.Fatalf("Anthropic client type = %T, want *AnthropicClient", client)
	}
	if anthropicClient.baseURL != "https://api.anthropic.com" {
		t.Fatalf("Anthropic base URL = %q", anthropicClient.baseURL)
	}
	if anthropicClient.model != "claude-test" {
		t.Fatalf("Anthropic model = %q", anthropicClient.model)
	}
}

func TestNewClientConfiguresOpenRouterCompatibilityEndpoint(t *testing.T) {
	client, err := NewClient(ProviderOpenRouter, ProviderConfig{APIKey: "test-key", BaseURL: "https://openrouter.ai/api/v1/"})
	if err != nil {
		t.Fatalf("NewClient(OpenRouter) error = %v", err)
	}
	openAIClient, ok := client.(*OpenAIClient)
	if !ok {
		t.Fatalf("OpenRouter client type = %T, want OpenAI-compatible client", client)
	}
	if openAIClient.baseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("OpenRouter base URL = %q", openAIClient.baseURL)
	}
	if openAIClient.model != agentconfig.DefaultOpenRouterModel {
		t.Fatalf("OpenRouter model = %q, want %q", openAIClient.model, agentconfig.DefaultOpenRouterModel)
	}
}

func TestNewClientConfiguresOllamaCompatibilityEndpoint(t *testing.T) {
	client, err := NewClient(ProviderOllama, ProviderConfig{BaseURL: "http://localhost:11434"})
	if err != nil {
		t.Fatalf("NewClient(Ollama) error = %v", err)
	}
	openAIClient, ok := client.(*OpenAIClient)
	if !ok {
		t.Fatalf("Ollama client type = %T, want OpenAI-compatible client", client)
	}
	if openAIClient.baseURL != "http://localhost:11434/v1" {
		t.Fatalf("Ollama base URL = %q", openAIClient.baseURL)
	}
	if openAIClient.model != agentconfig.DefaultOllamaModel {
		t.Fatalf("Ollama model = %q, want %q", openAIClient.model, agentconfig.DefaultOllamaModel)
	}
}

func TestNewClientConfiguresOllamaCloudEndpoint(t *testing.T) {
	client, err := NewClient(ProviderOllama, ProviderConfig{APIKey: "test-key", Cloud: true})
	if err != nil {
		t.Fatalf("NewClient(Ollama Cloud) error = %v", err)
	}
	ollamaClient, ok := client.(*OllamaClient)
	if !ok {
		t.Fatalf("Ollama Cloud client type = %T, want *OllamaClient", client)
	}
	if ollamaClient.baseURL != agentconfig.DefaultOllamaCloudURL {
		t.Fatalf("Ollama Cloud base URL = %q, want %q", ollamaClient.baseURL, agentconfig.DefaultOllamaCloudURL)
	}
	if ollamaClient.model != agentconfig.DefaultOllamaCloudModel {
		t.Fatalf("Ollama Cloud model = %q, want %q", ollamaClient.model, agentconfig.DefaultOllamaCloudModel)
	}
}

func TestNewClientTreatsOllamaCloudBaseURLAsCloud(t *testing.T) {
	client, err := NewClient(ProviderOllama, ProviderConfig{APIKey: "test-key", BaseURL: agentconfig.DefaultOllamaCloudURL})
	if err != nil {
		t.Fatalf("NewClient(Ollama Cloud base URL) error = %v", err)
	}
	if _, ok := client.(*OllamaClient); !ok {
		t.Fatalf("Ollama cloud base URL client type = %T, want *OllamaClient", client)
	}
}

func TestCleanJSONResponseHandlesWhitespaceAndFences(t *testing.T) {
	input := "  ```json\n{\"ok\":true}\n```  "
	if got := cleanJSONResponse(input); got != `{"ok":true}` {
		t.Fatalf("cleanJSONResponse() = %q", got)
	}
}

func TestCleanJSONResponseExtractsFirstCompleteJSONObject(t *testing.T) {
	input := "Here is JSON:\n{\"text\":\"brace } in string\",\"items\":[1,2]}_"
	if got := cleanJSONResponse(input); got != `{"text":"brace } in string","items":[1,2]}` {
		t.Fatalf("cleanJSONResponse() = %q", got)
	}
}
