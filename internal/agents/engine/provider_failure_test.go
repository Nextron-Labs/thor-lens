package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// testProviderKey is the API key the engine's model client sends. No error a
// run ends with may contain it, or the provider's masked form of it.
const testProviderKey = "sk-test-0123456789abcdef"

// eventsClient answers get_event for each of its events.
type eventsClient struct {
	emptyCaseClient
	events map[string]mcpclient.Event
}

func (c *eventsClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	event, ok := c.events[eventID]
	if !ok {
		return nil, mcpclient.ErrEventNotFound
	}
	return &event, nil
}

// newProviderStub answers every model request with the status and body that
// answer returns for the n-th request (from 1) and counts the requests.
func newProviderStub(t *testing.T, answer func(n int32) (int, string)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, body := answer(requests.Add(1))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

// newProviderTestEngine investigates the given number of events with a real
// OpenAI-compatible client of the model endpoint at baseURL, without
// transport retries.
func newProviderTestEngine(t *testing.T, baseURL string, events int) *Engine {
	t.Helper()
	client := &eventsClient{events: make(map[string]mcpclient.Event)}
	engine := newAssessmentVerdictEngine(nil, nil, nil)
	engine.mcpClient = client
	model, err := llm.NewClient(llm.ProviderOpenAI, llm.ProviderConfig{
		APIKey: testProviderKey, BaseURL: baseURL, Model: "test-model",
		RetryAttempts: 1, StructuredOutputRetries: 1, TimeoutSeconds: 5,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	engine.llmClient = model
	engine.control.state = StateRunning
	engine.control.stopCh = make(chan struct{})
	engine.limits.maxSteps = 100
	engine.limits.maxLLMCalls = 100
	for i := range events {
		id := fmt.Sprintf("event-%d", i)
		client.events[id] = mcpclient.Event{
			EventID: id, ObjectType: "file", Title: "Dropped file " + id,
			Entity: `C:\Temp\` + id + ".exe", TimeKind: "UNTIMED", TsPrecision: "none",
		}
		engine.state.AddTodo(TodoItem{Type: "investigate", EventID: id, Description: "Review " + id, Priority: i + 1})
	}
	return engine
}

// A refusal no retry changes (the key, its access, the model) ends the run at
// its first model call, with the status and the provider's message, and never
// the key.
func TestPermanentProviderRefusalFailsTheRunAtOnce(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantMessage string
	}{
		{
			name:   "wrong key",
			status: http.StatusUnauthorized,
			body: `{"error":{"message":"Incorrect API key provided: sk-test-************cdef. You can find your API key at ` +
				`https://platform.openai.com/account/api-keys.","type":"invalid_request_error","code":"invalid_api_key"}}`,
			wantMessage: "HTTP 401 Unauthorized: Incorrect API key provided:",
		},
		{
			name:        "no access",
			status:      http.StatusForbidden,
			body:        `{"error":{"message":"Your organization is not allowed to use this model."}}`,
			wantMessage: "HTTP 403 Forbidden: Your organization is not allowed to use this model.",
		},
		{
			name:        "unknown model",
			status:      http.StatusNotFound,
			body:        `{"error":{"message":"The model ` + "`test-model`" + ` does not exist or you do not have access to it.","code":"model_not_found"}}`,
			wantMessage: "HTTP 404 Not Found: The model `test-model` does not exist",
		},
		{
			name:        "unknown model answered with 400",
			status:      http.StatusBadRequest,
			body:        `{"error":{"message":"test-model is not a valid model ID","code":400}}`,
			wantMessage: "HTTP 400 Bad Request: test-model is not a valid model ID",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub, requests := newProviderStub(t, func(int32) (int, string) { return tt.status, tt.body })
			engine := newProviderTestEngine(t, stub.URL, 3)

			err := engine.investigationLoop(context.Background())

			if err == nil || !strings.Contains(err.Error(), tt.wantMessage) {
				t.Fatalf("investigationLoop() error = %v, want the run to fail with %q", err, tt.wantMessage)
			}
			if strings.Contains(err.Error(), "sk-test") {
				t.Fatalf("run error %q contains the API key", err)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("model requests = %d, want the run to stop after the first", got)
			}
		})
	}
}

// A provider that fails every call, such as one that is down or whose
// account is out of credit, ends the run after five failed calls in a row
// instead of failing every todo until the call budget is used up.
func TestConsecutiveProviderFailuresFailTheRun(t *testing.T) {
	for _, status := range []int{http.StatusPaymentRequired, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			stub, requests := newProviderStub(t, func(int32) (int, string) {
				return status, `{"error":{"message":"This request requires more credits."}}`
			})
			engine := newProviderTestEngine(t, stub.URL, 10)

			err := engine.investigationLoop(context.Background())

			want := fmt.Sprintf("5 model calls in a row failed; the last: HTTP %d %s: This request requires more credits.", status, http.StatusText(status))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("investigationLoop() error = %v, want the run to fail with %q", err, want)
			}
			if got := requests.Load(); got != 5 {
				t.Fatalf("model requests = %d, want 5", got)
			}
		})
	}
}

// Failures that a success interrupts do not add up.
func TestProviderFailuresInterruptedBySuccessDoNotFailTheRun(t *testing.T) {
	analysis := `{"choices":[{"message":{"content":"{\"summary\":\"Benign tool\",\"severity\":\"info\",\"verdict\":\"benign\",\"confidence\":0.9}"},"finish_reason":"stop"}]}`
	plan := `{"choices":[{"message":{"content":"{\"actions\":[],\"explanation\":\"nothing to do\"}"},"finish_reason":"stop"}]}`
	stub, _ := newProviderStub(t, func(n int32) (int, string) {
		// Four failures, then an analysis and its decision, then four more.
		switch {
		case n <= 4 || (n >= 7 && n <= 10):
			return http.StatusInternalServerError, `{"error":{"message":"overloaded"}}`
		case n == 5:
			return http.StatusOK, analysis
		case n == 6:
			return http.StatusOK, plan
		default:
			return http.StatusOK, analysis
		}
	})
	engine := newProviderTestEngine(t, stub.URL, 6)
	engine.limits.maxLLMCalls = 10

	err := engine.investigationLoop(context.Background())

	if err != nil {
		t.Fatalf("investigationLoop() error = %v, want the run to go on", err)
	}
}
