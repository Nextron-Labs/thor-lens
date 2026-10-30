package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// planValidationClient records the read requests a run sends, on top of the
// annotation recording of assessmentVerdictClient.
type planValidationClient struct {
	assessmentVerdictClient
	searches        []mcpclient.SearchParams
	requestedEvents []string
}

func (c *planValidationClient) SearchEvents(_ context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.searches = append(c.searches, params)
	return nil, nil
}

func (c *planValidationClient) GetEvent(ctx context.Context, eventID string) (*mcpclient.Event, error) {
	c.requestedEvents = append(c.requestedEvents, eventID)
	return c.assessmentVerdictClient.GetEvent(ctx, eventID)
}

func (c *planValidationClient) GetEventsAroundTimeWithLimit(_ context.Context, eventID string, _, _ int) ([]mcpclient.Event, error) {
	c.requestedEvents = append(c.requestedEvents, eventID)
	return nil, nil
}

func newPlanValidationEngine(client *planValidationClient, plan *llm.ActionPlan, followUps []llm.ToolRequest) *Engine {
	engine := newAssessmentVerdictEngine(&client.assessmentVerdictClient, &llm.Analysis{
		Summary: "Suspicious artifact", Severity: "high", Disposition: "suspicious", Confidence: 0.95,
		FollowUpRequests: followUps,
	}, nil)
	engine.mcpClient = client
	engine.llmClient.(*assessmentVerdictModel).plan = plan
	engine.control.state = StateRunning
	engine.control.stopCh = make(chan struct{})
	engine.limits.maxSteps = 100
	return engine
}

func newPlanValidationClient() *planValidationClient {
	return &planValidationClient{assessmentVerdictClient: assessmentVerdictClient{event: mcpclient.Event{
		EventID: "event", ObjectType: "file", TimeKind: "UNTIMED", Title: "Suspicious file",
	}}}
}

func hasThinkingEntry(engine *Engine, phase ThinkingPhase, summary string) bool {
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Phase == phase && strings.Contains(entry.Summary, summary) {
			return true
		}
	}
	return false
}

func TestInvalidActionIsDroppedNotFatal(t *testing.T) {
	tests := []struct {
		name         string
		actions      []llm.Action
		wantTags     []string
		wantComments []string
	}{
		{
			name: "comment over the length limit after a tag",
			actions: []llm.Action{
				{Type: "tag", Value: "review"},
				{Type: "comment", Value: strings.Repeat("x", 2100)},
			},
			wantTags: []string{"event:review"},
		},
		{
			name: "invalid tag before a comment",
			actions: []llm.Action{
				{Type: "tag", Value: "not a tag!"},
				{Type: "comment", Value: "Review this artifact."},
			},
			wantComments: []string{"event:" + agentCommentPrefix + "Review this artifact."},
		},
		{
			name: "bookmark false beside a tag",
			actions: []llm.Action{
				{Type: "bookmark", Value: false},
				{Type: "tag", Value: "review"},
			},
			wantTags: []string{"event:review"},
		},
		{
			name: "action aimed at another event",
			actions: []llm.Action{
				{Type: "tag", EventID: "another-event", Value: "review"},
				{Type: "comment", Value: "Review this artifact."},
			},
			wantComments: []string{"event:" + agentCommentPrefix + "Review this artifact."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newPlanValidationClient()
			engine := newPlanValidationEngine(client, &llm.ActionPlan{Actions: tt.actions}, nil)
			engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "event", Description: "Review event"})

			if err := engine.investigationLoop(context.Background()); err != nil {
				t.Fatal(err)
			}

			progress := engine.state.GetProgress()
			if progress.Processed != 1 || progress.Failed != 0 || engine.HasIncompleteWork() {
				t.Fatalf("progress = %+v, want the event processed once without a failure", progress)
			}
			if !slices.Equal(client.tagsAdded, tt.wantTags) || !slices.Equal(client.commentsAdded, tt.wantComments) {
				t.Fatalf("tags written = %q, comments written = %q; want %q and %q",
					client.tagsAdded, client.commentsAdded, tt.wantTags, tt.wantComments)
			}
			if calls := engine.state.GetStats().LLMCalls; calls != 2 {
				t.Fatalf("LLM calls = %d, want 2 (one analysis, one action decision, no retry)", calls)
			}
			if !hasThinkingEntry(engine, PhaseSkipping, "Invalid annotation actions dropped") {
				t.Fatalf("no trace entry for the dropped action: %+v", engine.thinkingLog.GetAll())
			}
		})
	}
}

func TestActionPlanThatExceedsTheBudgetWritesNothing(t *testing.T) {
	client := newPlanValidationClient()
	engine := newPlanValidationEngine(client, &llm.ActionPlan{Actions: []llm.Action{
		{Type: "tag", Value: "review"},
		{Type: "comment", Value: "Review this artifact."},
	}}, nil)
	engine.limits.maxActions = 1
	engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "event", Description: "Review event"})

	err := engine.investigationLoop(context.Background())
	if !errors.Is(err, ErrLimitReached) {
		t.Fatalf("investigationLoop() error = %v, want ErrLimitReached", err)
	}
	if len(client.tagsAdded) != 0 || len(client.commentsAdded) != 0 {
		t.Fatalf("tags written = %q, comments written = %q; want nothing from a plan that does not fit the budget",
			client.tagsAdded, client.commentsAdded)
	}
	if progress := engine.state.GetProgress(); progress.Pending != 1 || progress.Failed != 0 {
		t.Fatalf("progress = %+v, want the todo preserved", progress)
	}
}
