package llm

import "testing"

func TestNewClientRejectsUnsupportedAndMisconfiguredProviders(t *testing.T) {
	if _, err := NewClient(ProviderOpenAI, ProviderConfig{}); err == nil {
		t.Fatal("NewClient() accepted OpenAI without an API key")
	}
	if _, err := NewClient(ProviderAnthropic, ProviderConfig{}); err == nil {
		t.Fatal("NewClient() silently accepted unsupported Anthropic provider")
	}
	if _, err := NewClient(Provider("unknown"), ProviderConfig{}); err == nil {
		t.Fatal("NewClient() silently accepted unknown provider")
	}
}

func TestNewClientConfiguresOllamaCompatibilityEndpoint(t *testing.T) {
	client, err := NewClient(ProviderOllama, ProviderConfig{BaseURL: "http://localhost:11434", Model: "test"})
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
}

func TestCleanJSONResponseHandlesWhitespaceAndFences(t *testing.T) {
	input := "  ```json\n{\"ok\":true}\n```  "
	if got := cleanJSONResponse(input); got != `{"ok":true}` {
		t.Fatalf("cleanJSONResponse() = %q", got)
	}
}
