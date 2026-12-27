package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// OpenAIClient implements the LLM Client interface using OpenAI API
type OpenAIClient struct {
	providerClient
	useLegacyMaxTokens bool
	// jsonFormats are the ways to ask for a JSON answer, the preferred one
	// first. When the server refuses one, the client goes on with the next
	// for the rest of the run. The last is never dropped.
	jsonFormats []jsonFormat
	jsonFormat  atomic.Int32
}

// jsonFormat is the response_format of a request whose answer is decoded into
// answer.
type jsonFormat func(answer interface{}) *chatResponseFormat

func jsonObjectFormat(interface{}) *chatResponseFormat {
	return &chatResponseFormat{Type: "json_object"}
}

// jsonSchemaFormat asks for the exact shape of the answer. A server that holds
// a local model to json_object takes any JSON value, and a small model that
// may not reason first then answers [1], or an object with other fields.
func jsonSchemaFormat(answer interface{}) *chatResponseFormat {
	return &chatResponseFormat{Type: "json_schema", JSONSchema: &chatJSONSchema{Name: "answer", Schema: answerSchema(answer)}}
}

// noJSONFormat leaves the format to the prompt, which asks for JSON anyway.
func noJSONFormat(interface{}) *chatResponseFormat { return nil }

func newOpenAIClient(config ProviderConfig, provider Provider) *OpenAIClient {
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = agentconfig.DefaultOpenAIBaseURL
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultOpenAIModel
	}

	client := &OpenAIClient{
		providerClient:     newProviderClient(config, provider, baseURL, model),
		useLegacyMaxTokens: config.useLegacyMaxTokens,
		jsonFormats:        []jsonFormat{jsonObjectFormat},
	}
	if provider == ProviderOpenAICompatible || provider == ProviderOllama && ollamaTakesSchema(config) {
		client.jsonFormats = []jsonFormat{jsonSchemaFormat, jsonObjectFormat, noJSONFormat}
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
	Type       string          `json:"type"`
	JSONSchema *chatJSONSchema `json:"json_schema,omitempty"`
}

type chatJSONSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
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

func (c *OpenAIClient) complete(ctx context.Context, systemPrompt, userMessage string, answer interface{}, maxTokens int) (chatCompletion, error) {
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

	var chatResp chatResponse
	for {
		format := c.jsonFormat.Load()
		if answer != nil {
			req.ResponseFormat = c.jsonFormats[format](answer)
		}
		err := c.postJSON(ctx, "/chat/completions", req, &chatResp, maxTokens, c.setBearerToken)
		if err == nil {
			break
		}
		if answer == nil || int(format) == len(c.jsonFormats)-1 || !refusesFormat(err, "response_format") {
			return chatCompletion{}, err
		}
		c.jsonFormat.CompareAndSwap(format, format+1)
	}
	var inputTokens, outputTokens, totalTokens int64
	if chatResp.Usage != nil {
		inputTokens = chatResp.Usage.PromptTokens
		if inputTokens == 0 {
			inputTokens = chatResp.Usage.InputTokens
		}
		outputTokens = chatResp.Usage.CompletionTokens
		if outputTokens == 0 {
			outputTokens = chatResp.Usage.OutputTokens
		}
		totalTokens = chatResp.Usage.TotalTokens
	}
	answerBytes := 0
	if len(chatResp.Choices) > 0 {
		answerBytes = len(chatResp.Choices[0].Message.Content)
	}
	c.recordUsage(chatResp.Model, inputTokens, outputTokens, totalTokens, len(systemPrompt)+len(userMessage), answerBytes)

	if chatResp.Error != nil {
		return chatCompletion{}, fmt.Errorf("API error: %s", chatResp.Error.Message)
	}

	if len(chatResp.Choices) == 0 {
		return chatCompletion{}, notAChatAnswerError("no response choices returned")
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

// refusesFormat reports whether err is a server's refusal of the answer format
// in the named field of the request, or of the schema in it. Ollama answers a
// schema it cannot use with 500.
func refusesFormat(err error, field string) bool {
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) {
		return false
	}
	switch providerErr.Status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusInternalServerError:
		message := strings.ToLower(providerErr.Message)
		return strings.Contains(message, field) || strings.Contains(message, "schema")
	default:
		return false
	}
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
