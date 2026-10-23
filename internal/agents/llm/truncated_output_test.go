package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// truncationTestProvider drives one provider client through a stubbed
// transport, so the structured-output retries can be compared across the wire
// formats without a real provider.
type truncationTestProvider struct {
	name      string
	newClient func(t *testing.T, maxTokens, structuredRetries int) (Client, *http.Client)
	// decode returns the output-token limit and the last user message of a request.
	decode func(t *testing.T, req *http.Request) (int, string)
	// answer returns a successful response body with the given text. cutOff
	// marks an answer that stopped at the output-token limit.
	answer func(text string, cutOff bool) string
}

type truncationTestResponse struct {
	status int
	body   string
}

type truncationTestRequest struct {
	maxTokens   int
	userMessage string
}

// truncatedJSON is a structured answer cut off in the middle of a string.
const truncatedJSON = `{"ok":true,"summary":"The process tree shows a scheduled task that launches`

// outputLimitMarker identifies the retry instruction sent after an answer was
// cut off at the output-token limit.
const outputLimitMarker = "output-token limit"

func truncationTestProviders() []truncationTestProvider {
	openAIAnswer := func(text string, cutOff bool) string {
		reason := "stop"
		if cutOff {
			reason = "length"
		}
		return mustTruncationJSON(map[string]interface{}{
			"choices": []interface{}{map[string]interface{}{
				"message":       map[string]interface{}{"content": text},
				"finish_reason": reason,
			}},
		})
	}
	decodeOpenAI := func(legacy bool) func(*testing.T, *http.Request) (int, string) {
		return func(t *testing.T, req *http.Request) (int, string) {
			var payload chatRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			limit := payload.MaxCompletionTokens
			if legacy {
				limit = payload.MaxTokens
			}
			return limit, payload.Messages[len(payload.Messages)-1].Content
		}
	}

	return []truncationTestProvider{
		{
			name: "openai",
			newClient: func(_ *testing.T, maxTokens, structuredRetries int) (Client, *http.Client) {
				client := newOpenAIClient(ProviderConfig{
					BaseURL:                 "http://llm.test/v1",
					MaxTokens:               maxTokens,
					RetryAttempts:           1,
					StructuredOutputRetries: structuredRetries,
				}, ProviderOpenAI)
				return client, client.httpClient
			},
			decode: decodeOpenAI(false),
			answer: openAIAnswer,
		},
		{
			name: "ollama-openai-compatible",
			newClient: func(t *testing.T, maxTokens, structuredRetries int) (Client, *http.Client) {
				rawClient, err := NewClient(ProviderOllama, ProviderConfig{
					BaseURL:                 "http://ollama.test/v1",
					MaxTokens:               maxTokens,
					RetryAttempts:           1,
					StructuredOutputRetries: structuredRetries,
				})
				if err != nil {
					t.Fatalf("NewClient(Ollama) error = %v", err)
				}
				client := rawClient.(*OpenAIClient)
				return client, client.httpClient
			},
			decode: decodeOpenAI(true),
			answer: openAIAnswer,
		},
		{
			name: "anthropic",
			newClient: func(_ *testing.T, maxTokens, structuredRetries int) (Client, *http.Client) {
				client := NewAnthropicClient(ProviderConfig{
					BaseURL:                 "http://llm.test",
					MaxTokens:               maxTokens,
					RetryAttempts:           1,
					StructuredOutputRetries: structuredRetries,
				})
				return client, client.httpClient
			},
			decode: func(t *testing.T, req *http.Request) (int, string) {
				var payload anthropicRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				return payload.MaxTokens, payload.Messages[len(payload.Messages)-1].Content
			},
			answer: func(text string, cutOff bool) string {
				reason := "end_turn"
				if cutOff {
					reason = "max_tokens"
				}
				content := []interface{}{}
				if text != "" {
					content = append(content, map[string]interface{}{"type": "text", "text": text})
				}
				return mustTruncationJSON(map[string]interface{}{"content": content, "stop_reason": reason})
			},
		},
		{
			name: "ollama-native",
			newClient: func(_ *testing.T, maxTokens, structuredRetries int) (Client, *http.Client) {
				client := NewOllamaClient(ProviderConfig{
					BaseURL:                 "http://ollama.test/api",
					MaxTokens:               maxTokens,
					RetryAttempts:           1,
					StructuredOutputRetries: structuredRetries,
				})
				return client, client.httpClient
			},
			decode: func(t *testing.T, req *http.Request) (int, string) {
				var payload ollamaChatRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				limit := 0
				if payload.Options != nil {
					limit = payload.Options.NumPredict
				}
				return limit, payload.Messages[len(payload.Messages)-1].Content
			},
			answer: func(text string, cutOff bool) string {
				reason := "stop"
				if cutOff {
					reason = "length"
				}
				return mustTruncationJSON(map[string]interface{}{
					"message":     map[string]interface{}{"role": "assistant", "content": text},
					"done":        true,
					"done_reason": reason,
				})
			},
		},
	}
}

func mustTruncationJSON(value interface{}) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// runTruncationExchange sends one structured request and answers the
// provider's HTTP requests in order with responses.
func runTruncationExchange(
	t *testing.T,
	provider truncationTestProvider,
	maxTokens int,
	structuredRetries int,
	responses []truncationTestResponse,
) ([]truncationTestRequest, bool, error) {
	t.Helper()
	client, httpClient := provider.newClient(t, maxTokens, structuredRetries)
	var requests []truncationTestRequest
	httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		limit, userMessage := provider.decode(t, req)
		requests = append(requests, truncationTestRequest{maxTokens: limit, userMessage: userMessage})
		if len(requests) > len(responses) {
			t.Fatalf("unexpected request %d with output-token limit %d", len(requests), limit)
		}
		response := responses[len(requests)-1]
		return testHTTPResponse(response.status, response.body), nil
	})

	var result struct {
		OK bool `json:"ok"`
	}
	_, err := client.ChatStructured(context.Background(), "system", "user", &result)
	return requests, result.OK, err
}

func TestStructuredOutputCutOffAtTokenLimitIsRetriedWithDoubledLimit(t *testing.T) {
	answers := []struct {
		name string
		text string
	}{
		{name: "partial JSON", text: truncatedJSON},
		// Reasoning models count hidden reasoning against the same limit and
		// can stop at it before writing any answer.
		{name: "empty answer", text: ""},
	}
	for _, provider := range truncationTestProviders() {
		for _, answer := range answers {
			t.Run(provider.name+"/"+answer.name, func(t *testing.T) {
				requests, ok, err := runTruncationExchange(t, provider, 1000, 1, []truncationTestResponse{
					{status: http.StatusOK, body: provider.answer(answer.text, true)},
					{status: http.StatusOK, body: provider.answer(`{"ok":true}`, false)},
				})
				if err != nil {
					t.Fatalf("ChatStructured() error = %v", err)
				}
				if !ok {
					t.Fatal("ChatStructured() did not decode the answer to the retry")
				}
				if len(requests) != 2 {
					t.Fatalf("requests = %d, want 2", len(requests))
				}
				if requests[0].maxTokens != 1000 || requests[1].maxTokens != 2000 {
					t.Fatalf("output-token limits = %d, %d; want 1000, then 2000 for the retry", requests[0].maxTokens, requests[1].maxTokens)
				}
				if got := requests[1].userMessage; !strings.Contains(got, outputLimitMarker) || !strings.Contains(got, "brief") {
					t.Fatalf("retry does not explain the output-token limit or ask for a brief answer: %q", got)
				}
			})
		}
	}
}

func TestStructuredOutputRetryLimitStopsAtConfigMaximum(t *testing.T) {
	provider := truncationTestProviders()[0]
	maxTokens := agentconfig.MaxLLMOutputTokens - 1000
	requests, ok, err := runTruncationExchange(t, provider, maxTokens, 1, []truncationTestResponse{
		{status: http.StatusOK, body: provider.answer(truncatedJSON, true)},
		{status: http.StatusOK, body: provider.answer(`{"ok":true}`, false)},
	})
	if err != nil || !ok {
		t.Fatalf("ChatStructured() = ok %v, error %v; want the retry's answer", ok, err)
	}
	if len(requests) != 2 || requests[1].maxTokens != agentconfig.MaxLLMOutputTokens {
		t.Fatalf("requests = %#v; want a retry limited to %d tokens", requests, agentconfig.MaxLLMOutputTokens)
	}
}

func TestStructuredOutputCutOffAgainAfterRetryNamesMaxOutputTokens(t *testing.T) {
	for _, provider := range truncationTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			// Spare corrective retries must not be spent on identical requests.
			requests, _, err := runTruncationExchange(t, provider, 1000, 3, []truncationTestResponse{
				{status: http.StatusOK, body: provider.answer(truncatedJSON, true)},
				{status: http.StatusOK, body: provider.answer(truncatedJSON, true)},
			})
			if err == nil {
				t.Fatal("ChatStructured() accepted an answer cut off at the output-token limit")
			}
			if len(requests) != 2 {
				t.Fatalf("requests = %d, want the first request and one retry with a larger limit", len(requests))
			}
			if requests[1].maxTokens != 2000 {
				t.Fatalf("retry output-token limit = %d, want 2000", requests[1].maxTokens)
			}
			for _, want := range []string{"llm.max_output_tokens=1000", "2000", "raise llm.max_output_tokens"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error does not contain %q: %v", want, err)
				}
			}
		})
	}
}

func TestStructuredOutputCutOffAtConfigMaximumFailsWithoutRetry(t *testing.T) {
	for _, provider := range truncationTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			requests, _, err := runTruncationExchange(t, provider, agentconfig.MaxLLMOutputTokens, 1, []truncationTestResponse{
				{status: http.StatusOK, body: provider.answer(truncatedJSON, true)},
			})
			if err == nil {
				t.Fatal("ChatStructured() accepted an answer cut off at the output-token limit")
			}
			if len(requests) != 1 {
				t.Fatalf("requests = %d, want no retry with the same limit", len(requests))
			}
			if want := "llm.max_output_tokens=1000000"; !strings.Contains(err.Error(), want) {
				t.Fatalf("error does not contain %q: %v", want, err)
			}
		})
	}
}

func TestStructuredOutputRejectedLargerLimitKeepsTruncationCause(t *testing.T) {
	for _, provider := range truncationTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			requests, _, err := runTruncationExchange(t, provider, 1000, 1, []truncationTestResponse{
				{status: http.StatusOK, body: provider.answer(truncatedJSON, true)},
				{status: http.StatusBadRequest, body: `{"error":{"message":"max_tokens is too large for this model"}}`},
			})
			if err == nil {
				t.Fatal("ChatStructured() accepted a rejected retry")
			}
			if len(requests) != 2 || requests[1].maxTokens != 2000 {
				t.Fatalf("requests = %#v; want one retry with 2000 tokens", requests)
			}
			for _, want := range []string{"llm.max_output_tokens=1000", "max_tokens is too large"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error does not contain %q: %v", want, err)
				}
			}
		})
	}
}

func TestStructuredOutputMalformedButCompleteKeepsLimit(t *testing.T) {
	for _, provider := range truncationTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			requests, ok, err := runTruncationExchange(t, provider, 1000, 1, []truncationTestResponse{
				{status: http.StatusOK, body: provider.answer("not JSON", false)},
				{status: http.StatusOK, body: provider.answer(`{"ok":true}`, false)},
			})
			if err != nil || !ok {
				t.Fatalf("ChatStructured() = ok %v, error %v; want the corrected answer", ok, err)
			}
			if len(requests) != 2 || requests[0].maxTokens != 1000 || requests[1].maxTokens != 1000 {
				t.Fatalf("requests = %#v; want two requests limited to 1000 tokens", requests)
			}
			got := requests[1].userMessage
			if !strings.Contains(got, "CORRECTION REQUIRED") || !strings.Contains(got, "not JSON") {
				t.Fatalf("corrective request does not describe the malformed answer: %q", got)
			}
			if strings.Contains(got, outputLimitMarker) {
				t.Fatalf("corrective request for a complete answer mentions the output-token limit: %q", got)
			}
		})
	}
}

func TestStructuredOutputCompleteJSONAtTokenLimitIsAccepted(t *testing.T) {
	// Ollama's JSON mode can pad a complete object with whitespace until the
	// limit stops it. The object is still the whole answer.
	for _, provider := range truncationTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			requests, ok, err := runTruncationExchange(t, provider, 1000, 1, []truncationTestResponse{
				{status: http.StatusOK, body: provider.answer(`{"ok":true}`+strings.Repeat("\n", 64), true)},
			})
			if err != nil || !ok || len(requests) != 1 {
				t.Fatalf("ChatStructured() = ok %v, error %v after %d requests; want the complete answer without a retry", ok, err, len(requests))
			}
		})
	}
}
