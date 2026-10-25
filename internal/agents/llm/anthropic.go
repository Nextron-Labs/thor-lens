package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

const anthropicAPIVersion = "2023-06-01"

// AnthropicClient implements the LLM Client interface using Anthropic's Messages API.
type AnthropicClient struct {
	providerClient
}

// NewAnthropicClient creates a new Anthropic client.
func NewAnthropicClient(config ProviderConfig) *AnthropicClient {
	baseURL := strings.TrimRight(config.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultAnthropicModel
	}

	client := &AnthropicClient{
		providerClient: newProviderClient(config, ProviderAnthropic, baseURL, model),
	}
	client.send = client.complete
	return client
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResponse struct {
	Model   string `json:"model,omitempty"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason,omitempty"`
	Error      *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Usage *struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	} `json:"usage,omitempty"`
}

// complete ignores structured: the Messages API has no JSON mode, so the
// system prompt alone asks for JSON.
func (c *AnthropicClient) complete(ctx context.Context, systemPrompt, userMessage string, _ bool, maxTokens int) (chatCompletion, error) {
	req := anthropicRequest{
		Model:     c.model,
		MaxTokens: maxTokens,
		System:    systemPrompt,
		Messages: []anthropicMessage{
			{Role: "user", Content: userMessage},
		},
	}

	body, err := json.Marshal(req)
	if err != nil {
		return chatCompletion{}, fmt.Errorf("failed to marshal request: %w", err)
	}

	respBody, statusCode, err := doLLMJSONRequest(ctx, c.httpClient, c.baseURL+"/v1/messages", body, c.requestAttempts, func(req *http.Request) {
		c.telemetry.recordHTTPRequest()
		req.Header.Set("x-api-key", c.apiKey)
		req.Header.Set("anthropic-version", anthropicAPIVersion)
	})
	if err != nil {
		return chatCompletion{}, fmt.Errorf("failed to send request: %w", err)
	}

	if statusCode != http.StatusOK {
		return chatCompletion{}, responseStatusError(statusCode, respBody)
	}

	var anthropicResp anthropicResponse
	if err := json.Unmarshal(respBody, &anthropicResp); err != nil {
		return chatCompletion{}, responseParseError(statusCode, respBody, err)
	}
	if anthropicResp.Usage != nil {
		inputTokens := anthropicResp.Usage.InputTokens +
			anthropicResp.Usage.CacheCreationInputTokens +
			anthropicResp.Usage.CacheReadInputTokens
		anthropicRespUsage := anthropicResp.Usage
		c.telemetry.recordUsage(anthropicResp.Model, inputTokens, anthropicRespUsage.OutputTokens, 0)
	} else if anthropicResp.Model != "" {
		c.telemetry.recordUsage(anthropicResp.Model, 0, 0, 0)
	}

	if anthropicResp.Error != nil {
		return chatCompletion{}, fmt.Errorf("API error: %s", anthropicResp.Error.Message)
	}

	var textParts []string
	for _, part := range anthropicResp.Content {
		if part.Type == "text" && part.Text != "" {
			textParts = append(textParts, part.Text)
		}
	}
	truncated := anthropicResp.StopReason == "max_tokens"
	if len(textParts) == 0 {
		diagnostic := "no text content returned"
		if anthropicResp.StopReason != "" {
			diagnostic += fmt.Sprintf(" (stop_reason=%q)", anthropicResp.StopReason)
		}
		return chatCompletion{Truncated: truncated}, emptyResponseError(diagnostic)
	}

	return chatCompletion{Text: strings.Join(textParts, "\n"), Truncated: truncated}, nil
}
