package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// slowEndpointClient answers search_events for one query with a real HTTP
// request to an endpoint that never responds. Whether http.Client.Timeout or the
// run context ends that request, the returned error satisfies
// errors.Is(err, context.DeadlineExceeded), exactly like a slow MCP or model
// response does in production.
type slowEndpointClient struct {
	recordingForensicClient
	httpClient *http.Client
	url        string
	slowQuery  string
	queries    []string
}

func (c *slowEndpointClient) SearchEvents(ctx context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.queries = append(c.queries, params.Query)
	if params.Query != c.slowQuery {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search_events request failed: %w", err)
	}
	return nil, resp.Body.Close()
}

// newHangingEndpoint returns a server whose handler blocks until the test ends.
func newHangingEndpoint(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler
	return server
}

// newSlowLookupEngine plans the given search_events queries (priority 1, 2, ...)
// through the mission planner and routes them to client.
func newSlowLookupEngine(client forensicClient, maxRuntime time.Duration, queries ...string) *Engine {
	plan := &llm.MissionPlan{}
	for i, query := range queries {
		plan.InitialTodos = append(plan.InitialTodos, llm.TodoData{
			Type: "query", Description: "lookup " + query, Priority: i + 1,
			Query: fmt.Sprintf("search_events(query='%s')", query),
		})
	}
	engine := newLoopTestEngine(nil)
	engine.mcpClient = client
	engine.llmClient = &lineageRecordingLLM{plan: plan}
	engine.limits.maxRuntime = maxRuntime
	return engine
}

func TestRequestTimeoutIsOrdinaryTodoFailure(t *testing.T) {
	endpoint := newHangingEndpoint(t)
	client := &slowEndpointClient{
		httpClient: &http.Client{Timeout: 20 * time.Millisecond},
		url:        endpoint.URL,
		slowQuery:  "slow",
	}
	// The run context stays alive for the whole test: only the request times out.
	engine := newSlowLookupEngine(client, 30*time.Minute, "slow", "fast")
	sc := &scenario.Scenario{ID: "timeout", Name: "timeout", Mission: "Look up two terms"}

	if err := engine.Run(context.Background(), sc, "run-timeout"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if engine.LimitReached() || engine.CompletionReason() != "" {
		t.Fatalf("request timeout was reported as a run limit: limit=%v reason=%q", engine.LimitReached(), engine.CompletionReason())
	}
	progress := engine.GetProgress()
	if progress.Failed != 1 || progress.Processed != 1 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want the slow todo failed and the next todo processed", progress)
	}
	if !engine.HasIncompleteWork() {
		t.Fatal("HasIncompleteWork() = false after a terminally failed todo")
	}
	// Two attempts for the slow todo (maxTodoAttempts), then the next todo.
	if want := []string{"slow", "slow", "fast"}; !slices.Equal(client.queries, want) {
		t.Fatalf("search_events queries = %v, want %v", client.queries, want)
	}
}

func TestRunReportsMaxRuntimeWhenRunContextExpires(t *testing.T) {
	endpoint := newHangingEndpoint(t)
	client := &slowEndpointClient{
		httpClient: &http.Client{}, // no client timeout: only the run context ends the request
		url:        endpoint.URL,
		slowQuery:  "slow",
	}
	engine := newSlowLookupEngine(client, 50*time.Millisecond, "slow")
	sc := &scenario.Scenario{ID: "expiry", Name: "expiry", Mission: "Look up one term"}

	if err := engine.Run(context.Background(), sc, "run-expiry"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := "max runtime (50ms) reached"; !engine.LimitReached() || engine.CompletionReason() != want {
		t.Fatalf("limit=%v reason=%q, want a limit stop with reason %q", engine.LimitReached(), engine.CompletionReason(), want)
	}
	// The interrupted todo is preserved for a later run, not retried or failed.
	progress := engine.GetProgress()
	if progress.Failed != 0 || progress.Pending != 1 {
		t.Fatalf("progress = %+v, want the interrupted todo kept pending", progress)
	}
}

func TestTodoInterruptionEndsTheRunOnlyForRunLevelCauses(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		stop bool
		err  error
		want error // nil: the failure belongs to the todo and the run continues
	}{
		{
			name: "execution limit",
			ctx:  context.Background(),
			err:  fmt.Errorf("%w: max LLM calls (1)", ErrLimitReached),
			want: ErrLimitReached,
		},
		{
			name: "stop signal",
			ctx:  context.Background(),
			err:  ErrStopped,
			want: ErrStopped,
		},
		{
			name: "run context canceled",
			ctx:  canceled,
			err:  fmt.Errorf("query failed: %w", context.Canceled),
			want: context.Canceled,
		},
		{
			name: "run context expired",
			ctx:  expired,
			err:  fmt.Errorf("query failed: %w", context.DeadlineExceeded),
			want: context.DeadlineExceeded,
		},
		{
			name: "stop requested while the todo failed",
			ctx:  context.Background(),
			stop: true,
			err:  errors.New("boom"),
			want: ErrStopped,
		},
		{
			name: "request timeout with a live run context",
			ctx:  context.Background(),
			err:  fmt.Errorf("query failed: %w", context.DeadlineExceeded),
		},
		{
			name: "request canceled with a live run context",
			ctx:  context.Background(),
			err:  fmt.Errorf("query failed: %w", context.Canceled),
		},
		{
			name: "ordinary failure",
			ctx:  context.Background(),
			err:  errors.New("boom"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))
			if tt.stop {
				if err := engine.Stop(); err != nil {
					t.Fatalf("Stop() error = %v", err)
				}
			}

			got := engine.todoInterruption(tt.ctx, tt.err)
			if tt.want == nil {
				if got != nil {
					t.Fatalf("todoInterruption() = %v, want nil so the todo fails on its own", got)
				}
				return
			}
			if !errors.Is(got, tt.want) {
				t.Fatalf("todoInterruption() = %v, want %v", got, tt.want)
			}
		})
	}
}
