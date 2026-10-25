package llm

import "net/http"

// providerClient is what the provider clients share: the settings of one
// configured provider, its HTTP client and its telemetry.
type providerClient struct {
	apiKey                  string
	model                   string
	baseURL                 string
	maxTokens               int
	requestAttempts         int
	structuredOutputRetries int
	httpClient              *http.Client
	telemetry               *telemetryTracker
}

// newProviderClient applies the defaults that are the same for every
// provider. baseURL and model are the provider's own, already defaulted.
func newProviderClient(config ProviderConfig, provider Provider, baseURL, model string) providerClient {
	maxTokens := config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	return providerClient{
		apiKey:                  config.APIKey,
		model:                   model,
		baseURL:                 baseURL,
		maxTokens:               maxTokens,
		requestAttempts:         configuredRequestAttempts(config.RetryAttempts),
		structuredOutputRetries: configuredStructuredOutputRetries(config.StructuredOutputRetries),
		httpClient: &http.Client{
			Timeout: configuredHTTPTimeout(config.TimeoutSeconds),
		},
		telemetry: newTelemetryTracker(provider, model),
	}
}
