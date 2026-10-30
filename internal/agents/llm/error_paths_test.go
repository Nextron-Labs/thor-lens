package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// These tests pin the retry and error paths of the provider exchange that the
// golden requests leave out: transport errors, a retryable status on the last
// attempt, a cancelled wait, and the error replies each provider can send with
// 200 OK.

// recordWaits is a retry policy that records each delay instead of waiting.
func recordWaits(waited *[]time.Duration) httpRetryPolicy {
	return httpRetryPolicy{
		now: time.Now,
		wait: func(_ context.Context, delay time.Duration) error {
			*waited = append(*waited, delay)
			return nil
		},
	}
}

func TestDoLLMJSONRequestRetriesATransportError(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return nil, errors.New("connection reset by peer")
		}
		return testHTTPResponse(http.StatusOK, `{"ok":true}`), nil
	})}

	var waited []time.Duration
	body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil, recordWaits(&waited))
	if err != nil || status != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("doLLMJSONRequest() = %q, %d, %v; want the second attempt's answer", body, status, err)
	}
	if attempts != 2 || len(waited) != 1 || waited[0] != standardRetryDelayBase {
		t.Fatalf("attempts = %d, waits = %v; want 2 attempts and one %s wait", attempts, waited, standardRetryDelayBase)
	}
}

func TestDoLLMJSONRequestReportsTheLastTransportError(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts < 3 {
			return nil, errors.New("connection reset by peer")
		}
		return nil, errors.New("connection refused")
	})}

	var waited []time.Duration
	body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 3, nil, recordWaits(&waited))
	if err == nil || body != nil || status != 0 {
		t.Fatalf("doLLMJSONRequest() = %q, %d, %v; want an error", body, status, err)
	}
	if message := err.Error(); !strings.HasPrefix(message, "failed to send request after 3 attempts: ") || !strings.Contains(message, "connection refused") {
		t.Fatalf("error = %q, want the attempt count and the last transport error", message)
	}
	if attempts != 3 || len(waited) != 2 || waited[0] != standardRetryDelayBase || waited[1] != 2*standardRetryDelayBase {
		t.Fatalf("attempts = %d, waits = %v; want 3 attempts with growing waits", attempts, waited)
	}
}

func TestDoLLMJSONRequestDoesNotRetryATransportErrorAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		cancel()
		return nil, context.Canceled
	})}

	var waited []time.Duration
	_, _, err := doLLMJSONRequestWithRetryPolicy(ctx, client, "http://llm.test", []byte(`{}`), 3, nil, recordWaits(&waited))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("doLLMJSONRequest() error = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "attempts") || attempts != 1 || len(waited) != 0 {
		t.Fatalf("error = %v after %d attempts and waits %v, want one attempt and no retry", err, attempts, waited)
	}
}

// A retryable status on the last attempt is the answer: the caller reports
// the status and an excerpt of the body.
func TestDoLLMJSONRequestReturnsTheLastRetryableResponse(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return testHTTPResponse(http.StatusBadGateway, "bad gateway"), nil
		}
		return testHTTPResponse(http.StatusServiceUnavailable, "overloaded, try later"), nil
	})}

	var waited []time.Duration
	body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil, recordWaits(&waited))
	if err != nil || status != http.StatusServiceUnavailable || string(body) != "overloaded, try later" {
		t.Fatalf("doLLMJSONRequest() = %q, %d, %v; want the last 503 and its body", body, status, err)
	}
	if attempts != 2 || len(waited) != 1 {
		t.Fatalf("attempts = %d, waits = %v; want 2 attempts and 1 wait", attempts, waited)
	}
}

func TestDoLLMJSONRequestStopsWhenTheRetryWaitIsCancelled(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return testHTTPResponse(http.StatusInternalServerError, "try again"), nil
	})}

	body, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 3, nil, httpRetryPolicy{
		now:  time.Now,
		wait: func(context.Context, time.Duration) error { return context.DeadlineExceeded },
	})
	if !errors.Is(err, context.DeadlineExceeded) || body != nil || status != 0 {
		t.Fatalf("doLLMJSONRequest() = %q, %d, %v; want the wait's error", body, status, err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestDoLLMJSONRequestRateLimitWithoutRetryAfterUsesTheFallbackDelay(t *testing.T) {
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return testHTTPResponse(http.StatusTooManyRequests, "rate limited"), nil
		}
		return testHTTPResponse(http.StatusOK, `{"ok":true}`), nil
	})}

	var waited []time.Duration
	if _, status, err := doLLMJSONRequestWithRetryPolicy(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil, recordWaits(&waited)); err != nil || status != http.StatusOK {
		t.Fatalf("doLLMJSONRequest() = %d, %v; want 200", status, err)
	}
	if len(waited) != 1 || waited[0] != rateLimitRetryDelayBase {
		t.Fatalf("waits = %v, want [%s]", waited, rateLimitRetryDelayBase)
	}
}

func TestDoLLMJSONRequestRejectsAnInvalidURLWithoutSending(t *testing.T) {
	sent := false
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		sent = true
		return testHTTPResponse(http.StatusOK, `{}`), nil
	})}

	_, _, err := doLLMJSONRequest(context.Background(), client, "://llm.test", []byte(`{}`), 2, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "failed to create request: ") || sent {
		t.Fatalf("doLLMJSONRequest() error = %v (sent %t), want a request error and nothing sent", err, sent)
	}
}

// providerReplyTest is a provider whose 200 OK answers are given raw.
type providerReplyTest struct {
	name     string
	provider responseTestProvider
	replies  []string
	// wantError is the start of the call's error, or all of it when exact.
	wantError    string
	exact        bool
	wantRequests int64
	// wantModel is the model telemetry reports afterwards; empty keeps the
	// configured one.
	wantModel string
}

func TestProviderErrorRepliesFailTheCall(t *testing.T) {
	providers := map[string]responseTestProvider{}
	for _, provider := range responseTestProviders() {
		providers[provider.name] = provider
	}
	tests := []providerReplyTest{
		{
			name: "openai error object", provider: providers["openai"],
			replies:   []string{`{"model":"resolved-model","error":{"message":"You exceeded your current quota"}}`},
			wantError: "API error: You exceeded your current quota", wantRequests: 1, wantModel: "resolved-model",
		},
		{
			name: "openai choice error", provider: providers["openrouter"],
			replies:   []string{`{"choices":[{"error":{"message":"upstream provider overloaded"},"finish_reason":"error"}]}`},
			wantError: "API choice error: upstream provider overloaded", wantRequests: 1,
		},
		{
			// An empty answer is asked for again, like malformed JSON.
			name: "openai no choices", provider: providers["openai"],
			replies:      []string{`{"choices":[]}`, `{"choices":[]}`},
			wantError:    "failed to obtain structured response after 2 attempts: empty LLM response content: no response choices returned",
			wantRequests: 2,
		},
		{
			name: "anthropic error object", provider: providers["anthropic"],
			replies:   []string{`{"model":"claude-test","type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`},
			wantError: "API error: Overloaded", wantRequests: 1, wantModel: "claude-test",
		},
		{
			name: "ollama error", provider: providers["ollama-native"],
			replies:   []string{`{"error":"model 'llama3' not found, try pulling it first"}`},
			wantError: "API error: model 'llama3' not found, try pulling it first", wantRequests: 1,
		},
		{
			name: "empty body", provider: providers["anthropic"],
			replies: []string{""},
			// No excerpt of a body that has none.
			wantError: "failed to parse response (status 200): unexpected end of JSON input", exact: true, wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests int
			client := newResponseTestClient(t, tt.provider, testRoundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				if requests > len(tt.replies) {
					t.Fatalf("unexpected request %d", requests)
				}
				return testHTTPResponse(http.StatusOK, tt.replies[requests-1]), nil
			}))
			configured := TelemetryFor(client).Model

			plan, err := client.ParseMission(context.Background(), "Find persistence.")
			if plan != nil || err == nil || !strings.HasPrefix(err.Error(), tt.wantError) {
				t.Fatalf("ParseMission() = %+v, %v; want an error starting %q", plan, err, tt.wantError)
			}
			if tt.exact && err.Error() != tt.wantError {
				t.Fatalf("ParseMission() error = %q, want exactly %q", err, tt.wantError)
			}
			telemetry := TelemetryFor(client)
			wantModel := tt.wantModel
			if wantModel == "" {
				wantModel = configured
			}
			if telemetry.HTTPRequests != tt.wantRequests || telemetry.Model != wantModel {
				t.Fatalf("telemetry = %+v, want %d requests and model %q", telemetry, tt.wantRequests, wantModel)
			}
		})
	}
}

// Some OpenAI-compatible servers name the token counts like the Responses
// API: input_tokens and output_tokens instead of prompt and completion
// tokens.
func TestOpenAICompatibleUsageWithInputAndOutputTokens(t *testing.T) {
	provider := responseTestProviders()[0]
	client := newResponseTestClient(t, provider, testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return testHTTPResponse(http.StatusOK, `{"model":"compatible-model","choices":[{"message":{"content":"{\"goals\":[]}"},"finish_reason":"stop"}],`+
			`"usage":{"input_tokens":700,"output_tokens":30}}`), nil
	}))

	if _, err := client.ParseMission(context.Background(), "Find persistence."); err != nil {
		t.Fatalf("ParseMission() error = %v", err)
	}
	telemetry := TelemetryFor(client)
	if telemetry.Model != "compatible-model" || telemetry.InputTokens != 700 || telemetry.OutputTokens != 30 || telemetry.TotalTokens != 730 {
		t.Fatalf("telemetry = %+v, want 700 input, 30 output and 730 total tokens of compatible-model", telemetry)
	}
}
