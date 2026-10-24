package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestNewOpenAIClientUsesCurrentDefaultModel(t *testing.T) {
	client := newOpenAIClient(ProviderConfig{}, ProviderOpenAI)

	if client.model != agentconfig.DefaultOpenAIModel {
		t.Fatalf("model = %q, want %q", client.model, agentconfig.DefaultOpenAIModel)
	}
	if client.httpClient.Timeout != defaultHTTPTimeout {
		t.Fatalf("HTTP timeout = %s, want %s", client.httpClient.Timeout, defaultHTTPTimeout)
	}
	if client.requestAttempts != defaultRequestAttempts {
		t.Fatalf("request attempts = %d, want %d", client.requestAttempts, defaultRequestAttempts)
	}
	if client.structuredOutputRetries != defaultStructuredOutputRetries {
		t.Fatalf("structured retries = %d, want %d", client.structuredOutputRetries, defaultStructuredOutputRetries)
	}
}

func TestNewOpenAIClientConfiguresReliabilityControls(t *testing.T) {
	client := newOpenAIClient(ProviderConfig{
		TimeoutSeconds:          17,
		RetryAttempts:           4,
		StructuredOutputRetries: 2,
	}, ProviderOpenAI)

	if client.httpClient.Timeout != 17*time.Second {
		t.Fatalf("HTTP timeout = %s, want 17s", client.httpClient.Timeout)
	}
	if client.requestAttempts != 4 {
		t.Fatalf("request attempts = %d, want 4", client.requestAttempts)
	}
	if client.structuredOutputRetries != 2 {
		t.Fatalf("structured output retries = %d, want 2", client.structuredOutputRetries)
	}
}

func TestOpenRouterTelemetryCountsRetriesAndProviderUsage(t *testing.T) {
	rawClient, err := NewClient(ProviderOpenRouter, ProviderConfig{
		APIKey:        "test-key",
		BaseURL:       "http://llm.test/v1",
		Model:         "provider/model-alias",
		RetryAttempts: 2,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client, ok := rawClient.(*OpenAIClient)
	if !ok {
		t.Fatalf("client type = %T, want *OpenAIClient", rawClient)
	}

	attempts := 0
	client.httpClient.Transport = testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return testHTTPResponse(http.StatusInternalServerError, "retry"), nil
		}
		return testHTTPResponse(http.StatusOK, `{
			"model":"provider/resolved-model",
			"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150}
		}`), nil
	})

	response, err := client.Chat(context.Background(), "system", "user")
	if err != nil || response != "hello" {
		t.Fatalf("Chat() = %q, %v; want hello, nil", response, err)
	}
	telemetry := client.Telemetry()
	if telemetry.Provider != ProviderOpenRouter || telemetry.Model != "provider/resolved-model" ||
		telemetry.HTTPRequests != 2 || telemetry.InputTokens != 120 ||
		telemetry.OutputTokens != 30 || telemetry.TotalTokens != 150 {
		t.Fatalf("telemetry = %#v", telemetry)
	}
}

func TestOpenAIChatStructuredRequestsJSONModeAndCorrectsMalformedOutput(t *testing.T) {
	client := newOpenAIClient(ProviderConfig{
		BaseURL:                 "http://llm.test/v1",
		MaxTokens:               321,
		RetryAttempts:           1,
		StructuredOutputRetries: 1,
	}, ProviderOpenAI)

	var requests []chatRequest
	responses := []string{
		`{"choices":[{"message":{"content":"not JSON"},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}]}`,
	}
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload chatRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		requests = append(requests, payload)
		return testHTTPResponse(http.StatusOK, responses[len(requests)-1]), nil
	})

	var result struct {
		OK bool `json:"ok"`
	}
	if _, err := client.ChatStructured(context.Background(), "system", "user", &result); err != nil {
		t.Fatalf("ChatStructured() error = %v", err)
	}
	if !result.OK {
		t.Fatal("ChatStructured() did not decode corrected response")
	}
	if len(requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(requests))
	}
	if telemetry := client.Telemetry(); telemetry.HTTPRequests != 2 {
		t.Fatalf("HTTP request telemetry = %d, want 2 corrective attempts", telemetry.HTTPRequests)
	}
	for i, request := range requests {
		if request.ResponseFormat == nil || request.ResponseFormat.Type != "json_object" {
			t.Fatalf("request %d response_format = %#v, want json_object", i+1, request.ResponseFormat)
		}
		if request.MaxCompletionTokens != 321 {
			t.Fatalf("request %d max_completion_tokens = %d, want 321", i+1, request.MaxCompletionTokens)
		}
	}
	if got := requests[1].Messages[len(requests[1].Messages)-1].Content; !strings.Contains(got, "CORRECTION REQUIRED") || !strings.Contains(got, "not JSON") {
		t.Fatalf("corrective request did not describe malformed response: %q", got)
	}
}

func TestOpenAIChatKeepsJSONModeOffForGenericChat(t *testing.T) {
	client := newOpenAIClient(ProviderConfig{BaseURL: "http://llm.test/v1", MaxTokens: 222, RetryAttempts: 1}, ProviderOpenAI)
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request: %v", err)
		}
		var payload map[string]interface{}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if _, ok := payload["response_format"]; ok {
			t.Fatalf("generic Chat request unexpectedly set response_format: %s", body)
		}
		if got := payload["max_completion_tokens"]; got != float64(222) {
			t.Fatalf("max_completion_tokens = %#v, want 222", got)
		}
		return testHTTPResponse(http.StatusOK, `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}]}`), nil
	})

	if response, err := client.Chat(context.Background(), "system", "user"); err != nil || response != "hello" {
		t.Fatalf("Chat() = %q, %v; want hello, nil", response, err)
	}
}

func TestOpenAIChatDiagnosesEmptyContentFinishReason(t *testing.T) {
	client := newOpenAIClient(ProviderConfig{BaseURL: "http://llm.test/v1", RetryAttempts: 1}, ProviderOpenAI)
	client.httpClient.Transport = testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return testHTTPResponse(http.StatusOK, `{"choices":[{"message":{"content":""},"finish_reason":"length","native_finish_reason":"MAX_TOKENS"}]}`), nil
	})

	_, err := client.Chat(context.Background(), "system", "user")
	if err == nil {
		t.Fatal("Chat() accepted empty content")
	}
	if !strings.Contains(err.Error(), `finish_reason="length"`) || !strings.Contains(err.Error(), `native_finish_reason="MAX_TOKENS"`) {
		t.Fatalf("empty-content error lacks finish diagnostics: %v", err)
	}
}

func TestOllamaCompatibilityChatUsesLegacyMaxTokensField(t *testing.T) {
	rawClient, err := NewClient(ProviderOllama, ProviderConfig{
		BaseURL:       "http://ollama.test/v1",
		MaxTokens:     456,
		RetryAttempts: 1,
	})
	if err != nil {
		t.Fatalf("NewClient(Ollama) error = %v", err)
	}
	client := rawClient.(*OpenAIClient)
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload map[string]interface{}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if got := payload["max_tokens"]; got != float64(456) {
			t.Fatalf("max_tokens = %#v, want 456", got)
		}
		if _, ok := payload["max_completion_tokens"]; ok {
			t.Fatalf("Ollama-compatible request unexpectedly set max_completion_tokens: %#v", payload)
		}
		return testHTTPResponse(http.StatusOK, `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}]}`), nil
	})

	if _, err := client.Chat(context.Background(), "system", "user"); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
}
