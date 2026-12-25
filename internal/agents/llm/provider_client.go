package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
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

// completeFunc sends one request in a provider's wire format. answer is the
// value the answer will be decoded into, nil for text: it asks for the
// provider's JSON mode, where it has one.
type completeFunc func(ctx context.Context, systemPrompt, userMessage string, answer interface{}, maxTokens int) (chatCompletion, error)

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
// Each attempt first passes the context's request gate with the request's
// estimate (its size plus maxOutputTokens), and a refusal is returned as the
// gate's error. A request the provider did not answer usably fails with a
// *ProviderError.
func (c *providerClient) postJSON(ctx context.Context, path string, request, response interface{}, maxOutputTokens int, setHeaders func(*http.Request)) error {
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	estimate := estimateTokens(len(body)) + int64(maxOutputTokens)
	respBody, statusCode, err := doLLMJSONRequest(ctx, c.httpClient, c.baseURL+path, body, c.requestAttempts, func(req *http.Request) error {
		if err := passRequestGate(ctx, estimate); err != nil {
			return err
		}
		c.telemetry.recordHTTPRequest()
		setHeaders(req)
		return nil
	})
	var refused *requestRefusedError
	if errors.As(err, &refused) {
		return refused.err
	}
	if err != nil {
		err = fmt.Errorf("failed to send request: %w", err)
		if ctx.Err() != nil {
			// The run ended the request; the provider did not fail.
			return err
		}
		message := transportMessage(err, c.httpClient.Timeout)
		if message != "" {
			err = fmt.Errorf("%s: %w", message, err)
		}
		return &ProviderError{Message: message, err: err}
	}

	if statusCode != http.StatusOK {
		return &ProviderError{Status: statusCode, Message: providerMessage(respBody, c.apiKey), err: responseStatusError(statusCode, respBody)}
	}

	if err := json.Unmarshal(respBody, response); err != nil {
		return &ProviderError{Status: statusCode, Message: "the answer is not one of this API; check the base URL", err: responseParseError(statusCode, respBody, err)}
	}
	return nil
}

// transportMessage says in one sentence why a request got no answer: the
// model took longer than timeout, or the server cannot be reached. It is empty
// for any other error.
func transportMessage(err error, timeout time.Duration) string {
	// A dial that times out is a timeout too, but no model is slow then.
	var opErr *net.OpError
	var urlErr *url.Error
	if errors.As(err, &urlErr) && errors.As(err, &opErr) && opErr.Op == "dial" {
		return fmt.Sprintf("could not reach %s: %v", urlErr.URL, opErr)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Sprintf("the model did not answer within %s; raise llm.timeout_seconds (Request Timeout) for a slow model", timeout)
	}
	return ""
}

// recordUsage records the tokens the provider reported for one answer. An
// answer that reports none, as some OpenAI-compatible servers send, is
// estimated at four bytes a token: promptBytes, the size of the prompts, as
// input and answerBytes, the size of the answer's text, as output.
func (c *providerClient) recordUsage(model string, inputTokens, outputTokens, totalTokens int64, promptBytes, answerBytes int) {
	if inputTokens <= 0 && outputTokens <= 0 && totalTokens <= 0 {
		inputTokens, outputTokens = estimateTokens(promptBytes), estimateTokens(answerBytes)
	}
	c.telemetry.recordUsage(model, inputTokens, outputTokens, totalTokens)
}

// setBearerToken authenticates a request with the API key, when one is set.
func (c *providerClient) setBearerToken(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
}

// Chat sends a generic chat message and returns the response.
func (c *providerClient) Chat(ctx context.Context, systemPrompt, userMessage string) (string, error) {
	completion, err := c.send(ctx, systemPrompt, userMessage, nil, c.maxTokens)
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
			return c.send(ctx, structuredSystemPrompt, structuredUserMessage, schema, maxTokens)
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
