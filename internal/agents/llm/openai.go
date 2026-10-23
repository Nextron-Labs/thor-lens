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
	apiKey                  string
	model                   string
	baseURL                 string
	maxTokens               int
	useLegacyMaxTokens      bool
	requestAttempts         int
	structuredOutputRetries int
	httpClient              *http.Client
	telemetry               *telemetryTracker
}

func newOpenAIClient(config ProviderConfig, provider Provider) *OpenAIClient {
	baseURL := config.BaseURL
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}

	maxTokens := config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultOpenAIModel
	}

	return &OpenAIClient{
		apiKey:                  config.APIKey,
		model:                   model,
		baseURL:                 baseURL,
		maxTokens:               maxTokens,
		useLegacyMaxTokens:      config.useLegacyMaxTokens,
		requestAttempts:         configuredRequestAttempts(config.RetryAttempts),
		structuredOutputRetries: configuredStructuredOutputRetries(config.StructuredOutputRetries),
		httpClient: &http.Client{
			Timeout: configuredHTTPTimeout(config.TimeoutSeconds),
		},
		telemetry: newTelemetryTracker(provider, model),
	}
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

// Chat sends a generic chat message and returns the response
func (c *OpenAIClient) Chat(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	messages := []chatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userMessage},
	}

	completion, err := c.doChat(ctx, messages, false, c.maxTokens)
	return completion.Text, err
}

func (c *OpenAIClient) doChat(ctx context.Context, messages []chatMessage, structured bool, maxTokens int) (chatCompletion, error) {
	req := chatRequest{
		Model:    c.model,
		Messages: messages,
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
		return chatCompletion{}, fmt.Errorf("API error (status %d): %s", statusCode, string(respBody))
	}

	var chatResp chatResponse
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return chatCompletion{}, fmt.Errorf("failed to parse response: %w", err)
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

// Telemetry returns cumulative transport attempts and provider-reported usage.
func (c *OpenAIClient) Telemetry() ClientTelemetry {
	return c.telemetry.snapshot()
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

// ChatStructured sends a chat message and parses JSON response into the provided schema
func (c *OpenAIClient) ChatStructured(ctx context.Context, systemPrompt, userMessage string, schema interface{}) (interface{}, error) {
	return chatStructuredWithRetries(
		ctx,
		systemPrompt,
		userMessage,
		schema,
		c.structuredOutputRetries,
		c.maxTokens,
		func(ctx context.Context, structuredSystemPrompt, structuredUserMessage string, maxTokens int) (chatCompletion, error) {
			messages := []chatMessage{
				{Role: "system", Content: structuredSystemPrompt},
				{Role: "user", Content: structuredUserMessage},
			}
			return c.doChat(ctx, messages, true, maxTokens)
		},
	)
}

// cleanJSONResponse removes markdown code blocks from JSON responses
func cleanJSONResponse(s string) string {
	s = strings.TrimSpace(s)
	// Remove ```json and ``` markers
	if strings.HasPrefix(s, "```") {
		if newline := strings.IndexByte(s, '\n'); newline >= 0 {
			s = s[newline+1:]
		}
	}
	if strings.HasSuffix(strings.TrimSpace(s), "```") {
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	s = strings.TrimSpace(s)

	start := strings.IndexAny(s, "{[")
	if start < 0 {
		return s
	}

	var stack []rune
	inString := false
	escaped := false
	for i, r := range s[start:] {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch r {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}

		switch r {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != r {
				return s
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return strings.TrimSpace(s[start : start+i+1])
			}
		}
	}

	return s
}

// ParseMission extracts goals and initial todos from a mission description
func (c *OpenAIClient) ParseMission(ctx context.Context, mission string) (*MissionPlan, error) {
	userMessage := fmt.Sprintf("Mission:\n%s", mission)

	var plan MissionPlan
	_, err := c.ChatStructured(ctx, ParseMissionSystemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}

// AnalyzeEvent analyzes an event with its surrounding context
func (c *OpenAIClient) AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error) {
	// Compact JSON is the encoding the engine measures against the evidence budget.
	eventJSON, _ := json.Marshal(event)
	contextJSON, _ := json.Marshal(context)

	userMessage := fmt.Sprintf("Event to analyze:\n%s\n\nSurrounding context (%d events):\n%s",
		string(eventJSON), len(context), string(contextJSON))

	var analysis Analysis
	_, err := c.ChatStructured(ctx, AnalyzeEventSystemPrompt, userMessage, &analysis)
	if err != nil {
		return nil, err
	}

	return &analysis, nil
}

// DecideActions determines what actions to take based on analysis
func (c *OpenAIClient) DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error) {
	eventJSON, _ := json.Marshal(event)
	analysisJSON, _ := json.MarshalIndent(analysis, "", "  ")
	goalsJSON, _ := json.MarshalIndent(goals, "", "  ")

	userMessage := fmt.Sprintf("Analyzed event:\n%s\n\nAnalysis:\n%s\n\nInvestigation goals:\n%s",
		string(eventJSON), string(analysisJSON), string(goalsJSON))

	var plan ActionPlan
	_, err := c.ChatStructured(ctx, DecideActionsSystemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}
