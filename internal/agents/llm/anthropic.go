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
	apiKey                  string
	model                   string
	baseURL                 string
	maxTokens               int
	requestAttempts         int
	structuredOutputRetries int
	httpClient              *http.Client
	telemetry               *telemetryTracker
}

// NewAnthropicClient creates a new Anthropic client.
func NewAnthropicClient(config ProviderConfig) *AnthropicClient {
	baseURL := strings.TrimRight(config.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}

	maxTokens := config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultAnthropicModel
	}

	return &AnthropicClient{
		apiKey:                  config.APIKey,
		model:                   model,
		baseURL:                 baseURL,
		maxTokens:               maxTokens,
		requestAttempts:         configuredRequestAttempts(config.RetryAttempts),
		structuredOutputRetries: configuredStructuredOutputRetries(config.StructuredOutputRetries),
		httpClient: &http.Client{
			Timeout: configuredHTTPTimeout(config.TimeoutSeconds),
		},
		telemetry: newTelemetryTracker(ProviderAnthropic, model),
	}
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

// Chat sends a generic chat message and returns the response.
func (c *AnthropicClient) Chat(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	completion, err := c.complete(ctx, systemPrompt, userMessage, c.maxTokens)
	return completion.Text, err
}

func (c *AnthropicClient) complete(ctx context.Context, systemPrompt, userMessage string, maxTokens int) (chatCompletion, error) {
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
		return chatCompletion{}, fmt.Errorf("API error (status %d): %s", statusCode, string(respBody))
	}

	var anthropicResp anthropicResponse
	if err := json.Unmarshal(respBody, &anthropicResp); err != nil {
		return chatCompletion{}, fmt.Errorf("failed to parse response: %w", err)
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

// Telemetry returns cumulative transport attempts and provider-reported usage.
func (c *AnthropicClient) Telemetry() ClientTelemetry {
	return c.telemetry.snapshot()
}

// ChatStructured sends a chat message and parses JSON response into the provided schema.
func (c *AnthropicClient) ChatStructured(ctx context.Context, systemPrompt, userMessage string, schema interface{}) (interface{}, error) {
	return chatStructuredWithRetries(
		ctx,
		systemPrompt,
		userMessage,
		schema,
		c.structuredOutputRetries,
		c.maxTokens,
		c.complete,
	)
}

// ParseMission extracts goals and initial todos from a mission description.
func (c *AnthropicClient) ParseMission(ctx context.Context, mission string) (*MissionPlan, error) {
	userMessage := fmt.Sprintf("Mission:\n%s", mission)

	var plan MissionPlan
	_, err := c.ChatStructured(ctx, ParseMissionSystemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}

// AnalyzeEvent analyzes an event with its surrounding context.
func (c *AnthropicClient) AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error) {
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

// DecideActions determines what actions to take based on analysis.
func (c *AnthropicClient) DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error) {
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
