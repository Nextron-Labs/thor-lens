package llm

import (
	"context"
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
	baseURL := anthropicBaseURL(config.BaseURL)
	if baseURL == "" {
		baseURL = agentconfig.DefaultAnthropicBaseURL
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

// anthropicBaseURL removes the version, or the whole path of the Messages
// API, from the end of a base URL: complete adds /v1/messages itself, while
// the base URLs of the OpenAI protocol end in /v1.
func anthropicBaseURL(raw string) string {
	baseURL := strings.TrimRight(strings.TrimSpace(raw), "/")
	baseURL = strings.TrimSuffix(baseURL, "/messages")
	return strings.TrimRight(strings.TrimSuffix(baseURL, "/v1"), "/")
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

// complete ignores answer: the Messages API has no JSON mode, so the
// system prompt alone asks for JSON.
func (c *AnthropicClient) complete(ctx context.Context, systemPrompt, userMessage string, _ interface{}, maxTokens int) (chatCompletion, error) {
	req := anthropicRequest{
		Model:     c.model,
		MaxTokens: maxTokens,
		System:    systemPrompt,
		Messages: []anthropicMessage{
			{Role: "user", Content: userMessage},
		},
	}

	var anthropicResp anthropicResponse
	if err := c.postJSON(ctx, "/v1/messages", req, &anthropicResp, maxTokens, func(req *http.Request) {
		req.Header.Set("x-api-key", c.apiKey)
		req.Header.Set("anthropic-version", anthropicAPIVersion)
	}); err != nil {
		return chatCompletion{}, err
	}
	var inputTokens, outputTokens int64
	if anthropicResp.Usage != nil {
		inputTokens = anthropicResp.Usage.InputTokens +
			anthropicResp.Usage.CacheCreationInputTokens +
			anthropicResp.Usage.CacheReadInputTokens
		outputTokens = anthropicResp.Usage.OutputTokens
	}
	answerBytes := 0
	for _, part := range anthropicResp.Content {
		answerBytes += len(part.Text)
	}
	c.recordUsage(anthropicResp.Model, inputTokens, outputTokens, 0, len(systemPrompt)+len(userMessage), answerBytes)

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
		if anthropicResp.StopReason == "" && len(anthropicResp.Content) == 0 {
			return chatCompletion{}, notAChatAnswerError("no text content returned")
		}
		diagnostic := "no text content returned"
		if anthropicResp.StopReason != "" {
			diagnostic += fmt.Sprintf(" (stop_reason=%q)", anthropicResp.StopReason)
		}
		return chatCompletion{Truncated: truncated}, emptyResponseError(diagnostic)
	}

	return chatCompletion{Text: strings.Join(textParts, "\n"), Truncated: truncated}, nil
}
