package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// compatibleServer records the requests an OpenAI-compatible server gets and
// answers them with answer.
type compatibleServer struct {
	*httptest.Server
	mu      sync.Mutex
	paths   []string
	headers []http.Header
	bodies  []map[string]any
}

func newCompatibleServer(t *testing.T, answer func(body map[string]any) (int, string)) *compatibleServer {
	t.Helper()
	server := &compatibleServer{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		server.mu.Lock()
		server.paths = append(server.paths, r.URL.Path)
		server.headers = append(server.headers, r.Header.Clone())
		server.bodies = append(server.bodies, body)
		server.mu.Unlock()
		status, text := answer(body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(server.Close)
	return server
}

const compatiblePlan = `{"choices":[{"message":{"content":"{\"strategy\":\"s\"}"},"finish_reason":"stop"}]}`

func TestOpenAICompatibleBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"":                            "",
		"http://localhost:8000":       "http://localhost:8000/v1",
		"http://localhost:8000/":      "http://localhost:8000/v1",
		"http://localhost:8000/v1":    "http://localhost:8000/v1",
		" http://localhost:8000/v1/ ": "http://localhost:8000/v1",
		"http://localhost:8000/v1/chat/completions":  "http://localhost:8000/v1",
		"http://localhost:8000/chat/completions":     "http://localhost:8000/v1",
		"https://gateway.example/openai/deployments": "https://gateway.example/openai/deployments",
	} {
		if got := openAICompatibleBaseURL(raw); got != want {
			t.Errorf("openAICompatibleBaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The base URLs of local servers end in /v1 for the OpenAI protocol, and the
// Anthropic client adds /v1/messages itself.
func TestAnthropicBaseURLMayNameTheVersion(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                  "",
		"https://api.anthropic.com":         "https://api.anthropic.com",
		"http://localhost:8000/v1":          "http://localhost:8000",
		"http://localhost:8000/v1/":         "http://localhost:8000",
		"http://localhost:8000/v1/messages": "http://localhost:8000",
		"https://gateway.example/anthropic": "https://gateway.example/anthropic",
	} {
		if got := anthropicBaseURL(raw); got != want {
			t.Errorf("anthropicBaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestOpenAICompatibleRequest(t *testing.T) {
	server := newCompatibleServer(t, func(map[string]any) (int, string) { return http.StatusOK, compatiblePlan })
	client, err := NewClient(ProviderOpenAICompatible, ProviderConfig{BaseURL: server.URL, Model: "local-model", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ParseMission(context.Background(), "mission"); err != nil {
		t.Fatal(err)
	}
	if got := server.paths; len(got) != 1 || got[0] != "/v1/chat/completions" {
		t.Errorf("paths = %q, want one request to /v1/chat/completions", got)
	}
	if got := server.headers[0].Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none without a key", got)
	}
	body := server.bodies[0]
	if body["max_tokens"] != float64(100) || body["max_completion_tokens"] != nil || body["model"] != "local-model" {
		t.Errorf("request = %v, want the model and max_tokens 100", body)
	}
}

func TestOpenAICompatibleNeedsBaseURLAndModel(t *testing.T) {
	for _, config := range []ProviderConfig{{Model: "m"}, {BaseURL: "http://localhost:8000", Model: " "}} {
		if _, err := NewClient(ProviderOpenAICompatible, config); err == nil {
			t.Errorf("NewClient(%+v) succeeded, want an error", config)
		}
	}
}

// Servers refuse one format or the other; the client then goes on with the
// next and does not go back.
func TestOpenAICompatibleResponseFormats(t *testing.T) {
	for _, test := range []struct {
		name    string
		accepts func(format string) bool
		want    []string
	}{
		{"takes a schema", func(string) bool { return true }, []string{"json_schema", "json_schema"}},
		{"knows only the JSON mode", func(f string) bool { return f != "json_schema" }, []string{"json_schema", "json_object", "json_object"}},
		{"knows no format", func(f string) bool { return f == "" }, []string{"json_schema", "json_object", "", ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got []string
			server := newCompatibleServer(t, func(body map[string]any) (int, string) {
				format, _ := body["response_format"].(map[string]any)
				kind, _ := format["type"].(string)
				got = append(got, kind)
				if !test.accepts(kind) {
					return http.StatusBadRequest, `{"error":"'response_format.type' is not supported"}`
				}
				return http.StatusOK, compatiblePlan
			})
			client, err := NewClient(ProviderOpenAICompatible, ProviderConfig{BaseURL: server.URL + "/v1", Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := client.ParseMission(context.Background(), "mission"); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("formats = %q, want %q", got, test.want)
			}
		})
	}
}

// The cloud providers all have the JSON mode, so its refusal ends the call.
func TestOpenRouterKeepsTheJSONMode(t *testing.T) {
	server := newCompatibleServer(t, func(map[string]any) (int, string) {
		return http.StatusBadRequest, `{"error":"response_format is not supported"}`
	})
	client, err := NewClient(ProviderOpenRouter, ProviderConfig{APIKey: "k", BaseURL: server.URL + "/v1", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ParseMission(context.Background(), "mission"); err == nil || len(server.bodies) != 1 {
		t.Errorf("error = %v after %d requests, want the refusal after one", err, len(server.bodies))
	}
}

func TestTimeoutNamesTheSetting(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	config := ProviderConfig{BaseURL: server.URL, Model: "m", TimeoutSeconds: 1, RetryAttempts: 1}
	started := time.Now()
	client, err := NewClient(ProviderOpenAICompatible, config)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), "s", "u")
	if err == nil || !strings.Contains(err.Error(), "did not answer within 1s; raise llm.timeout_seconds") {
		t.Errorf("error after %s = %v, want one that names llm.timeout_seconds", time.Since(started), err)
	}
}

func TestUnreachableServerIsNamedOnce(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	err := CheckConnection(context.Background(), ProviderOpenAICompatible, ProviderConfig{BaseURL: server.URL, Model: "m"})
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) {
		t.Fatalf("CheckConnection() = %v, want a ProviderError", err)
	}
	if got, want := providerErr.Cause(), "could not reach "+server.URL+"/v1/chat/completions: dial tcp "; !strings.HasPrefix(got, want) {
		t.Errorf("Cause() = %q, want it to start with %q", got, want)
	}
}

type dialTimeout struct{}

func (dialTimeout) Error() string { return "i/o timeout" }
func (dialTimeout) Timeout() bool { return true }

func TestDialTimeoutIsNotASlowModel(t *testing.T) {
	err := &url.Error{Op: "Post", URL: "http://192.168.1.10:8000/v1/chat/completions", Err: &net.OpError{Op: "dial", Net: "tcp", Err: dialTimeout{}}}
	if got := transportMessage(err, time.Minute); !strings.HasPrefix(got, "could not reach http://192.168.1.10:8000/") {
		t.Errorf("transportMessage() = %q, want an unreachable server", got)
	}
}

// A server of another kind may answer every path with 200.
func TestCheckConnectionRefusesOtherServers(t *testing.T) {
	for _, provider := range []Provider{ProviderOpenAICompatible, ProviderAnthropic, ProviderOllama} {
		for _, answer := range []string{`{"status":"ok"}`, `<html>hello</html>`, `{"error":"Unexpected endpoint","message":3,"content":3,"choices":3}`} {
			server := newCompatibleServer(t, func(map[string]any) (int, string) { return http.StatusOK, answer })
			err := CheckConnection(context.Background(), provider, ProviderConfig{APIKey: "k", BaseURL: server.URL, Model: "m"})
			var providerErr *ProviderError
			text := ""
			if errors.As(err, &providerErr) {
				text = providerErr.Cause()
			} else if err != nil {
				text = err.Error()
			}
			if !strings.Contains(text, "check the base URL") {
				t.Errorf("%s, answer %s: error = %q, want one that names the base URL", provider, answer, text)
			}
		}
	}
}

func TestCheckConnection(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		answer string
		want   string
	}{
		{"answer", http.StatusOK, `{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}]}`, ""},
		{"reasoning used the whole limit", http.StatusOK, `{"choices":[{"message":{"content":""},"finish_reason":"length"}]}`, ""},
		{"wrong key", http.StatusUnauthorized, `{"error":{"message":"Invalid API key"}}`, "401"},
		{"unknown model", http.StatusNotFound, `{"error":{"message":"Model 'm' not found"}}`, "404"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := newCompatibleServer(t, func(map[string]any) (int, string) { return test.status, test.answer })
			err := CheckConnection(context.Background(), ProviderOpenAICompatible, ProviderConfig{BaseURL: server.URL, Model: "m", RetryAttempts: 5})
			if test.want == "" && err != nil {
				t.Errorf("CheckConnection() = %v, want no error", err)
			}
			if test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Errorf("CheckConnection() = %v, want an error with %q", err, test.want)
			}
			if len(server.bodies) != 1 {
				t.Errorf("requests = %d, want 1", len(server.bodies))
			}
		})
	}
}

// A small local model that is only held to JSON answers [1] or an object with
// other fields, so the request carries the exact shape of the answer.
func TestAnswerSchemaDescribesTheAnswerTypes(t *testing.T) {
	for _, test := range []struct {
		answer   interface{}
		required []string
	}{
		{&MissionPlan{}, []string{"goals", "initial_todos", "strategy", "reasoning"}},
		{&Analysis{}, []string{"summary", "severity", "verdict", "confidence", "related_findings", "indicators", "reasoning", "suggested_tags"}},
		{&ActionPlan{}, []string{"actions", "explanation", "next_steps"}},
	} {
		var schema struct {
			Type       string                    `json:"type"`
			Properties map[string]map[string]any `json:"properties"`
			Required   []string                  `json:"required"`
		}
		if err := json.Unmarshal(answerSchema(test.answer), &schema); err != nil {
			t.Fatal(err)
		}
		if schema.Type != "object" || !slices.Equal(schema.Required, test.required) {
			t.Errorf("%T: type %q, required %q; want an object with %q", test.answer, schema.Type, schema.Required, test.required)
		}
		for _, name := range test.required {
			if schema.Properties[name]["type"] == nil {
				t.Errorf("%T: property %q has no type", test.answer, name)
			}
		}
	}

	// Spot checks: a list of strings, an optional field, and a value that may
	// be a text or a switch.
	encoded := string(answerSchema(&Analysis{}))
	if want := `"related_findings":{"items":{"type":"string"},"type":"array"}`; !strings.Contains(encoded, want) {
		t.Errorf("schema %s lacks %s", encoded, want)
	}
	if want := `"verdict":{"enum":["malicious","suspicious","benign","unknown"],"type":"string"}`; !strings.Contains(encoded, want) {
		t.Errorf("schema %s lacks %s", encoded, want)
	}
	if want := `"follow_up_requests":{"items":{"properties":`; !strings.Contains(encoded, want) {
		t.Errorf("schema %s lacks %s", encoded, want)
	}
	if want := `"value":{"anyOf":[{"type":"string"},{"type":"boolean"}]}`; !strings.Contains(string(answerSchema(&ActionPlan{})), want) {
		t.Errorf("action schema lacks %s", want)
	}
}
