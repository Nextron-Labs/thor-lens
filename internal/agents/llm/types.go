package llm

import (
	"fmt"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// Provider represents an LLM provider type
type Provider string

const (
	ProviderOpenAI     Provider = "openai"
	ProviderAnthropic  Provider = "anthropic"
	ProviderOpenRouter Provider = "openrouter"
	ProviderOllama     Provider = "ollama"
	ProviderGemini     Provider = "gemini"
)

// NewClient creates an LLM client based on the provider
func NewClient(provider Provider, config ProviderConfig) (Client, error) {
	switch provider {
	case ProviderOpenAI:
		if strings.TrimSpace(config.APIKey) == "" {
			return nil, fmt.Errorf("OpenAI API key is required")
		}
		return newOpenAIClient(config, ProviderOpenAI), nil
	case ProviderAnthropic:
		if strings.TrimSpace(config.APIKey) == "" {
			return nil, fmt.Errorf("Anthropic API key is required")
		}
		return NewAnthropicClient(config), nil
	case ProviderOpenRouter:
		if strings.TrimSpace(config.APIKey) == "" {
			return nil, fmt.Errorf("OpenRouter API key is required")
		}
		config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
		if config.BaseURL == "" {
			config.BaseURL = "https://openrouter.ai/api/v1"
		}
		if strings.TrimSpace(config.Model) == "" {
			config.Model = agentconfig.DefaultOpenRouterModel
		}
		return newOpenAIClient(config, ProviderOpenRouter), nil
	case ProviderOllama:
		baseURL := strings.TrimRight(config.BaseURL, "/")
		if isOllamaCloudConfig(config, baseURL) {
			if strings.TrimSpace(config.APIKey) == "" {
				return nil, fmt.Errorf("Ollama Cloud API key is required")
			}
			if baseURL == "" || baseURL == agentconfig.DefaultOllamaBaseURL {
				baseURL = agentconfig.DefaultOllamaCloudURL
			}
			config.BaseURL = baseURL
			if strings.TrimSpace(config.Model) == "" || strings.TrimSpace(config.Model) == agentconfig.DefaultOllamaModel {
				config.Model = agentconfig.DefaultOllamaCloudModel
			}
			return NewOllamaClient(config), nil
		}
		if baseURL == "" {
			baseURL = agentconfig.DefaultOllamaBaseURL
		}
		if strings.TrimSpace(config.Model) == "" {
			config.Model = agentconfig.DefaultOllamaModel
		}
		if strings.HasSuffix(baseURL, "/v1") {
			// A base URL that names /v1 selects the OpenAI-compatible API,
			// for a proxy that speaks only that protocol. That API cannot
			// set num_ctx, so the server's default context window applies.
			config.BaseURL = baseURL
			config.useLegacyMaxTokens = true
			return newOpenAIClient(config, ProviderOllama), nil
		}
		if !strings.HasSuffix(baseURL, "/api") {
			baseURL += "/api"
		}
		config.BaseURL = baseURL
		return newLocalOllama(config), nil
	case ProviderGemini:
		return nil, fmt.Errorf("LLM provider %q is not implemented", provider)
	default:
		return nil, fmt.Errorf("unknown LLM provider %q", provider)
	}
}

func isOllamaCloudConfig(config ProviderConfig, baseURL string) bool {
	if config.Cloud {
		return true
	}
	baseURL = strings.TrimRight(strings.ToLower(strings.TrimSpace(baseURL)), "/")
	return baseURL == "https://ollama.com" || baseURL == strings.ToLower(agentconfig.DefaultOllamaCloudURL)
}
