package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type structuredOKResult struct {
	OK bool `json:"ok"`
}

// decodeStructuredAnswer runs one structured call whose model answer is
// answer and reports the decoded result, the number of model calls, and the
// error.
func decodeStructuredAnswer(t *testing.T, answer string) (structuredOKResult, int, error) {
	t.Helper()
	var result structuredOKResult
	calls := 0
	_, err := chatStructuredWithRetries(context.Background(), "system", "user", &result, 1, 4096,
		func(context.Context, string, string, int) (chatCompletion, error) {
			calls++
			return chatCompletion{Text: answer}, nil
		})
	return result, calls, err
}

func TestStructuredOutputTakesFirstJSONValueThatFitsTheSchema(t *testing.T) {
	tests := []struct {
		name   string
		answer string
	}{
		{name: "bracketed prose before the answer", answer: "Here are the results [see below]:\n{\"ok\":true}"},
		{name: "placeholder braces before the answer", answer: "I'll output {json}: {\"ok\":true}"},
		{name: "reasoning with braces", answer: "<think>The schema wants {ok} and nothing else.</think>\n{\"ok\":true}"},
		{name: "reasoning with unbalanced braces", answer: "<think>Fields: {ok, maybe more. Write it.</think>\n{\"ok\":true}"},
		{name: "reasoning with a draft answer", answer: "<think>Draft: {\"ok\":false}. Check again.</think>\n{\"ok\":true}"},
		{name: "reasoning without its opening tag", answer: "Draft: {\"ok\":false}\n</think>\n\n{\"ok\":true}"},
		{name: "array before an object answer", answer: "For example [1, 2]:\n{\"ok\":true}"},
		{name: "answer that quotes the reasoning end tag", answer: `{"ok":true,"summary":"the payload contains </think> to end reasoning"}`},
		{name: "markdown fence", answer: "```json\n{\"ok\":true}\n```"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, calls, err := decodeStructuredAnswer(t, tt.answer)
			if err != nil {
				t.Fatalf("ChatStructured() error = %v", err)
			}
			if !result.OK {
				t.Fatalf("ChatStructured() decoded %#v, want the answer {\"ok\":true}", result)
			}
			if calls != 1 {
				t.Fatalf("model calls = %d, want 1 without a corrective retry", calls)
			}
		})
	}
}

func TestStructuredOutputDoesNotTakeReasoningOrPartsOfABrokenAnswer(t *testing.T) {
	tests := []struct {
		name   string
		answer string
	}{
		{name: "answer only inside the reasoning", answer: "<think>{\"ok\":true}</think>"},
		{name: "reasoning cut off before the answer", answer: "<think>Draft: {\"ok\":true} and then"},
		{name: "answer cut off after a nested object", answer: `{"summary":"x","correlation":{"ok":true},"indicators":["a`},
		{name: "syntax error before a nested object", answer: `{"summary":"x",, "correlation":{"ok":true}}`},
		{name: "unescaped quotes around a nested object", answer: `{"summary":"the "evil" file","correlation":{"ok":true}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, _, err := decodeStructuredAnswer(t, tt.answer)
			if err == nil || result.OK {
				t.Fatalf("ChatStructured() = %#v, %v; want an error, not a value from reasoning or from inside a broken answer", result, err)
			}
		})
	}
}

// responseTestProvider is one provider configuration, reached through
// NewClient with a base URL that ends in a slash.
type responseTestProvider struct {
	name     string
	provider Provider
	baseURL  string
	cloud    bool
	// wantPath is the request path the provider's chat endpoint has.
	wantPath string
	// answer is a successful response with the text "hello".
	answer string
}

func responseTestProviders() []responseTestProvider {
	openAIAnswer := `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}]}`
	ollamaAnswer := `{"message":{"role":"assistant","content":"hello"},"done":true,"done_reason":"stop"}`
	return []responseTestProvider{
		{name: "openai", provider: ProviderOpenAI, baseURL: "http://llm.test/v1/", wantPath: "/v1/chat/completions", answer: openAIAnswer},
		{name: "openrouter", provider: ProviderOpenRouter, baseURL: "http://llm.test/api/v1/", wantPath: "/api/v1/chat/completions", answer: openAIAnswer},
		{name: "anthropic", provider: ProviderAnthropic, baseURL: "http://llm.test/", wantPath: "/v1/messages",
			answer: `{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn"}`},
		{name: "ollama-native", provider: ProviderOllama, baseURL: "http://ollama.test/", wantPath: "/api/chat", answer: ollamaAnswer},
		{name: "ollama-cloud", provider: ProviderOllama, baseURL: "https://ollama.com/api/", cloud: true, wantPath: "/api/chat", answer: ollamaAnswer},
		{name: "ollama-openai-compatible", provider: ProviderOllama, baseURL: "http://ollama.test/v1/", wantPath: "/v1/chat/completions", answer: openAIAnswer},
	}
}

func newResponseTestClient(t *testing.T, provider responseTestProvider, transport http.RoundTripper) Client {
	t.Helper()
	rawClient, err := NewClient(provider.provider, ProviderConfig{
		APIKey:        "test-key",
		BaseURL:       provider.baseURL,
		Cloud:         provider.cloud,
		RetryAttempts: 1,
	})
	if err != nil {
		t.Fatalf("NewClient(%s) error = %v", provider.provider, err)
	}
	switch client := rawClient.(type) {
	case *OpenAIClient:
		client.httpClient.Transport = transport
	case *AnthropicClient:
		client.httpClient.Transport = transport
	case *OllamaClient:
		client.httpClient.Transport = transport
	default:
		t.Fatalf("client type = %T", rawClient)
	}
	return rawClient
}

func TestProviderBaseURLWithTrailingSlashKeepsTheEndpointPath(t *testing.T) {
	for _, provider := range responseTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			var path string
			client := newResponseTestClient(t, provider, testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				path = req.URL.Path
				return testHTTPResponse(http.StatusOK, provider.answer), nil
			}))
			if response, err := client.Chat(context.Background(), "system", "user"); err != nil || response != "hello" {
				t.Fatalf("Chat() = %q, %v; want hello, nil", response, err)
			}
			if path != provider.wantPath {
				t.Fatalf("request path = %q, want %q", path, provider.wantPath)
			}
		})
	}
}

func TestProviderErrorStatusReportsAnExcerptOfALongBody(t *testing.T) {
	// A proxy's error page, about 120 KB.
	page := "<html><head><title>403 Forbidden</title></head><body>" +
		strings.Repeat("Request blocked by the proxy policy. ", 3200) + "END_OF_PAGE</body></html>"
	for _, provider := range responseTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			client := newResponseTestClient(t, provider, testRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return testHTTPResponse(http.StatusForbidden, page), nil
			}))
			_, err := client.Chat(context.Background(), "system", "user")
			if err == nil {
				t.Fatal("Chat() accepted a 403 response")
			}
			message := err.Error()
			if !strings.Contains(message, "status 403") || !strings.Contains(message, "403 Forbidden") {
				t.Fatalf("error does not name the status and the start of the body: %.300s", message)
			}
			if strings.Contains(message, "END_OF_PAGE") || len(message) > 2*structuredResponseExcerptLimit {
				t.Fatalf("error has %d bytes and repeats the whole %d-byte body", len(message), len(page))
			}
		})
	}
}

func TestProviderUnparsableResponseReportsStatusAndExcerpt(t *testing.T) {
	page := "<html><body>Sign in to the corporate proxy to continue.</body></html>"
	for _, provider := range responseTestProviders() {
		t.Run(provider.name, func(t *testing.T) {
			client := newResponseTestClient(t, provider, testRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return testHTTPResponse(http.StatusOK, page), nil
			}))
			_, err := client.Chat(context.Background(), "system", "user")
			if err == nil {
				t.Fatal("Chat() accepted an HTML page as the provider response")
			}
			if message := err.Error(); !strings.Contains(message, "status 200") || !strings.Contains(message, "Sign in to the corporate proxy") {
				t.Fatalf("error does not name the status and the start of the body: %v", err)
			}
		})
	}
}

// endlessBody is a response body of size bytes that counts how much of it
// was read.
type endlessBody struct {
	size int
	read int
}

func (b *endlessBody) Read(p []byte) (int, error) {
	if b.read >= b.size {
		return 0, io.EOF
	}
	n := min(len(p), b.size-b.read)
	for i := range p[:n] {
		p[i] = 'x'
	}
	b.read += n
	return n, nil
}

func (b *endlessBody) Close() error { return nil }

func TestDoLLMJSONRequestStopsReadingAnOversizedBody(t *testing.T) {
	body := &endlessBody{size: 24 << 20}
	attempts := 0
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{StatusCode: http.StatusOK, Body: body, Header: make(http.Header)}, nil
	})}

	_, _, err := doLLMJSONRequest(context.Background(), client, "http://llm.test", []byte(`{}`), 2, nil)
	if err == nil {
		t.Fatal("doLLMJSONRequest() accepted a 24 MiB response body")
	}
	if !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("error does not name the 8 MiB limit: %v", err)
	}
	if body.read > 9<<20 {
		t.Fatalf("read %d bytes of the body, want the read to stop after 8 MiB", body.read)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1: a larger body is not a transient failure", attempts)
	}
}

type closeFailingBody struct {
	io.Reader
}

func (closeFailingBody) Close() error { return errors.New("connection reset after the response") }

func TestDoLLMJSONRequestKeepsACompleteResponseWhenCloseFails(t *testing.T) {
	client := &http.Client{Transport: testRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       closeFailingBody{Reader: strings.NewReader(`{"ok":true}`)},
			Header:     make(http.Header),
		}, nil
	})}

	body, status, err := doLLMJSONRequest(context.Background(), client, "http://llm.test", []byte(`{}`), 1, nil)
	if err != nil {
		t.Fatalf("doLLMJSONRequest() error = %v", err)
	}
	if status != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("status/body = %d/%q, want 200/the complete response", status, string(body))
	}
}
