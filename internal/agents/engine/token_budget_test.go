package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

const (
	budgetAnalysis = `{"summary":"Dropped binary","severity":"high","verdict":"suspicious","confidence":0.9}`
	budgetPlan     = `{"actions":[],"explanation":"nothing to write"}`
	// budgetMaxOutputTokens is the output-token limit the client asks for.
	budgetMaxOutputTokens = 64
)

// budgetProvider is an OpenAI-compatible model endpoint that reports the
// usage of each answer as a provider would: the request's size at four bytes
// a token as input, and the whole output-token limit it asked for as output.
type budgetProvider struct {
	mu       sync.Mutex
	answer   func(n int) (status int, content string)
	requests int
	usage    []int64 // input plus output of each answered request
}

func (p *budgetProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var request struct {
		MaxCompletionTokens int64 `json:"max_completion_tokens"`
	}
	_ = json.Unmarshal(body, &request)
	p.mu.Lock()
	p.requests++
	status, content := p.answer(p.requests)
	input := int64(len(body)+3) / 4
	if status == http.StatusOK {
		p.usage = append(p.usage, input+request.MaxCompletionTokens)
	}
	p.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status != http.StatusOK {
		_, _ = w.Write([]byte(`{"error":{"message":"busy"}}`))
		return
	}
	encoded, _ := json.Marshal(content)
	fmt.Fprintf(w, `{"choices":[{"message":{"content":%s},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`,
		encoded, input, request.MaxCompletionTokens, input+request.MaxCompletionTokens)
}

func (p *budgetProvider) snapshot() (int, []int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests, append([]int64(nil), p.usage...)
}

// finishLoop works through the engine's queue and ends the run as Run does,
// so a run stopped at a limit ends without an error.
func finishLoop(engine *Engine) error {
	ctx := context.Background()
	return engine.finishRun(ctx, engine.investigationLoop(ctx))
}

func sum(values []int64) int64 {
	var total int64
	for _, value := range values {
		total += value
	}
	return total
}

// answerInTurn answers analysis and decision requests in turn, all valid.
func answerInTurn(n int) (int, string) {
	if n%2 == 1 {
		return http.StatusOK, budgetAnalysis
	}
	return http.StatusOK, budgetPlan
}

// newBudgetEngine investigates the given number of events with a real
// OpenAI-compatible client of provider, which retries a failed transport
// once and a malformed answer once.
func newBudgetEngine(t *testing.T, provider *budgetProvider, events int) *Engine {
	t.Helper()
	server := httptest.NewServer(provider)
	t.Cleanup(server.Close)
	engine := newProviderTestEngine(t, server.URL, events)
	model, err := llm.NewClient(llm.ProviderOpenAI, llm.ProviderConfig{
		APIKey: testProviderKey, BaseURL: server.URL, Model: "test-model", MaxTokens: budgetMaxOutputTokens,
		RetryAttempts: 2, StructuredOutputRetries: 1, TimeoutSeconds: 5,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	engine.llmClient = model
	return engine
}

// A transport retry and a corrective retry are requests to the provider, and
// each counts against max_llm_calls.
func TestModelRetriesCountAsCalls(t *testing.T) {
	tests := []struct {
		name   string
		answer func(n int) (int, string)
	}{
		{name: "transport retry", answer: func(n int) (int, string) {
			if n == 1 {
				return http.StatusServiceUnavailable, ""
			}
			return answerInTurn(n - 1)
		}},
		{name: "corrective retry", answer: func(n int) (int, string) {
			if n == 1 {
				return http.StatusOK, "The event looks like a dropped binary."
			}
			return answerInTurn(n - 1)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &budgetProvider{answer: tt.answer}
			engine := newBudgetEngine(t, provider, 1)
			engine.limits.maxLLMCalls = 2

			if err := finishLoop(engine); err != nil {
				t.Fatalf("investigation error = %v", err)
			}

			requests, _ := provider.snapshot()
			if requests != 2 {
				t.Fatalf("model requests = %d, want 2: the analysis and its retry use the budget of 2", requests)
			}
			if calls := engine.state.GetStats().LLMCalls; calls != 2 {
				t.Fatalf("LLM calls = %d, want 2", calls)
			}
			if !engine.LimitReached() || engine.CompletionReason() != "limit reached: max LLM calls (2)" {
				t.Fatalf("limit = %t, reason = %q; want the call budget reached", engine.LimitReached(), engine.CompletionReason())
			}
		})
	}
}

// The token budget is checked before each request with the request's
// estimate, so a run stops before the request that would take it over the
// budget, and the tokens the provider reports never exceed it.
func TestTokenBudgetStopsBeforeTheRequestThatWouldExceedIt(t *testing.T) {
	// A run without a token budget makes four requests: the analysis and the
	// decision of two events.
	unlimited := &budgetProvider{answer: answerInTurn}
	if err := newBudgetEngine(t, unlimited, 2).investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() without a token budget error = %v", err)
	}
	requests, usage := unlimited.snapshot()
	if requests != 4 {
		t.Fatalf("model requests without a token budget = %d, want 4", requests)
	}

	// One token short of what the four requests use, the last does not fit.
	budget := sum(usage) - 1
	limited := &budgetProvider{answer: answerInTurn}
	engine := newBudgetEngine(t, limited, 2)
	engine.limits.maxLLMTokens = budget

	if err := finishLoop(engine); err != nil {
		t.Fatalf("investigation error = %v", err)
	}

	requests, usage = limited.snapshot()
	if requests != 3 || sum(usage) > budget {
		t.Fatalf("model requests = %d using %d tokens, want 3 within the budget of %d", requests, sum(usage), budget)
	}
	if want := fmt.Sprintf("limit reached: max LLM tokens (%d)", budget); !engine.LimitReached() || !strings.HasPrefix(engine.CompletionReason(), want) {
		t.Fatalf("limit = %t, reason = %q; want %q", engine.LimitReached(), engine.CompletionReason(), want)
	}
}

// A retry is checked like any request: one that does not fit the token
// budget is not sent.
func TestTokenBudgetCountsRetries(t *testing.T) {
	malformedFirst := func(n int) (int, string) {
		if n == 1 {
			return http.StatusOK, "The event looks like a dropped binary."
		}
		return answerInTurn(n - 1)
	}
	unlimited := &budgetProvider{answer: malformedFirst}
	if err := newBudgetEngine(t, unlimited, 1).investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() without a token budget error = %v", err)
	}
	_, usage := unlimited.snapshot()

	// The budget holds the malformed answer but not the corrective retry.
	limited := &budgetProvider{answer: malformedFirst}
	engine := newBudgetEngine(t, limited, 1)
	engine.limits.maxLLMTokens = usage[0]

	if err := finishLoop(engine); err != nil {
		t.Fatalf("investigation error = %v", err)
	}

	requests, _ := limited.snapshot()
	if requests != 1 {
		t.Fatalf("model requests = %d, want the corrective retry refused", requests)
	}
	if calls := engine.state.GetStats().LLMCalls; calls != 1 {
		t.Fatalf("LLM calls = %d, want 1", calls)
	}
	if !engine.LimitReached() || !strings.HasPrefix(engine.CompletionReason(), "limit reached: max LLM tokens") {
		t.Fatalf("limit = %t, reason = %q; want the token budget reached", engine.LimitReached(), engine.CompletionReason())
	}
}
