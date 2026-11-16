package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderMessageTakesTheProvidersMessageWithoutTheKey(t *testing.T) {
	const key = "sk-proj-abcdefghijklmnop"
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "openai",
			body: `{"error":{"message":"Incorrect API key provided: sk-proj-********mnop. You can find your API key at https://platform.openai.com/account/api-keys.","code":"invalid_api_key"}}`,
			want: "Incorrect API key provided: [redacted] You can find your API key at https://platform.openai.com/account/api-keys.",
		},
		{
			name: "anthropic",
			body: `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`,
			want: "invalid x-api-key",
		},
		{name: "ollama", body: `{"error":"model 'llama9' not found"}`, want: "model 'llama9' not found"},
		{name: "message field", body: `{"message":"Forbidden"}`, want: "Forbidden"},
		{name: "plain text", body: "upstream\n  unavailable\n", want: "upstream unavailable"},
		{name: "configured key echoed", body: `{"error":"key ` + key + ` revoked"}`, want: "key [redacted] revoked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := providerMessage([]byte(tt.body), key); got != tt.want {
				t.Fatalf("providerMessage() = %q, want %q", got, tt.want)
			}
		})
	}

	long := providerMessage([]byte(strings.Repeat("x", 1000)), key)
	if len([]rune(long)) != providerMessageLimit+1 || !strings.HasSuffix(long, "…") {
		t.Fatalf("providerMessage() of a long body has %d runes, want %d and an ellipsis", len([]rune(long)), providerMessageLimit+1)
	}
}

func TestProviderErrorPermanent(t *testing.T) {
	tests := []struct {
		status  int
		message string
		want    bool
	}{
		{http.StatusUnauthorized, "", true},
		{http.StatusForbidden, "", true},
		{http.StatusNotFound, "", true},
		{http.StatusBadRequest, "gpt-9 is not a valid model ID", true},
		{http.StatusBadRequest, "The model `gpt-9` does not exist", true},
		{http.StatusBadRequest, "max_tokens is too large", false},
		{http.StatusPaymentRequired, "This request requires more credits", false},
		{http.StatusTooManyRequests, "", false},
		{http.StatusInternalServerError, "", false},
		{0, "", false},
	}
	for _, tt := range tests {
		err := &ProviderError{Status: tt.status, Message: tt.message, err: errors.New("failed")}
		if got := err.Permanent(); got != tt.want {
			t.Errorf("ProviderError{%d, %q}.Permanent() = %t, want %t", tt.status, tt.message, got, tt.want)
		}
	}
}

// A refusal is a ProviderError with the status and the message; its text
// stays the client's error. A request the run ended is not.
func TestProviderClientReportsAProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
	}))
	defer server.Close()
	client, err := NewClient(ProviderOpenAI, ProviderConfig{APIKey: "sk-test-key", BaseURL: server.URL, Model: "m", RetryAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Chat(context.Background(), "system", "user")
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) || providerErr.Status != http.StatusUnauthorized || providerErr.Message != "invalid key" {
		t.Fatalf("Chat() error = %#v, want a ProviderError with status 401 and the message", err)
	}
	if !strings.HasPrefix(err.Error(), "API error (status 401): ") || providerErr.Cause() != "HTTP 401 Unauthorized: invalid key" {
		t.Fatalf("error = %q, cause = %q", err, providerErr.Cause())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Chat(ctx, "system", "user"); err == nil || errors.As(err, &providerErr) {
		t.Fatalf("Chat() with an ended context error = %v, want an error that is not a ProviderError", err)
	}
}
