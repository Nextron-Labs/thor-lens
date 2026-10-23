package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// OllamaClient implements the LLM Client interface using Ollama's native API.
type OllamaClient struct {
	apiKey                  string
	model                   string
	baseURL                 string
	maxTokens               int
	requestAttempts         int
	structuredOutputRetries int
	httpClient              *http.Client
	telemetry               *telemetryTracker
}

// NewOllamaClient creates a new Ollama native API client.
func NewOllamaClient(config ProviderConfig) *OllamaClient {
	baseURL := strings.TrimRight(config.BaseURL, "/")
	if baseURL == "" {
		baseURL = agentconfig.DefaultOllamaCloudURL
	}

	model := config.Model
	if model == "" {
		model = agentconfig.DefaultOllamaCloudModel
	}
	maxTokens := config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	return &OllamaClient{
		apiKey:                  config.APIKey,
		model:                   model,
		baseURL:                 baseURL,
		maxTokens:               maxTokens,
		requestAttempts:         configuredRequestAttempts(config.RetryAttempts),
		structuredOutputRetries: configuredStructuredOutputRetries(config.StructuredOutputRetries),
		httpClient: &http.Client{
			Timeout: configuredHTTPTimeout(config.TimeoutSeconds),
		},
		telemetry: newTelemetryTracker(ProviderOllama, model),
	}
}

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Format   string          `json:"format,omitempty"`
	Options  *ollamaOptions  `json:"options,omitempty"`
}

type ollamaOptions struct {
	NumPredict int `json:"num_predict,omitempty"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatResponse struct {
	Model   string `json:"model,omitempty"`
	Message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	Error           string `json:"error,omitempty"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason,omitempty"`
	PromptEvalCount int64  `json:"prompt_eval_count,omitempty"`
	EvalCount       int64  `json:"eval_count,omitempty"`
}

// Chat sends a generic chat message and returns the response.
func (c *OllamaClient) Chat(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	completion, err := c.doChat(ctx, systemPrompt, userMessage, false, c.maxTokens)
	return completion.Text, err
}

func (c *OllamaClient) doChat(ctx context.Context, systemPrompt, userMessage string, structured bool, maxTokens int) (chatCompletion, error) {
	messages := []ollamaMessage{}
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, ollamaMessage{Role: "system", Content: systemPrompt})
	}
	messages = append(messages, ollamaMessage{Role: "user", Content: userMessage})

	req := ollamaChatRequest{
		Model:    c.model,
		Messages: messages,
		Stream:   false,
		Options:  &ollamaOptions{NumPredict: maxTokens},
	}
	if structured {
		req.Format = "json"
	}

	body, err := json.Marshal(req)
	if err != nil {
		return chatCompletion{}, fmt.Errorf("failed to marshal request: %w", err)
	}

	respBody, statusCode, err := doLLMJSONRequest(ctx, c.httpClient, c.baseURL+"/chat", body, c.requestAttempts, func(req *http.Request) {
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

	var chatResp ollamaChatResponse
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return chatCompletion{}, fmt.Errorf("failed to parse response: %w", err)
	}
	c.telemetry.recordUsage(chatResp.Model, chatResp.PromptEvalCount, chatResp.EvalCount, 0)
	if chatResp.Error != "" {
		return chatCompletion{}, fmt.Errorf("API error: %s", chatResp.Error)
	}
	truncated := chatResp.DoneReason == "length"
	if strings.TrimSpace(chatResp.Message.Content) == "" {
		diagnostic := "no message content returned"
		if chatResp.DoneReason != "" {
			diagnostic += fmt.Sprintf(" (done_reason=%q)", chatResp.DoneReason)
		}
		return chatCompletion{Truncated: truncated}, emptyResponseError(diagnostic)
	}

	return chatCompletion{Text: chatResp.Message.Content, Truncated: truncated}, nil
}

// Telemetry returns cumulative transport attempts and provider-reported usage.
func (c *OllamaClient) Telemetry() ClientTelemetry {
	return c.telemetry.snapshot()
}

// ChatStructured sends a chat message and parses JSON response into the provided schema.
func (c *OllamaClient) ChatStructured(ctx context.Context, systemPrompt, userMessage string, schema interface{}) (interface{}, error) {
	return chatStructuredWithRetries(
		ctx,
		systemPrompt,
		userMessage,
		schema,
		c.structuredOutputRetries,
		c.maxTokens,
		func(ctx context.Context, structuredSystemPrompt, structuredUserMessage string, maxTokens int) (chatCompletion, error) {
			return c.doChat(ctx, structuredSystemPrompt, structuredUserMessage, true, maxTokens)
		},
	)
}

// ParseMission extracts goals and initial todos from a mission description.
func (c *OllamaClient) ParseMission(ctx context.Context, mission string) (*MissionPlan, error) {
	userMessage := fmt.Sprintf("Mission:\n%s", mission)

	var plan MissionPlan
	_, err := c.ChatStructured(ctx, ParseMissionSystemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}

// AnalyzeEvent analyzes an event with its surrounding context.
func (c *OllamaClient) AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error) {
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
func (c *OllamaClient) DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error) {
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
