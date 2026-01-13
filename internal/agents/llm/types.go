package llm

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
		return NewOpenAIClient(config), nil
	// TODO: Add other providers
	// case ProviderAnthropic:
	// 	return NewAnthropicClient(config), nil
	// case ProviderOllama:
	// 	return NewOllamaClient(config), nil
	// case ProviderGemini:
	// 	return NewGeminiClient(config), nil
	default:
		return NewOpenAIClient(config), nil
	}
}
