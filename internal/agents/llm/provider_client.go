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
// response into response. setHeaders adds the provider's authentication. A
// request the provider did not answer usably fails with a *ProviderError.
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
		err = fmt.Errorf("failed to send request: %w", err)
		if ctx.Err() != nil {
			// The run ended the request; the provider did not fail.
			return err
		}
		return &ProviderError{err: err}
	}

	if statusCode != http.StatusOK {
		return &ProviderError{Status: statusCode, Message: providerMessage(respBody, c.apiKey), err: responseStatusError(statusCode, respBody)}
	}

	if err := json.Unmarshal(respBody, response); err != nil {
		return &ProviderError{Status: statusCode, err: responseParseError(statusCode, respBody, err)}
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
	// The mission is the scenario's instruction, so it travels in the system prompt.
	systemPrompt := ParseMissionSystemPrompt + scenarioInstructions(mission, nil)
	userMessage := "Create the investigation plan for the scenario mission in the system prompt."

	var plan MissionPlan
	_, err := c.ChatStructured(ctx, systemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}

// AnalyzeEvent analyzes an event with its surrounding context.
func (c *providerClient) AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error) {
	contextJSON, _ := json.Marshal(context)
	systemPrompt, userMessage := eventPrompt(AnalyzeEventSystemPrompt, "Event to analyze", event, nil, evidenceItem{
		label:   fmt.Sprintf("Surrounding context (%d events)", len(context)),
		encoded: contextJSON,
	})

	var analysis Analysis
	_, err := c.ChatStructured(ctx, systemPrompt, userMessage, &analysis)
	if err != nil {
		return nil, err
	}

	return &analysis, nil
}

// DecideActions determines what actions to take based on analysis.
func (c *providerClient) DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error) {
	analysisJSON, _ := json.MarshalIndent(analysis, "", "  ")
	systemPrompt, userMessage := eventPrompt(DecideActionsSystemPrompt, "Analyzed event", event, goals, evidenceItem{
		label:   "Analysis",
		encoded: analysisJSON,
	})

	var plan ActionPlan
	_, err := c.ChatStructured(ctx, systemPrompt, userMessage, &plan)
	if err != nil {
		return nil, err
	}

	return &plan, nil
}
