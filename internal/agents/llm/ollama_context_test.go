package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// defaultEvidenceBudgetChars is the evidence a model call carries at the
// default default_limits.max_context_tokens (8000 tokens at the engine's
// estimate of 4 characters per token).
const defaultEvidenceBudgetChars = 8000 * 4

// fakeOllamaAnswer is one structured answer that satisfies the analysis, the
// action plan and the mission plan schemas.
const fakeOllamaAnswer = `{"summary":"ok","severity":"low","verdict":"unknown","confidence":0.5,` +
	`"actions":[],"explanation":"none","goals":[],"initial_todos":[],"strategy":"s","reasoning":"r"}`

// fakeOllamaRequest is what a local Ollama server received.
type fakeOllamaRequest struct {
	path        string
	format      string
	maxTokens   int
	numPredict  int
	numCtx      int
	hasOptions  bool
	hasNumCtx   bool
	promptChars int
}

// estimatedPromptTokens is the request's prompt at 4 characters per token.
func (r fakeOllamaRequest) estimatedPromptTokens() int {
	return r.promptChars / 4
}

// fakeOllamaReply is the answer to one request: its text, the prompt token
// count the server reports, and whether it stopped at the output limit.
type fakeOllamaReply struct {
	content      string
	promptTokens int
	cutOff       bool
}

// fakeOllama is an Ollama server that records each request and answers in the
// wire format of the endpoint that was called: the native /api/chat or the
// OpenAI-compatible /v1/chat/completions.
type fakeOllama struct {
	*httptest.Server
	mu       sync.Mutex
	requests []fakeOllamaRequest
}

func newFakeOllama(t *testing.T, reply func(fakeOllamaRequest) fakeOllamaReply) *fakeOllama {
	t.Helper()
	fake := &fakeOllama{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Format    string `json:"format"`
			MaxTokens int    `json:"max_tokens"`
			Messages  []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Options map[string]json.RawMessage `json:"options"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		request := fakeOllamaRequest{
			path:       r.URL.Path,
			format:     payload.Format,
			maxTokens:  payload.MaxTokens,
			hasOptions: payload.Options != nil,
		}
		if value, ok := payload.Options["num_predict"]; ok {
			_ = json.Unmarshal(value, &request.numPredict)
		}
		if value, ok := payload.Options["num_ctx"]; ok {
			request.hasNumCtx = true
			_ = json.Unmarshal(value, &request.numCtx)
		}
		for _, message := range payload.Messages {
			request.promptChars += len(message.Content)
		}
		fake.mu.Lock()
		fake.requests = append(fake.requests, request)
		fake.mu.Unlock()

		answer := reply(request)
		reason := "stop"
		if answer.cutOff {
			reason = "length"
		}
		var body interface{}
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/chat/completions"):
			body = map[string]interface{}{
				"model": "fake",
				"choices": []interface{}{map[string]interface{}{
					"message":       map[string]interface{}{"content": answer.content},
					"finish_reason": reason,
				}},
				"usage": map[string]interface{}{"prompt_tokens": answer.promptTokens, "completion_tokens": 10},
			}
		case strings.HasSuffix(r.URL.Path, "/api/chat"):
			body = map[string]interface{}{
				"model":             "fake",
				"message":           map[string]interface{}{"role": "assistant", "content": answer.content},
				"done":              true,
				"done_reason":       reason,
				"prompt_eval_count": answer.promptTokens,
				"eval_count":        10,
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeOllama) received() []fakeOllamaRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeOllamaRequest(nil), f.requests...)
}

// answerFitting answers every request with fakeOllamaAnswer and reports a
// prompt that fitted: a tokenizer a little more efficient than the estimate.
func answerFitting(request fakeOllamaRequest) fakeOllamaReply {
	return fakeOllamaReply{content: fakeOllamaAnswer, promptTokens: request.promptChars / 5}
}

// fullBudgetEvent is a primary event whose compact JSON fills the default
// evidence budget, the largest evidence the engine sends in one call.
func fullBudgetEvent() EventData {
	return EventData{
		EventID: "finding", ObjectType: "file", Title: "Suspicious service binary",
		Details: map[string]interface{}{"blob": strings.Repeat("x", defaultEvidenceBudgetChars-200)},
	}
}

func newLocalOllamaClient(t *testing.T, config ProviderConfig) Client {
	t.Helper()
	config.RetryAttempts = 1
	client, err := NewClient(ProviderOllama, config)
	if err != nil {
		t.Fatalf("NewClient(Ollama) error = %v", err)
	}
	return client
}

// assertNativeRequestFits checks that a local request went to the native chat
// endpoint in JSON mode and asked for a context window that holds its prompt
// and its answer.
func assertNativeRequestFits(t *testing.T, request fakeOllamaRequest, wantNumPredict int) {
	t.Helper()
	if request.path != "/api/chat" {
		t.Fatalf("request path = %q, want the native /api/chat (the OpenAI-compatible API cannot set num_ctx)", request.path)
	}
	if request.format != "json" {
		t.Errorf("request format = %q, want json", request.format)
	}
	if request.numPredict != wantNumPredict {
		t.Errorf("options.num_predict = %d, want %d", request.numPredict, wantNumPredict)
	}
	if !request.hasNumCtx {
		t.Fatalf("request sets no options.num_ctx, so Ollama uses its default context window")
	}
	if need := request.estimatedPromptTokens() + request.numPredict; request.numCtx < need {
		t.Errorf("options.num_ctx = %d, want at least %d (about %d prompt tokens plus %d output tokens)",
			request.numCtx, need, request.estimatedPromptTokens(), request.numPredict)
	}
}

func TestLocalOllamaSendsAContextWindowThatHoldsTheFullEvidenceBudget(t *testing.T) {
	fake := newFakeOllama(t, answerFitting)
	client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL, MaxTokens: 4096})
	ctx := context.Background()

	if _, err := client.ParseMission(ctx, "Review persistence on the host."); err != nil {
		t.Fatalf("ParseMission() error = %v", err)
	}
	analysis, err := client.AnalyzeEvent(ctx, fullBudgetEvent(), nil)
	if err != nil {
		t.Fatalf("AnalyzeEvent() error = %v", err)
	}
	if _, err := client.DecideActions(ctx, fullBudgetEvent(), analysis, nil); err != nil {
		t.Fatalf("DecideActions() error = %v", err)
	}

	requests := fake.received()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	for _, request := range requests {
		assertNativeRequestFits(t, request, 4096)
	}
	// Ollama reloads the model whenever num_ctx changes, so every call of a
	// run asks for the same window.
	for i, request := range requests[1:] {
		if request.numCtx != requests[0].numCtx {
			t.Errorf("request %d options.num_ctx = %d, want %d like the first request", i+2, request.numCtx, requests[0].numCtx)
		}
	}
}

func TestLocalOllamaContextWindowGrowsWithTheRetryOutputLimit(t *testing.T) {
	fake := newFakeOllama(t, func(request fakeOllamaRequest) fakeOllamaReply {
		if request.numPredict == 4096 {
			return fakeOllamaReply{content: `{"summary":"The process tree shows`, promptTokens: request.promptChars / 5, cutOff: true}
		}
		return answerFitting(request)
	})
	client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL, MaxTokens: 4096, StructuredOutputRetries: 1})

	if _, err := client.AnalyzeEvent(context.Background(), fullBudgetEvent(), nil); err != nil {
		t.Fatalf("AnalyzeEvent() error = %v", err)
	}

	requests := fake.received()
	assertNativeRequestFits(t, requests[0], 4096)
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want the cut-off answer and one retry", len(requests))
	}
	assertNativeRequestFits(t, requests[1], 8192)
}

func TestLocalOllamaContextWindowFollowsTheEvidenceBudget(t *testing.T) {
	analyze := func(t *testing.T, maxContextTokens, evidenceChars int) fakeOllamaRequest {
		t.Helper()
		fake := newFakeOllama(t, answerFitting)
		client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL, MaxTokens: 4096, MaxContextTokens: maxContextTokens})
		event := EventData{EventID: "finding", Details: map[string]interface{}{"blob": strings.Repeat("x", evidenceChars)}}
		if _, err := client.AnalyzeEvent(context.Background(), event, nil); err != nil {
			t.Fatalf("AnalyzeEvent() error = %v", err)
		}
		return fake.received()[0]
	}

	unset := analyze(t, 0, 100)
	if atDefault := analyze(t, 8000, 100); unset.numCtx != atDefault.numCtx {
		t.Errorf("num_ctx without max_context_tokens = %d, want %d like the default budget of 8000", unset.numCtx, atDefault.numCtx)
	}
	larger := analyze(t, 16000, 16000*4-200)
	assertNativeRequestFits(t, larger, 4096)
	if larger.numCtx < unset.numCtx+8000 {
		t.Errorf("num_ctx for a budget of 16000 = %d, want at least %d (8000 more than for the default budget)", larger.numCtx, unset.numCtx+8000)
	}
}

// requestWindow is the context window Ollama runs a request with: num_ctx, or
// its default window when the request sets none.
func requestWindow(request fakeOllamaRequest) int {
	if request.hasNumCtx {
		return request.numCtx
	}
	return 4096
}

// cutToHalfWindow is the prompt token count current Ollama reports after it
// cut a prompt to fit a window: num_keep (4) and the beginning-of-sequence
// token, then the end of the prompt up to window - (window-5)/2 tokens.
func cutToHalfWindow(window int) int {
	return window - (window-5)/2
}

// Ollama cuts an over-long prompt without an error. Older versions cut it to
// exactly the window; current ones to about half of the window they run with,
// which is smaller than requested when the model's maximum context is.
func TestLocalOllamaWarnsOnceWhenItCutThePrompt(t *testing.T) {
	tests := []struct {
		name         string
		promptTokens func(fakeOllamaRequest) int
		wantWarning  bool
	}{
		{
			name:         "older Ollama cut the prompt to the window",
			promptTokens: requestWindow,
			wantWarning:  true,
		},
		{
			name:         "current Ollama cut the prompt to half the window",
			promptTokens: func(request fakeOllamaRequest) int { return cutToHalfWindow(requestWindow(request)) },
			wantWarning:  true,
		},
		{
			name:         "current Ollama cut the prompt to half of a smaller window",
			promptTokens: func(fakeOllamaRequest) int { return cutToHalfWindow(4096) },
			wantWarning:  true,
		},
		{
			name:         "prompt fits",
			promptTokens: func(request fakeOllamaRequest) int { return request.promptChars / 5 },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLLMLogs(t)
			fake := newFakeOllama(t, func(request fakeOllamaRequest) fakeOllamaReply {
				return fakeOllamaReply{content: fakeOllamaAnswer, promptTokens: tt.promptTokens(request)}
			})
			client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL, MaxTokens: 4096})

			for i := 0; i < 2; i++ {
				if _, err := client.AnalyzeEvent(context.Background(), fullBudgetEvent(), nil); err != nil {
					t.Fatalf("AnalyzeEvent() error = %v", err)
				}
			}

			warnings := 0
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				if strings.Contains(line, `"level":"warn"`) {
					warnings++
					for _, want := range []string{"prompt_eval_count", "num_ctx", "max_context_tokens"} {
						if !strings.Contains(line, want) {
							t.Errorf("warning does not mention %s: %s", want, line)
						}
					}
				}
			}
			want := 0
			if tt.wantWarning {
				want = 1
			}
			if warnings != want {
				t.Fatalf("warnings = %d, want %d (once per client); log:\n%s", warnings, want, logs.String())
			}
		})
	}
}

func TestOllamaCloudLeavesTheContextWindowToTheServer(t *testing.T) {
	fake := newFakeOllama(t, answerFitting)
	client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL + "/api", APIKey: "test-key", Cloud: true, MaxTokens: 512})

	if _, err := client.AnalyzeEvent(context.Background(), fullBudgetEvent(), nil); err != nil {
		t.Fatalf("AnalyzeEvent() error = %v", err)
	}

	request := fake.received()[0]
	if request.path != "/api/chat" || request.numPredict != 512 {
		t.Fatalf("request = %+v, want /api/chat with num_predict 512", request)
	}
	if request.hasNumCtx {
		t.Fatalf("Ollama Cloud request sets options.num_ctx = %d; cloud models run at their maximum context", request.numCtx)
	}
}

func TestLocalOllamaV1BaseURLKeepsTheOpenAICompatibleAPI(t *testing.T) {
	fake := newFakeOllama(t, answerFitting)
	client := newLocalOllamaClient(t, ProviderConfig{BaseURL: fake.URL + "/v1/", MaxTokens: 512})

	if _, err := client.AnalyzeEvent(context.Background(), fullBudgetEvent(), nil); err != nil {
		t.Fatalf("AnalyzeEvent() error = %v", err)
	}

	request := fake.received()[0]
	if request.path != "/v1/chat/completions" || request.maxTokens != 512 || request.hasOptions {
		t.Fatalf("request = %+v, want /v1/chat/completions with max_tokens 512 and no options", request)
	}
}

// captureLLMLogs routes zerolog's global logger into a buffer for the
// duration of the test. The clients log on the calling goroutine.
func captureLLMLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	origLogger, origLevel := log.Logger, zerolog.GlobalLevel()
	t.Cleanup(func() {
		log.Logger = origLogger
		zerolog.SetGlobalLevel(origLevel)
	})
	log.Logger = zerolog.New(&buf)
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	return &buf
}
