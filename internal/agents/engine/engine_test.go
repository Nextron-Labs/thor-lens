package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

type workflowForensicClient struct {
	windows []int
}

func (c *workflowForensicClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return nil, nil
}
func (c *workflowForensicClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}
func (c *workflowForensicClient) GetEvent(context.Context, string) (*mcpclient.Event, error) {
	return nil, nil
}
func (c *workflowForensicClient) GetEventsAroundTime(ctx context.Context, eventID string, window int) ([]mcpclient.Event, error) {
	return c.GetEventsAroundTimeWithLimit(ctx, eventID, window, 50)
}
func (c *workflowForensicClient) GetEventsAroundTimeWithLimit(_ context.Context, _ string, window, _ int) ([]mcpclient.Event, error) {
	c.windows = append(c.windows, window)
	return []mcpclient.Event{{
		EventID: "temporal-" + string(rune('0'+window)), Timestamp: timeForWindow(window),
		TsPrecision: "second", TimeKind: "CREATED", ObjectID: "temporal-object-" + string(rune('0'+window)),
	}}, nil
}
func (c *workflowForensicClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	return []mcpclient.Event{{
		EventID: "untimed-reference", TimeKind: "UNTIMED", TsPrecision: "none", Direct: true,
		MatchTypes: []string{"reverse_reference"}, ObjectID: "untimed-object", Title: "Referenced command",
	}}, nil
}
func (c *workflowForensicClient) AddTag(context.Context, string, string, string) error { return nil }
func (c *workflowForensicClient) AddComment(context.Context, string, string) error     { return nil }
func (c *workflowForensicClient) SetBookmark(context.Context, string, bool) error      { return nil }

func timeForWindow(window int) time.Time {
	return time.Date(2026, 1, 13, 9, window, 0, 0, time.UTC)
}

func TestPriorityFromScore(t *testing.T) {
	tests := []struct {
		name  string
		score float64
		want  int
	}{
		{name: "critical", score: 100, want: 0},
		{name: "high", score: 80, want: 20},
		{name: "none", score: 0, want: 100},
		{name: "clamps low", score: -10, want: 100},
		{name: "clamps high", score: 150, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := priorityFromScore(tt.score); got != tt.want {
				t.Fatalf("priorityFromScore(%g) = %d, want %d", tt.score, got, tt.want)
			}
		})
	}
}

func TestTodoQueuePopsLowerPriorityFirst(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	state.AddTodo(TodoItem{Description: "low score", Priority: priorityFromScore(10)})
	state.AddTodo(TodoItem{Description: "high score", Priority: priorityFromScore(90)})

	first := state.PopTodo()
	if first == nil {
		t.Fatal("PopTodo() returned nil")
	}
	if first.Description != "high score" {
		t.Fatalf("first todo = %q, want high score", first.Description)
	}
}

func TestGroupedSeedPriorityProcessesDistinctFindingsBeforeDuplicates(t *testing.T) {
	occurrences := make(map[string]int)
	firstService := mcpclient.Event{EventID: "service-created", ObjectID: "file:service.exe", Score: 90}
	duplicateService := mcpclient.Event{EventID: "service-accessed", ObjectID: "file:service.exe", Score: 90}
	distinctTask := mcpclient.Event{EventID: "dbservice", ObjectID: "file:dbservice", Score: 76}

	firstPriority := groupedSeedPriority(firstService, occurrences)
	duplicatePriority := groupedSeedPriority(duplicateService, occurrences)
	distinctPriority := groupedSeedPriority(distinctTask, occurrences)
	if !(firstPriority < distinctPriority && distinctPriority < duplicatePriority) {
		t.Fatalf("priorities first=%d distinct=%d duplicate=%d; want distinct representative before duplicate", firstPriority, distinctPriority, duplicatePriority)
	}
}

func TestDistinctSeedRepresentativesKeepsHostsApart(t *testing.T) {
	// THOR v11 audit-trail ObjectIDs are host-less paths, so one dropped file on
	// several hosts shares an ObjectID but is a separate finding on every host.
	row := func(eventID, hostname, scanID string, score float64) mcpclient.Event {
		return mcpclient.Event{
			EventID: eventID, ObjectID: "File:/mnt/x/evil.exe", ObjectType: "file",
			Hostname: hostname, ScanID: scanID, Score: score,
		}
	}
	tests := []struct {
		name           string
		events         []mcpclient.Event
		wantIDs        []string
		wantDuplicates int
	}{
		{
			name:    "same path on two hosts",
			events:  []mcpclient.Event{row("a", "HOST-A", "scan-a", 90), row("b", "HOST-B", "scan-b", 90)},
			wantIDs: []string{"a", "b"},
		},
		{
			name:    "same path and host in two scans",
			events:  []mcpclient.Event{row("old-scan", "HOST-A", "scan-1", 90), row("new-scan", "HOST-A", "scan-2", 90)},
			wantIDs: []string{"old-scan", "new-scan"},
		},
		{
			name:           "timestamp rows of one object in one scan",
			events:         []mcpclient.Event{row("created", "HOST-A", "scan-a", 70), row("modified", "host-a", "scan-a", 90)},
			wantIDs:        []string{"modified"},
			wantDuplicates: 1,
		},
		{
			name:           "legacy rows without host or scan",
			events:         []mcpclient.Event{row("a", "", "", 80), row("b", "", "", 85)},
			wantIDs:        []string{"b"},
			wantDuplicates: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			representatives, duplicates := distinctSeedRepresentatives(tt.events)
			var gotIDs []string
			for _, event := range representatives {
				gotIDs = append(gotIDs, event.EventID)
			}
			if !slices.Equal(gotIDs, tt.wantIDs) || duplicates != tt.wantDuplicates {
				t.Fatalf("distinctSeedRepresentatives() = %v with %d duplicates, want %v with %d", gotIDs, duplicates, tt.wantIDs, tt.wantDuplicates)
			}
		})
	}
}

func TestScenarioStepAndDepthLimitsAreEnforced(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	engine := &Engine{state: state, thinkingLog: NewThinkingLog(false)}
	engine.limits.maxTodos = 100
	engine.limits.maxSteps = 2
	engine.limits.maxDepth = 1
	engine.limits.maxLLMCalls = 100
	engine.limits.maxActions = 100

	engine.stepsTaken = 2 // Includes skipped/failed attempts, not just successful todos.
	if err := engine.checkLimits(); !errors.Is(err, ErrLimitReached) {
		t.Fatalf("checkLimits() error = %v, want ErrLimitReached", err)
	}
	if engine.addTodo(TodoItem{Type: "investigate", EventID: "too-deep", Depth: 2}) {
		t.Fatal("addTodo() accepted a todo beyond max depth")
	}
}

func TestPromoteContextEventCreatesExactPrimaryTodo(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	engine := &Engine{state: state, thinkingLog: NewThinkingLog(false)}
	engine.limits.maxTodos = 100
	engine.limits.maxDepth = 3
	state.AddTodo(TodoItem{Type: "investigate", EventID: "pending-high-score", Priority: 20, Depth: 0})

	primary := &mcpclient.Event{EventID: "pivot", Score: 90, ObjectID: "history"}
	referenceOnly := mcpclient.Event{
		EventID:    "sam-transfer",
		ObjectID:   "transfer-line",
		Title:      "Copy sam.bak",
		Score:      20,
		MatchTypes: []string{"reverse_reference"},
		Direct:     true,
	}
	contextData := []llm.EventData{{EventID: referenceOnly.EventID, Title: referenceOnly.Title}}
	engine.promoteContextEvents(
		&TodoItem{EventID: primary.EventID, Priority: 10, Depth: 0},
		primary,
		[]mcpclient.Event{referenceOnly},
		contextData,
		&llm.Analysis{},
		&llm.ActionPlan{},
	)

	promoted := state.PopTodo()
	if promoted == nil || promoted.EventID != referenceOnly.EventID || promoted.Depth != 1 || promoted.Priority > 11 {
		t.Fatalf("promoted todo = %#v, want exact reference event next at depth 1", promoted)
	}
	remaining := state.PopTodo()
	if remaining == nil || remaining.EventID != "pending-high-score" {
		t.Fatalf("remaining todo = %#v, want deferred global seed", remaining)
	}
}

func TestCollectInvestigationContextUsesProgressiveWindowsAndReferenceMatches(t *testing.T) {
	client := &workflowForensicClient{}
	state := NewInvestigationState("run", "scenario", "mission", nil)
	engine := &Engine{mcpClient: client, state: state, thinkingLog: NewThinkingLog(false), runState: newRunState()}
	primary := &mcpclient.Event{
		EventID: "pivot", Timestamp: time.Date(2026, 1, 13, 9, 17, 0, 0, time.UTC),
		TsPrecision: "second", TimeKind: "CREATED", ObjectID: "pivot-object",
	}

	contextEvents, gaps, err := engine.collectInvestigationContext(context.Background(), primary, &TodoItem{ID: "todo"})
	if err != nil || len(gaps) != 0 {
		t.Fatalf("collectInvestigationContext() gaps = %#v, error = %v", gaps, err)
	}
	wantWindows := []int{1, 2, 5, 10}
	if len(client.windows) != len(wantWindows) {
		t.Fatalf("temporal windows = %#v, want %#v", client.windows, wantWindows)
	}
	for i := range wantWindows {
		if client.windows[i] != wantWindows[i] {
			t.Fatalf("temporal windows = %#v, want %#v", client.windows, wantWindows)
		}
	}
	foundReference := false
	for _, event := range contextEvents {
		if event.EventID == "untimed-reference" && event.Direct {
			foundReference = true
		}
	}
	if !foundReference {
		t.Fatalf("context omitted reference-only untimed event: %#v", contextEvents)
	}
}
