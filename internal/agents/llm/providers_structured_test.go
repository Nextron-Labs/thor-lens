package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAnthropicChatStructuredCorrectsMalformedOutput(t *testing.T) {
	client := NewAnthropicClient(ProviderConfig{
		BaseURL:                 "http://llm.test",
		MaxTokens:               777,
		RetryAttempts:           1,
		StructuredOutputRetries: 1,
	})

	var requests []anthropicRequest
	responses := []string{
		`{"content":[{"type":"text","text":"not JSON"}],"stop_reason":"end_turn"}`,
		`{"content":[{"type":"text","text":"{\"ok\":true}"}],"stop_reason":"end_turn"}`,
	}
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload anthropicRequest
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
	if !result.OK || len(requests) != 2 {
		t.Fatalf("result/requests = %#v/%d, want OK/two requests", result, len(requests))
	}
	if requests[0].MaxTokens != 777 {
		t.Fatalf("max_tokens = %d, want 777", requests[0].MaxTokens)
	}
	if got := requests[1].Messages[0].Content; !strings.Contains(got, "CORRECTION REQUIRED") {
		t.Fatalf("second request did not ask for JSON correction: %q", got)
	}
}

func TestOllamaChatStructuredRequestsJSONModeAndCorrectsEmptyOutput(t *testing.T) {
	client := NewOllamaClient(ProviderConfig{
		BaseURL:                 "http://ollama.test/api",
		MaxTokens:               888,
		RetryAttempts:           1,
		StructuredOutputRetries: 1,
	})

	var requests []ollamaChatRequest
	responses := []string{
		`{"message":{"role":"assistant","content":""},"done":true,"done_reason":"length"}`,
		`{"message":{"role":"assistant","content":"{\"ok\":true}"},"done":true,"done_reason":"stop"}`,
	}
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload ollamaChatRequest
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
	if !result.OK || len(requests) != 2 {
		t.Fatalf("result/requests = %#v/%d, want OK/two requests", result, len(requests))
	}
	for i, request := range requests {
		if request.Format != "json" {
			t.Fatalf("request %d format = %q, want json", i+1, request.Format)
		}
		if request.Options == nil || request.Options.NumPredict != 888 {
			t.Fatalf("request %d options = %#v, want num_predict 888", i+1, request.Options)
		}
	}
	if got := requests[1].Messages[len(requests[1].Messages)-1].Content; !strings.Contains(got, "CORRECTION REQUIRED") || !strings.Contains(got, "<empty>") {
		t.Fatalf("second request did not diagnose empty response: %q", got)
	}
}

func TestOllamaGenericChatDoesNotRequestJSONMode(t *testing.T) {
	client := NewOllamaClient(ProviderConfig{
		BaseURL:       "http://ollama.test/api",
		MaxTokens:     999,
		RetryAttempts: 1,
	})
	client.httpClient.Transport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var payload ollamaChatRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if payload.Format != "" {
			t.Fatalf("generic Chat format = %q, want empty", payload.Format)
		}
		if payload.Options == nil || payload.Options.NumPredict != 999 {
			t.Fatalf("generic Chat options = %#v, want num_predict 999", payload.Options)
		}
		return testHTTPResponse(http.StatusOK, `{"message":{"role":"assistant","content":"hello"},"done":true,"done_reason":"stop"}`), nil
	})

	if response, err := client.Chat(context.Background(), "system", "user"); err != nil || response != "hello" {
		t.Fatalf("Chat() = %q, %v; want hello, nil", response, err)
	}
}

func TestStructuredResponseErrorsUseBoundedExcerpts(t *testing.T) {
	longResponse := strings.Repeat("x", structuredResponseExcerptLimit+500) + "SENSITIVE_TAIL"
	calls := 0
	var secondMessage string
	var output struct {
		OK bool `json:"ok"`
	}

	_, err := chatStructuredWithRetries(
		context.Background(),
		"system",
		"user",
		&output,
		1,
		func(_ context.Context, _, userMessage string) (string, error) {
			calls++
			if calls == 2 {
				secondMessage = userMessage
			}
			return longResponse, nil
		},
	)
	if err == nil {
		t.Fatal("chatStructuredWithRetries() accepted malformed response")
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if strings.Contains(err.Error(), "SENSITIVE_TAIL") || strings.Contains(secondMessage, "SENSITIVE_TAIL") {
		t.Fatal("unbounded model response leaked into correction or error")
	}
}
