package llm

import "sync"

// ClientTelemetry is a cumulative snapshot of the provider traffic generated
// by one LLM client. HTTPRequests counts transport attempts (including
// retries), while token counts are accumulated from provider response usage
// fields when the provider supplies them.
type ClientTelemetry struct {
	Provider     Provider `json:"provider"`
	Model        string   `json:"model"`
	HTTPRequests int64    `json:"http_requests"`
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	TotalTokens  int64    `json:"total_tokens"`
}

// TelemetryClient is implemented by provider clients that expose cumulative,
// concurrency-safe request and token accounting.
type TelemetryClient interface {
	Telemetry() ClientTelemetry
}

type telemetryTracker struct {
	mu        sync.RWMutex
	telemetry ClientTelemetry
}

func newTelemetryTracker(provider Provider, model string) *telemetryTracker {
	return &telemetryTracker{telemetry: ClientTelemetry{Provider: provider, Model: model}}
}

func (t *telemetryTracker) recordHTTPRequest() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.telemetry.HTTPRequests++
	t.mu.Unlock()
}

func (t *telemetryTracker) recordUsage(model string, inputTokens, outputTokens, totalTokens int64) {
	if t == nil {
		return
	}
	inputTokens = nonNegativeTokenCount(inputTokens)
	outputTokens = nonNegativeTokenCount(outputTokens)
	totalTokens = nonNegativeTokenCount(totalTokens)
	if totalTokens == 0 && (inputTokens > 0 || outputTokens > 0) {
		totalTokens = inputTokens + outputTokens
	}

	t.mu.Lock()
	if model != "" {
		t.telemetry.Model = model
	}
	t.telemetry.InputTokens += inputTokens
	t.telemetry.OutputTokens += outputTokens
	t.telemetry.TotalTokens += totalTokens
	t.mu.Unlock()
}

func (t *telemetryTracker) snapshot() ClientTelemetry {
	if t == nil {
		return ClientTelemetry{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.telemetry
}

func nonNegativeTokenCount(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// TelemetryFor returns a snapshot when the client supports telemetry. Custom
// clients used by tests or integrations continue to work and return zeroes.
func TelemetryFor(client Client) ClientTelemetry {
	telemetryClient, ok := client.(TelemetryClient)
	if !ok || telemetryClient == nil {
		return ClientTelemetry{}
	}
	return telemetryClient.Telemetry()
}
