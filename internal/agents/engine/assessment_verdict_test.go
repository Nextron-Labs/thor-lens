package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

type assessmentVerdictClient struct {
	event         mcpclient.Event
	getEventCalls int
	tagsAdded     []string
	commentsAdded []string
	sequence      *[]string
}

func (c *assessmentVerdictClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *assessmentVerdictClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *assessmentVerdictClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	c.getEventCalls++
	event := c.event
	if event.EventID != eventID {
		return nil, nil
	}
	return &event, nil
}

func (c *assessmentVerdictClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *assessmentVerdictClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *assessmentVerdictClient) AddTag(_ context.Context, eventID, tag, _ string) error {
	c.tagsAdded = append(c.tagsAdded, eventID+":"+tag)
	if c.sequence != nil {
		*c.sequence = append(*c.sequence, "mutation")
	}
	return nil
}

func (c *assessmentVerdictClient) AddComment(_ context.Context, eventID, comment string) error {
	c.commentsAdded = append(c.commentsAdded, eventID+":"+comment)
	if c.sequence != nil {
		*c.sequence = append(*c.sequence, "mutation")
	}
	return nil
}

func (c *assessmentVerdictClient) SetBookmark(context.Context, string, bool) error {
	return nil
}

type assessmentVerdictModel struct {
	analysis *llm.Analysis
	plan     *llm.ActionPlan
}

func (m *assessmentVerdictModel) ParseMission(context.Context, string) (*llm.MissionPlan, error) {
	return &llm.MissionPlan{}, nil
}

func (m *assessmentVerdictModel) AnalyzeEvent(context.Context, llm.EventData, []llm.EventData) (*llm.Analysis, error) {
	copy := *m.analysis
	return &copy, nil
}

func (m *assessmentVerdictModel) DecideActions(context.Context, llm.EventData, *llm.Analysis, []llm.GoalData) (*llm.ActionPlan, error) {
	copy := *m.plan
	copy.Actions = append([]llm.Action(nil), m.plan.Actions...)
	return &copy, nil
}

func (m *assessmentVerdictModel) CheckGoalProgress(context.Context, *llm.ProgressState) (*llm.GoalStatus, error) {
	return &llm.GoalStatus{}, nil
}

func (m *assessmentVerdictModel) DetectPattern(context.Context, llm.EventData, []string) (*llm.PatternResult, error) {
	return &llm.PatternResult{}, nil
}

func (m *assessmentVerdictModel) Chat(context.Context, string, string) (string, error) {
	return "", nil
}

func (m *assessmentVerdictModel) ChatStructured(context.Context, string, string, interface{}) (interface{}, error) {
	return nil, nil
}

func newAssessmentVerdictEngine(
	client *assessmentVerdictClient,
	analysis *llm.Analysis,
	recorder AssessmentRecorder,
) *Engine {
	state := NewInvestigationState("run-assessment", "ordinary-scenario", "Review ordinary findings", nil)
	engine := &Engine{
		mcpClient: client,
		llmClient: &assessmentVerdictModel{
			analysis: analysis,
			plan: &llm.ActionPlan{Actions: []llm.Action{{
				Type: "tag", Value: "model-proposed",
			}}},
		},
		state:              state,
		patternTracker:     NewPatternTracker(5),
		thinkingLog:        NewThinkingLog(false),
		eventCache:         make(map[string]mcpclient.Event),
		queuedFollowUps:    make(map[string]struct{}),
		assessmentRecorder: recorder,
		scenario: &scenario.Scenario{
			ID:      "ordinary-scenario",
			Version: "2.1",
			Mission: "Review ordinary findings",
		},
	}
	engine.limits.maxTodos = 20
	engine.limits.maxDepth = 2
	engine.limits.maxLLMCalls = 10
	engine.limits.maxActions = 10
	return engine
}

func TestOrdinaryEventVerdictControlsMutationAndRecordsAssessment(t *testing.T) {
	tests := []struct {
		name        string
		verdict     string
		confidence  float64
		wantVerdict string
		wantMutate  bool
	}{
		{name: "malicious at threshold", verdict: "malicious", confidence: 0.70, wantVerdict: "malicious", wantMutate: true},
		{name: "suspicious", verdict: "suspicious", confidence: 0.80, wantVerdict: "suspicious", wantMutate: true},
		{name: "benign", verdict: "benign", confidence: 0.99, wantVerdict: "benign"},
		{name: "unknown", verdict: "unknown", confidence: 0.99, wantVerdict: "unknown"},
		{name: "low confidence malicious", verdict: "malicious", confidence: 0.69, wantVerdict: "malicious"},
		{name: "legacy routine", verdict: "routine", confidence: 0.99, wantVerdict: "benign"},
		{name: "legacy false positive", verdict: "false_positive", confidence: 0.99, wantVerdict: "benign"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sequence := make([]string, 0, 2)
			client := &assessmentVerdictClient{
				event: mcpclient.Event{
					EventID: "ordinary-event", Title: "Malicious file found",
					ObjectType: "file", TimeKind: "UNTIMED", TsPrecision: "none",
				},
				sequence: &sequence,
			}
			var assessments []EventAssessment
			recorder := func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
				sequence = append(sequence, "assessment")
				assessment.EvidenceEventIDs = append([]string(nil), assessment.EvidenceEventIDs...)
				assessments = append(assessments, assessment)
				return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
			}
			engine := newAssessmentVerdictEngine(client, &llm.Analysis{
				Summary:     "model conclusion",
				Severity:    "medium",
				Disposition: test.verdict,
				Confidence:  test.confidence,
			}, recorder)

			err := engine.investigateEvent(context.Background(), &TodoItem{
				ID: "ordinary-todo", Type: "investigate", EventID: "ordinary-event",
			})
			if err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			if client.getEventCalls != 2 {
				t.Fatalf("GetEvent calls = %d, want initial and freshness reads", client.getEventCalls)
			}
			if len(assessments) != 1 {
				t.Fatalf("assessments = %d, want one", len(assessments))
			}
			assessment := assessments[0]
			if assessment.EventID != "ordinary-event" || assessment.RunID != "run-assessment" ||
				assessment.ScenarioID != "ordinary-scenario" || assessment.ScenarioVersion != "2.1" {
				t.Fatalf("assessment identity = %#v", assessment)
			}
			if assessment.Verdict != test.wantVerdict || assessment.Confidence != test.confidence ||
				assessment.Summary != "model conclusion" {
				t.Fatalf("assessment conclusion = %#v, want verdict %q confidence %.2f", assessment, test.wantVerdict, test.confidence)
			}
			if len(assessment.EvidenceEventIDs) != 1 || assessment.EvidenceEventIDs[0] != "ordinary-event" {
				t.Fatalf("assessment evidence IDs = %#v", assessment.EvidenceEventIDs)
			}
			if assessment.SchemaVersion != 1 || assessment.WorkerVersion == "" || assessment.AssessedAt.IsZero() {
				t.Fatalf("assessment metadata = %#v", assessment)
			}

			if got := len(client.tagsAdded); (got == 1) != test.wantMutate {
				t.Fatalf("tags added = %#v, want mutation=%t", client.tagsAdded, test.wantMutate)
			}
			wantSequence := []string{"assessment"}
			if test.wantMutate {
				wantSequence = append(wantSequence, "mutation")
			}
			if strings.Join(sequence, ",") != strings.Join(wantSequence, ",") {
				t.Fatalf("operation sequence = %#v, want %#v", sequence, wantSequence)
			}
		})
	}
}

func TestEventAssessmentIgnoresModelSuppliedEvidenceIDs(t *testing.T) {
	var recorded EventAssessment
	engine := newAssessmentVerdictEngine(nil, nil, func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
		recorded = assessment
		return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
	})

	_, err := engine.recordEventAssessment(
		context.Background(),
		"current-event",
		&TodoItem{
			SeedEventID:      "seed-event",
			ParentEventID:    "parent-event",
			EvidenceEventIDs: []string{"seed-event", "approved-related-event"},
		},
		&llm.InvestigationContext{
			SeedEventID:      "seed-event",
			ParentEventID:    "parent-event",
			EvidenceEventIDs: []string{"approved-related-event"},
		},
		&llm.Analysis{
			Summary:     "model conclusion",
			Disposition: "suspicious",
			Confidence:  0.8,
			Correlation: &llm.CorrelationAssessment{
				SeedEventID:      "invented-seed",
				ParentEventID:    "n/a",
				EvidenceEventIDs: []string{"none", "invented-object-id"},
			},
		},
	)
	if err != nil {
		t.Fatalf("recordEventAssessment() error = %v", err)
	}

	want := []string{"current-event", "seed-event", "parent-event", "approved-related-event"}
	if strings.Join(recorded.EvidenceEventIDs, ",") != strings.Join(want, ",") {
		t.Fatalf("assessment evidence IDs = %#v, want engine-approved IDs %#v", recorded.EvidenceEventIDs, want)
	}
}

func TestOrdinaryEventAssessmentFailurePreventsMutation(t *testing.T) {
	sequence := make([]string, 0, 1)
	client := &assessmentVerdictClient{
		event: mcpclient.Event{
			EventID: "ordinary-event", Title: "Malicious file found",
			ObjectType: "file", TimeKind: "UNTIMED", TsPrecision: "none",
		},
		sequence: &sequence,
	}
	sinkErr := errors.New("assessment store unavailable")
	engine := newAssessmentVerdictEngine(client, &llm.Analysis{
		Summary:     "malicious artifact",
		Severity:    "high",
		Disposition: "malicious",
		Confidence:  0.95,
	}, func(context.Context, EventAssessment) (AssessmentWriteOutcome, error) {
		sequence = append(sequence, "assessment")
		return AssessmentWriteOutcome{}, sinkErr
	})

	err := engine.investigateEvent(context.Background(), &TodoItem{
		ID: "ordinary-todo", Type: "investigate", EventID: "ordinary-event",
	})
	if !errors.Is(err, sinkErr) || !strings.Contains(err.Error(), "persist AI assessment") {
		t.Fatalf("investigateEvent() error = %v, want wrapped assessment failure", err)
	}
	if len(client.tagsAdded) != 0 {
		t.Fatalf("assessment failure allowed mutations: %#v", client.tagsAdded)
	}
	if strings.Join(sequence, ",") != "assessment" {
		t.Fatalf("operation sequence = %#v, want assessment only", sequence)
	}
	if engine.state.IsEventProcessed("ordinary-event") {
		t.Fatal("event was marked processed after assessment persistence failed")
	}
}

func TestOrdinaryEventOnlyCommentsForMaterialAssessmentChange(t *testing.T) {
	tests := []struct {
		name             string
		materialChange   bool
		sameRunRevision  bool
		wantCommentCount int
		wantTagCount     int
	}{
		{name: "corroboration suppresses comments", materialChange: false, wantCommentCount: 0, wantTagCount: 1},
		{name: "material change permits one comment", materialChange: true, wantCommentCount: 1, wantTagCount: 1},
		{name: "same run retry may finish a missing comment", sameRunRevision: true, wantCommentCount: 1, wantTagCount: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &assessmentVerdictClient{event: mcpclient.Event{
				EventID: "ordinary-event", Title: "Malicious file found",
				ObjectType: "file", TimeKind: "UNTIMED", TsPrecision: "none",
			}}
			engine := newAssessmentVerdictEngine(client, &llm.Analysis{
				Summary: "malicious artifact", Severity: "high",
				Disposition: "malicious", Confidence: 0.95,
			}, func(context.Context, EventAssessment) (AssessmentWriteOutcome, error) {
				return AssessmentWriteOutcome{
					Recorded: true, SameRunRevision: test.sameRunRevision,
					MaterialChange: test.materialChange,
				}, nil
			})
			model := engine.llmClient.(*assessmentVerdictModel)
			model.plan.Actions = []llm.Action{
				{Type: "comment", Value: "first narrative"},
				{Type: "tag", Value: "model-proposed"},
				{Type: "comment", Value: "second narrative"},
			}

			if err := engine.investigateEvent(context.Background(), &TodoItem{
				ID: "ordinary-todo", Type: "investigate", EventID: "ordinary-event",
			}); err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			if len(client.commentsAdded) != test.wantCommentCount {
				t.Fatalf("comments added = %#v, want %d", client.commentsAdded, test.wantCommentCount)
			}
			if len(client.tagsAdded) != test.wantTagCount {
				t.Fatalf("tags added = %#v, want %d", client.tagsAdded, test.wantTagCount)
			}
		})
	}
}
