package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestInvestigationContextChoosesSafeCorrelationMethod(t *testing.T) {
	engine := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))
	client := &recordingForensicClient{}
	engine.mcpClient = client

	tests := []struct {
		name         string
		event        mcpclient.Event
		wantTemporal bool
	}{
		{
			name: "timed event",
			event: mcpclient.Event{
				EventID: "timed", Timestamp: time.Now(), TimeKind: "MODIFIED", TsPrecision: "second",
			},
			wantTemporal: true,
		},
		{
			name: "untimed kind",
			event: mcpclient.Event{
				EventID: "untimed", Timestamp: time.Now(), TimeKind: "untimed", TsPrecision: "second",
			},
		},
		{
			name: "no timestamp precision",
			event: mcpclient.Event{
				EventID: "no-precision", Timestamp: time.Now(), TimeKind: "MODIFIED", TsPrecision: "NONE",
			},
		},
		{
			name: "zero timestamp",
			event: mcpclient.Event{
				EventID: "zero", TimeKind: "MODIFIED", TsPrecision: "second",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client.calls = nil

			engine.collectInvestigationContext(context.Background(), &tt.event, &TodoItem{ID: "todo"})

			hasTemporal := false
			hasRelated := false
			for _, call := range client.calls {
				switch call {
				case "get_events_around_time":
					hasTemporal = true
				case "find_related_events":
					hasRelated = true
				}
			}
			if hasTemporal != tt.wantTemporal {
				t.Fatalf("temporal correlation used = %v, want %v; calls = %v", hasTemporal, tt.wantTemporal, client.calls)
			}
			if !hasRelated {
				t.Fatalf("entity/reference fallback was not used; calls = %v", client.calls)
			}
		})
	}
}

func TestInvestigationLoopRetriesWithoutInflatingDiscoveryAndMarksTerminalFailure(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	if !state.AddTodo(TodoItem{
		Type: "unsupported", EventID: "event-1", Description: "always fails", Priority: 1,
	}) {
		t.Fatal("AddTodo() rejected initial todo")
	}
	engine := newLoopTestEngine(state)

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	progress := state.GetProgress()
	if progress.TotalDiscovered != 1 {
		t.Fatalf("TotalDiscovered = %d, want 1", progress.TotalDiscovered)
	}
	if progress.Processed != 0 || progress.Skipped != 0 || progress.Failed != 1 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want one terminal failure only", progress)
	}
	if !state.isEventTerminallyFailed("event-1") {
		t.Fatal("terminally failed event was not recorded")
	}
	if !engine.HasIncompleteWork() {
		t.Fatal("HasIncompleteWork() = false after a terminal failure")
	}
	if state.AddTodo(TodoItem{Type: "investigate", EventID: "event-1", Description: "rediscovered"}) {
		t.Fatal("AddTodo() accepted a terminally failed event")
	}

	attempts := 0
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Summary == "Investigating: always fails" {
			attempts++
		}
	}
	if attempts != maxTodoAttempts {
		t.Fatalf("processing attempts = %d, want %d", attempts, maxTodoAttempts)
	}
}

func TestInvestigationLoopCountsSuccessAndSkipSeparately(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	if !state.AddTodo(TodoItem{Type: "investigate", EventID: "already-done", Description: "skip", Priority: 1}) {
		t.Fatal("AddTodo(skip) rejected")
	}
	state.MarkEventProcessed("already-done")
	if !state.AddTodo(TodoItem{Type: "expand", Source: "mission", Description: "succeed", Priority: 2}) {
		t.Fatal("AddTodo(success) rejected")
	}
	engine := newLoopTestEngine(state)

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	progress := state.GetProgress()
	if progress.Processed != 1 || progress.Skipped != 1 || progress.Failed != 0 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want one success and one skip", progress)
	}
	if engine.HasIncompleteWork() {
		t.Fatal("HasIncompleteWork() = true for completed and skipped todos")
	}
}

func TestInvestigationLoopCompletesWhenFinalTodoExactlyConsumesLimit(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	if !state.AddTodo(TodoItem{Type: "expand", Source: "mission", Description: "final todo", Priority: 1}) {
		t.Fatal("AddTodo() rejected final todo")
	}
	engine := newLoopTestEngine(state)
	engine.limits.maxSteps = 1

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	progress := state.GetProgress()
	if progress.Processed != 1 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want one completed todo and no pending work", progress)
	}
	if engine.LimitReached() {
		t.Fatalf("LimitReached() = true after completing the final todo: %s", engine.CompletionReason())
	}
}

func TestInvestigationLoopPreservesTodoCanceledAfterPop(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	state.AddTodo(TodoItem{Type: "expand", Source: "mission", Description: "preserve me", Priority: 1})
	engine := newLoopTestEngine(state)
	ctx, cancel := context.WithCancel(context.Background())
	engine.onProgress = func(TodoProgress) { cancel() }

	err := engine.investigationLoop(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("investigationLoop() error = %v, want context.Canceled", err)
	}
	assertPreservedTodo(t, state)
}

func TestInvestigationLoopPreservesTodoStoppedAfterPop(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	state.AddTodo(TodoItem{Type: "expand", Source: "mission", Description: "preserve me", Priority: 1})
	engine := newLoopTestEngine(state)
	engine.onProgress = func(TodoProgress) {
		if err := engine.Stop(); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}

	err := engine.investigationLoop(context.Background())
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("investigationLoop() error = %v, want ErrStopped", err)
	}
	assertPreservedTodo(t, state)
}

func TestStopIsIdempotentWhileStopping(t *testing.T) {
	engine := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))

	for attempt := 1; attempt <= 2; attempt++ {
		if err := engine.Stop(); err != nil {
			t.Fatalf("Stop() attempt %d error = %v", attempt, err)
		}
	}
	if got := engine.GetControlState(); got != StateStopping {
		t.Fatalf("control state = %s, want %s", got, StateStopping)
	}
}

func TestInvestigationLoopPreservesTodoWhenLimitReachedDuringProcessing(t *testing.T) {
	event := mcpclient.Event{
		EventID:     "event-1",
		Timestamp:   time.Now(),
		TsPrecision: "second",
		TimeKind:    "MODIFIED",
		ObjectType:  "File",
		Title:       "service.exe",
		Entity:      `C:\\Windows\\Temp\\service.exe`,
	}
	state := NewInvestigationState("run", "scenario", "mission", nil)
	state.AddTodo(TodoItem{Type: "investigate", EventID: event.EventID, Description: "limit me", Priority: 1})
	engine := newLoopTestEngine(state)
	engine.mcpClient = &recordingForensicClient{event: &event}
	engine.limits.maxLLMCalls = 1
	engine.onProgress = func(TodoProgress) { state.IncrementStat("llm_calls") }

	err := engine.investigationLoop(context.Background())
	if !errors.Is(err, ErrLimitReached) {
		t.Fatalf("investigationLoop() error = %v, want ErrLimitReached", err)
	}
	assertPreservedTodo(t, state)
}

func assertPreservedTodo(t *testing.T, state *InvestigationState) {
	t.Helper()
	progress := state.GetProgress()
	if progress.TotalDiscovered != 1 || progress.Pending != 1 || progress.Processed != 0 || progress.Failed != 0 {
		t.Fatalf("progress = %+v, want one preserved pending todo", progress)
	}
	todo := state.PeekTodo()
	if todo == nil || todo.Attempts != 0 {
		t.Fatalf("preserved todo = %+v, want zero failed attempts", todo)
	}
	if !state.HasIncompleteWork() {
		t.Fatal("HasIncompleteWork() = false with preserved pending work")
	}
}

func newLoopTestEngine(state *InvestigationState) *Engine {
	engine := &Engine{
		state:          state,
		thinkingLog:    NewThinkingLog(false),
		patternTracker: NewPatternTracker(5),
	}
	engine.control.state = StateRunning
	engine.control.pauseCh = make(chan struct{})
	engine.control.resumeCh = make(chan struct{})
	engine.control.stopCh = make(chan struct{})
	engine.limits.maxLLMCalls = 100
	engine.limits.maxActions = 100
	engine.limits.maxTodos = 100
	engine.limits.maxSteps = 100
	engine.limits.maxDepth = 4
	return engine
}

type recordingForensicClient struct {
	event *mcpclient.Event
	calls []string
}

func (c *recordingForensicClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.calls = append(c.calls, "search_events")
	return nil, nil
}

func (c *recordingForensicClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	c.calls = append(c.calls, "get_high_score_events")
	return nil, nil
}

func (c *recordingForensicClient) GetHighScoreEventsUpTo(context.Context, int, int, int) (*mcpclient.HighScoreEventsResult, error) {
	c.calls = append(c.calls, "get_high_score_events_up_to")
	return &mcpclient.HighScoreEventsResult{}, nil
}

func (c *recordingForensicClient) GetEvent(context.Context, string) (*mcpclient.Event, error) {
	c.calls = append(c.calls, "get_event")
	return c.event, nil
}

func (c *recordingForensicClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	c.calls = append(c.calls, "get_events_around_time")
	return nil, nil
}

func (c *recordingForensicClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	c.calls = append(c.calls, "find_related_events")
	return nil, nil
}

func (c *recordingForensicClient) AddTag(context.Context, string, string, string) error {
	c.calls = append(c.calls, "add_tag")
	return nil
}

func (c *recordingForensicClient) AddComment(context.Context, string, string) error {
	c.calls = append(c.calls, "add_comment")
	return nil
}

func (c *recordingForensicClient) SetBookmark(context.Context, string, bool) error {
	c.calls = append(c.calls, "set_bookmark")
	return nil
}
