package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// providerClient is what the provider clients share: the settings of one
// configured provider, its HTTP client and its telemetry, and the Client
// methods, which build the prompts and send them with send.
type providerClient struct {
	apiKey                  string
	model                   string
	baseURL                 string
	maxTokens               int
	requestAttempts         int
	structuredOutputRetries int
	httpClient              *http.Client
	telemetry               *telemetryTracker
	// send is the provider's complete method.
	send completeFunc
}

// completeFunc sends one request in a provider's wire format. structured
// asks for the provider's JSON mode, where it has one.
type completeFunc func(ctx context.Context, systemPrompt, userMessage string, structured bool, maxTokens int) (chatCompletion, error)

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

// postJSON sends request to path under the base URL and decodes a 200 OK
// response into response. setHeaders adds the provider's authentication.
func (c *providerClient) postJSON(ctx context.Context, path string, request, response interface{}, setHeaders func(*http.Request)) error {
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	respBody, statusCode, err := doLLMJSONRequest(ctx, c.httpClient, c.baseURL+path, body, c.requestAttempts, func(req *http.Request) {
		c.telemetry.recordHTTPRequest()
		setHeaders(req)
	})
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}

	if statusCode != http.StatusOK {
		return responseStatusError(statusCode, respBody)
	}

	if err := json.Unmarshal(respBody, response); err != nil {
		return responseParseError(statusCode, respBody, err)
	}
	return nil
}

// setBearerToken authenticates a request with the API key, when one is set.
func (c *providerClient) setBearerToken(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
}

// Chat sends a generic chat message and returns the response.
func (c *providerClient) Chat(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	completion, err := c.send(ctx, systemPrompt, userMessage, false, c.maxTokens)
	return completion.Text, err
}

// Telemetry returns cumulative transport attempts and provider-reported usage.
func (c *providerClient) Telemetry() ClientTelemetry {
	return c.telemetry.snapshot()
}

// ChatStructured sends a chat message and parses JSON response into the provided schema.
func (c *providerClient) ChatStructured(ctx context.Context, systemPrompt, userMessage string, schema interface{}) (interface{}, error) {
	return chatStructuredWithRetries(
		ctx,
		systemPrompt,
		userMessage,
		schema,
		c.structuredOutputRetries,
		c.maxTokens,
		func(ctx context.Context, structuredSystemPrompt, structuredUserMessage string, maxTokens int) (chatCompletion, error) {
			return c.send(ctx, structuredSystemPrompt, structuredUserMessage, true, maxTokens)
		},
	)
}

// ParseMission extracts goals and initial todos from a mission description.
func (c *providerClient) ParseMission(ctx context.Context, mission string) (*MissionPlan, error) {
	userMessage := fmt.Sprintf("Mission:\n%s", mission)

	var plan MissionPlan
	_, err := c.ChatStructured(ctx, ParseMissionSystemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}

// AnalyzeEvent analyzes an event with its surrounding context.
func (c *providerClient) AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error) {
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
func (c *providerClient) DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error) {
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
