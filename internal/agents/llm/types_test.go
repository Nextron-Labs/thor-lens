package llm

import (
	"encoding/json"
	"strconv"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestAnalysisUsesVerdictJSONAndAcceptsLegacyDisposition(t *testing.T) {
	for name, payload := range map[string]string{
		"verdict":            `{"summary":"reviewed","severity":"info","verdict":"benign","confidence":0.9}`,
		"legacy disposition": `{"summary":"reviewed","severity":"info","disposition":"benign","confidence":0.9}`,
	} {
		t.Run(name, func(t *testing.T) {
			var analysis Analysis
			if err := json.Unmarshal([]byte(payload), &analysis); err != nil {
				t.Fatal(err)
			}
			if analysis.Disposition != "benign" {
				t.Fatalf("verdict = %q, want benign", analysis.Disposition)
			}
			encoded, err := json.Marshal(&analysis)
			if err != nil {
				t.Fatal(err)
			}
			var object map[string]any
			if err := json.Unmarshal(encoded, &object); err != nil {
				t.Fatal(err)
			}
			if object["verdict"] != "benign" {
				t.Fatalf("marshaled analysis = %s, want verdict", encoded)
			}
			if _, legacy := object["disposition"]; legacy {
				t.Fatalf("marshaled analysis retained legacy disposition: %s", encoded)
			}
		})
	}
}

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

func TestNewClientConfiguresLocalOllamaEndpoint(t *testing.T) {
	tests := []struct {
		baseURL     string
		wantBaseURL string
		wantNative  bool
	}{
		{baseURL: "", wantBaseURL: agentconfig.DefaultOllamaBaseURL + "/api", wantNative: true},
		{baseURL: "http://localhost:11434", wantBaseURL: "http://localhost:11434/api", wantNative: true},
		{baseURL: "http://localhost:11434/", wantBaseURL: "http://localhost:11434/api", wantNative: true},
		{baseURL: "http://localhost:11434/api", wantBaseURL: "http://localhost:11434/api", wantNative: true},
		// A base URL that names /v1 keeps the OpenAI-compatible API, for a
		// proxy that speaks only that protocol.
		{baseURL: "http://proxy.test/v1", wantBaseURL: "http://proxy.test/v1"},
		{baseURL: "http://proxy.test/v1/", wantBaseURL: "http://proxy.test/v1"},
	}
	for _, tt := range tests {
		t.Run("base URL "+strconv.Quote(tt.baseURL), func(t *testing.T) {
			client, err := NewClient(ProviderOllama, ProviderConfig{BaseURL: tt.baseURL})
			if err != nil {
				t.Fatalf("NewClient(Ollama) error = %v", err)
			}
			var baseURL, model string
			switch typed := client.(type) {
			case *OllamaClient:
				if !tt.wantNative {
					t.Fatalf("Ollama client type = %T, want the OpenAI-compatible client", client)
				}
				baseURL, model = typed.baseURL, typed.model
			case *OpenAIClient:
				if tt.wantNative {
					t.Fatalf("Ollama client type = %T, want the native *OllamaClient", client)
				}
				baseURL, model = typed.baseURL, typed.model
			default:
				t.Fatalf("Ollama client type = %T", client)
			}
			if baseURL != tt.wantBaseURL {
				t.Fatalf("Ollama base URL = %q, want %q", baseURL, tt.wantBaseURL)
			}
			if model != agentconfig.DefaultOllamaModel {
				t.Fatalf("Ollama model = %q, want %q", model, agentconfig.DefaultOllamaModel)
			}
		})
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

func TestDecodeStructuredResponseHandlesWhitespaceAndFences(t *testing.T) {
	input := "  ```json\n{\"ok\":true}\n```  "
	var got struct {
		OK bool `json:"ok"`
	}
	if err := decodeStructuredResponse(input, &got); err != nil || !got.OK {
		t.Fatalf("decodeStructuredResponse() = %#v, %v", got, err)
	}
}

func TestDecodeStructuredResponseExtractsFirstCompleteJSONObject(t *testing.T) {
	input := "Here is JSON:\n{\"text\":\"brace } in string\",\"items\":[1,2]}_"
	var got struct {
		Text  string `json:"text"`
		Items []int  `json:"items"`
	}
	if err := decodeStructuredResponse(input, &got); err != nil || got.Text != "brace } in string" || len(got.Items) != 2 {
		t.Fatalf("decodeStructuredResponse() = %#v, %v", got, err)
	}
}
