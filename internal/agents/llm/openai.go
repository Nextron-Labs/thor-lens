package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// OpenAIClient implements the LLM Client interface using OpenAI API
type OpenAIClient struct {
	providerClient
	useLegacyMaxTokens bool
}

func newOpenAIClient(config ProviderConfig, provider Provider) *OpenAIClient {
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultOpenAIModel
	}

	client := &OpenAIClient{
		providerClient:     newProviderClient(config, provider, baseURL, model),
		useLegacyMaxTokens: config.useLegacyMaxTokens,
	}
	client.send = client.complete
	return client
}

// chatRequest represents an OpenAI chat completion request
// Only includes universally supported parameters for compatibility with all models
type chatRequest struct {
	Model               string              `json:"model"`
	Messages            []chatMessage       `json:"messages"`
	MaxCompletionTokens int                 `json:"max_completion_tokens,omitempty"`
	MaxTokens           int                 `json:"max_tokens,omitempty"`
	ResponseFormat      *chatResponseFormat `json:"response_format,omitempty"`
}

type chatResponseFormat struct {
	Type string `json:"type"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Model   string `json:"model,omitempty"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason       string          `json:"finish_reason"`
		NativeFinishReason json.RawMessage `json:"native_finish_reason,omitempty"`
		Error              *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
		InputTokens      int64 `json:"input_tokens"`
		OutputTokens     int64 `json:"output_tokens"`
	} `json:"usage,omitempty"`
}

func (c *OpenAIClient) complete(ctx context.Context, systemPrompt, userMessage string, structured bool, maxTokens int) (chatCompletion, error) {
	req := chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userMessage},
		},
	}
	if c.useLegacyMaxTokens {
		req.MaxTokens = maxTokens
	} else {
		req.MaxCompletionTokens = maxTokens
	}
	if structured {
		req.ResponseFormat = &chatResponseFormat{Type: "json_object"}
	}

	body, err := json.Marshal(req)
	if err != nil {
		return chatCompletion{}, fmt.Errorf("failed to marshal request: %w", err)
	}

	respBody, statusCode, err := doLLMJSONRequest(ctx, c.httpClient, c.baseURL+"/chat/completions", body, c.requestAttempts, func(req *http.Request) {
		c.telemetry.recordHTTPRequest()
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
	})
	if err != nil {
		return chatCompletion{}, fmt.Errorf("failed to send request: %w", err)
	}

	if statusCode != http.StatusOK {
		return chatCompletion{}, responseStatusError(statusCode, respBody)
	}

	var chatResp chatResponse
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return chatCompletion{}, responseParseError(statusCode, respBody, err)
	}
	if chatResp.Usage != nil {
		inputTokens := chatResp.Usage.PromptTokens
		if inputTokens == 0 {
			inputTokens = chatResp.Usage.InputTokens
		}
		outputTokens := chatResp.Usage.CompletionTokens
		if outputTokens == 0 {
			outputTokens = chatResp.Usage.OutputTokens
		}
		c.telemetry.recordUsage(chatResp.Model, inputTokens, outputTokens, chatResp.Usage.TotalTokens)
	} else if chatResp.Model != "" {
		c.telemetry.recordUsage(chatResp.Model, 0, 0, 0)
	}

	if chatResp.Error != nil {
		return chatCompletion{}, fmt.Errorf("API error: %s", chatResp.Error.Message)
	}

	if len(chatResp.Choices) == 0 {
		return chatCompletion{}, emptyResponseError("no response choices returned")
	}

	choice := chatResp.Choices[0]
	if choice.Error != nil {
		return chatCompletion{}, fmt.Errorf("API choice error: %s", choice.Error.Message)
	}
	truncated := choice.FinishReason == "length"
	if strings.TrimSpace(choice.Message.Content) == "" {
		return chatCompletion{Truncated: truncated}, emptyResponseError(openAIEmptyChoiceDiagnostic(choice.FinishReason, choice.NativeFinishReason))
	}

	return chatCompletion{Text: choice.Message.Content, Truncated: truncated}, nil
}

func openAIEmptyChoiceDiagnostic(finishReason string, nativeFinishReason json.RawMessage) string {
	details := []string{"first response choice contained no message content"}
	if finishReason != "" {
		details = append(details, fmt.Sprintf("finish_reason=%q", finishReason))
	}
	if native := strings.TrimSpace(string(nativeFinishReason)); native != "" && native != "null" {
		if unquoted, err := strconv.Unquote(native); err == nil {
			native = unquoted
		}
		details = append(details, fmt.Sprintf("native_finish_reason=%q", native))
	}
	return strings.Join(details, ", ")
}
