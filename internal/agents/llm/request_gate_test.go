package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The gate sees every request before it is sent, a transport retry included,
// with the request's estimate; its refusal is returned as it is and nothing
// more is sent.
func TestRequestGateSeesEveryAttempt(t *testing.T) {
	var bodies []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, len(body))
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := NewClient(ProviderOpenAI, ProviderConfig{APIKey: "sk-test-key", BaseURL: server.URL, Model: "m", MaxTokens: 100, RetryAttempts: 3})
	if err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("budget exhausted")
	var estimates []int64
	ctx := WithRequestGate(context.Background(), func(estimated int64) error {
		estimates = append(estimates, estimated)
		if len(estimates) == 2 {
			return refusal
		}
		return nil
	})

	_, err = client.Chat(ctx, "system", "user")

	if err != refusal {
		t.Fatalf("Chat() error = %v, want the gate's refusal as it is", err)
	}
	if len(bodies) != 1 || len(estimates) != 2 {
		t.Fatalf("requests sent = %d, gate calls = %d; want the retry refused before it was sent", len(bodies), len(estimates))
	}
	if want := int64((bodies[0]+3)/4 + 100); estimates[0] != want || estimates[1] != want {
		t.Fatalf("estimates = %v, want %d: the request's size at four bytes a token plus its output limit", estimates, want)
	}
	if telemetry := TelemetryFor(client); telemetry.HTTPRequests != 1 {
		t.Fatalf("HTTP requests = %d, want only the one sent", telemetry.HTTPRequests)
	}
}

// An answer without usage is counted at four bytes a token: the prompts as
// input, the answer's text as output.
func TestUsageIsEstimatedWhenTheProviderReportsNone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"twelve bytes"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	client, err := NewClient(ProviderOpenAI, ProviderConfig{APIKey: "sk-test-key", BaseURL: server.URL, Model: "m", RetryAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.Chat(context.Background(), "system prompt", "user message"); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	telemetry := TelemetryFor(client)
	// "system prompt" and "user message" are 25 bytes, "twelve bytes" 12.
	if telemetry.InputTokens != 7 || telemetry.OutputTokens != 3 || telemetry.TotalTokens != 10 {
		t.Fatalf("telemetry = %+v, want 7 input and 3 output tokens estimated", telemetry)
	}
}
