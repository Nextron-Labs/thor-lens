package llm

import (
	"fmt"
	"strings"
)

// Provider represents an LLM provider type
type Provider string

const (
	ProviderOpenAI    Provider = "openai"
	ProviderAnthropic Provider = "anthropic"
	ProviderOllama    Provider = "ollama"
	ProviderGemini    Provider = "gemini"
)

// NewClient creates an LLM client based on the provider
func NewClient(provider Provider, config ProviderConfig) (Client, error) {
	switch provider {
	case ProviderOpenAI:
		if strings.TrimSpace(config.APIKey) == "" {
			return nil, fmt.Errorf("OpenAI API key is required")
		}
		return NewOpenAIClient(config), nil
	case ProviderOllama:
		baseURL := strings.TrimRight(config.BaseURL, "/")
		if baseURL == "" {
			baseURL = "http://localhost:11434"
		}
		if !strings.HasSuffix(baseURL, "/v1") {
			baseURL += "/v1"
		}
		config.BaseURL = baseURL
		return NewOpenAIClient(config), nil
	case ProviderAnthropic, ProviderGemini:
		return nil, fmt.Errorf("LLM provider %q is not implemented", provider)
	default:
		return nil, fmt.Errorf("unknown LLM provider %q", provider)
	}
}
