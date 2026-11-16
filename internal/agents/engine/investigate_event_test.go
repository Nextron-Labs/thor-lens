package engine

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// These tests pin where investigateEvent stops for one event: before the
// model, at each model step, at the refresh before any write, and while
// writing, together with what it leaves behind (processed or not, assessment
// recorded or not, annotations written or not).

// phaseModel fails, or returns no action plan, at one step of the analysis.
type phaseModel struct {
	assessmentVerdictModel
	analyzeErr error
	decideErr  error
	noPlan     bool
}

func (m *phaseModel) AnalyzeEvent(ctx context.Context, event llm.EventData, context []llm.EventData) (*llm.Analysis, error) {
	if m.analyzeErr != nil {
		return nil, m.analyzeErr
	}
	return m.assessmentVerdictModel.AnalyzeEvent(ctx, event, context)
}

func (m *phaseModel) DecideActions(ctx context.Context, event llm.EventData, analysis *llm.Analysis, goals []llm.GoalData) (*llm.ActionPlan, error) {
	if m.decideErr != nil {
		return nil, m.decideErr
	}
	if m.noPlan {
		return nil, nil
	}
	return m.assessmentVerdictModel.DecideActions(ctx, event, analysis, goals)
}

// eventDetail is one scripted answer to get_event.
type eventDetail struct {
	event *mcpclient.Event
	err   error
}

// phaseClient answers the i-th get_event call with details[i] (the last one
// repeats) and fails every tag with tagErr.
type phaseClient struct {
	assessmentVerdictClient
	details []eventDetail
	calls   int
	tagErr  error
}

func (c *phaseClient) GetEvent(context.Context, string) (*mcpclient.Event, error) {
	detail := c.details[min(c.calls, len(c.details)-1)]
	c.calls++
	if detail.event == nil {
		return nil, detail.err
	}
	event := *detail.event
	return &event, detail.err
}

func (c *phaseClient) AddTag(ctx context.Context, eventID, tag, author string) error {
	if c.tagErr != nil {
		return c.tagErr
	}
	return c.assessmentVerdictClient.AddTag(ctx, eventID, tag, author)
}

func phaseEvent() *mcpclient.Event {
	return &mcpclient.Event{EventID: "event", ObjectType: "file", Title: "Suspicious file", Entity: `C:\Temp\drop.exe`, TimeKind: "UNTIMED", TsPrecision: "none"}
}

// newPhaseEngine investigates phaseEvent with a model that concludes a
// confident suspicious verdict and proposes one tag, and records every
// assessment it is given.
func newPhaseEngine(client *phaseClient, model *phaseModel) (*Engine, *[]EventAssessment) {
	model.analysis = &llm.Analysis{Summary: "Dropped binary", Severity: "high", Disposition: "suspicious", Confidence: 0.9}
	model.plan = &llm.ActionPlan{Actions: []llm.Action{{Type: "tag", Value: "review"}}}
	engine := newAssessmentVerdictEngine(&client.assessmentVerdictClient, model.analysis, nil)
	engine.mcpClient = client
	engine.llmClient = model
	assessments := lineageGoldenAssessments(engine)
	return engine, assessments
}

func TestInvestigateEventStopsAtEachPhase(t *testing.T) {
	limitHit := fmt.Errorf("%w: annotation store quota", ErrLimitReached)
	dismissed := phaseEvent()
	dismissed.CaseDisposition = &mcpclient.CaseDisposition{Disposition: "dismissed", Reason: "known admin tool"}
	// An analyst's confirmation is context for the worker, not a stop.
	confirmed := phaseEvent()
	confirmed.CaseDisposition = &mcpclient.CaseDisposition{Disposition: "confirmed", Reason: "malicious"}
	commented := func(comment string) *mcpclient.Event {
		event := phaseEvent()
		event.Comments = []mcpclient.Comment{{Comment: comment, Category: "human"}}
		return event
	}
	tests := []struct {
		name      string
		noEventID bool
		details   []eventDetail
		model     phaseModel
		setup     func(*Engine)
		tagErr    error
		// wantErr is the exact error; "" means investigateEvent succeeds.
		wantErr         string
		wantIs          error
		wantProcessed   bool
		wantAssessments int
		wantTags        int
		wantTrace       string
	}{
		{name: "no event ID", noEventID: true, wantErr: "no event ID in todo"},
		{
			name:    "detail fails",
			details: []eventDetail{{err: errors.New("detail unavailable")}},
			wantErr: "failed to get event: detail unavailable",
		},
		{
			name:    "analysis fails",
			model:   phaseModel{analyzeErr: errors.New("model unavailable")},
			wantErr: "LLM analysis failed: model unavailable",
		},
		{
			name:    "verdict outside the vocabulary",
			setup:   func(e *Engine) { e.llmClient.(*phaseModel).analysis.Disposition = "maybe" },
			wantErr: `LLM returned an invalid analysis: unsupported verdict "maybe"`,
		},
		{
			name:    "analysis without a summary",
			setup:   func(e *Engine) { e.llmClient.(*phaseModel).analysis.Summary = " " },
			wantErr: "LLM returned an invalid analysis: summary is required",
		},
		// The assessment is recorded before the decision, so the steps of the
		// decision keep it.
		{
			name:    "no model call left for the decision",
			setup:   func(e *Engine) { e.limits.maxLLMCalls = 1 },
			wantErr: "limit reached: max LLM calls (1)", wantIs: ErrLimitReached,
			wantAssessments: 1,
		},
		{
			name:            "decision fails",
			model:           phaseModel{decideErr: errors.New("model unavailable")},
			wantErr:         "LLM action decision failed: model unavailable",
			wantAssessments: 1,
		},
		{
			name:            "no action plan",
			model:           phaseModel{noPlan: true},
			wantErr:         "LLM returned an empty action plan",
			wantAssessments: 1,
		},
		{
			name:    "refresh fails",
			details: []eventDetail{{event: phaseEvent()}, {err: errors.New("detail unavailable")}},
			wantErr: "failed to refresh event annotations before action: detail unavailable",
		},
		{
			name:    "event gone on refresh",
			details: []eventDetail{{event: phaseEvent()}, {}},
			wantErr: "event disappeared while refreshing annotations",
		},
		{
			name:          "dismissed during analysis",
			details:       []eventDetail{{event: phaseEvent()}, {event: dismissed}},
			wantProcessed: true,
			wantTrace:     "Event was dismissed as known admin tool during analysis; proposed actions and follow-ups were discarded.",
		},
		{
			name:            "confirmed before analysis",
			details:         []eventDetail{{event: confirmed}},
			wantProcessed:   true,
			wantAssessments: 1,
			wantTags:        1,
		},
		{
			// The event is analyzed again with the confirmation, which does
			// not use one of the todo's attempts.
			name:            "confirmed during analysis",
			details:         []eventDetail{{event: phaseEvent()}, {event: confirmed}},
			wantProcessed:   true,
			wantAssessments: 1,
			wantTags:        1,
			wantTrace:       "Analyzing the event again with its current annotations (1 of at most 3); this does not use one of the todo's attempts.",
		},
		{
			name: "annotations change during every analysis",
			details: []eventDetail{
				{event: phaseEvent()}, {event: commented("first")}, {event: commented("second")},
				{event: commented("third")}, {event: commented("fourth")},
			},
			wantErr: "event annotations changed during analysis; retrying with fresh analyst context",
		},
		{
			name:            "tag fails",
			tagErr:          errors.New("tag store unavailable"),
			wantErr:         "apply tag annotation: tag store unavailable",
			wantAssessments: 1,
		},
		{
			name:            "tag hits a limit",
			tagErr:          limitHit,
			wantErr:         limitHit.Error(),
			wantIs:          ErrLimitReached,
			wantAssessments: 1,
		},
		{name: "written", wantProcessed: true, wantAssessments: 1, wantTags: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			details := test.details
			if details == nil {
				details = []eventDetail{{event: phaseEvent()}}
			}
			client := &phaseClient{details: details, tagErr: test.tagErr}
			model := test.model
			engine, assessments := newPhaseEngine(client, &model)
			if test.setup != nil {
				test.setup(engine)
			}
			eventID := "event"
			if test.noEventID {
				eventID = ""
			}

			err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: eventID})
			switch {
			case test.wantErr == "" && err != nil:
				t.Fatalf("investigateEvent() error = %v, want nil", err)
			case test.wantErr != "" && (err == nil || err.Error() != test.wantErr):
				t.Fatalf("investigateEvent() error = %v, want %q", err, test.wantErr)
			case test.wantIs != nil && !errors.Is(err, test.wantIs):
				t.Fatalf("investigateEvent() error = %v, want it to wrap %v", err, test.wantIs)
			}
			if got := engine.state.IsEventProcessed("event"); got != test.wantProcessed {
				t.Fatalf("event processed = %t, want %t", got, test.wantProcessed)
			}
			if len(*assessments) != test.wantAssessments {
				t.Fatalf("assessments recorded = %d, want %d", len(*assessments), test.wantAssessments)
			}
			if len(client.tagsAdded) != test.wantTags {
				t.Fatalf("tags written = %v, want %d", client.tagsAdded, test.wantTags)
			}
			if test.wantTrace != "" {
				found := false
				for _, entry := range engine.thinkingLog.GetAll() {
					found = found || entry.Details == test.wantTrace
				}
				if !found {
					t.Fatalf("no trace entry %q: %+v", test.wantTrace, engine.thinkingLog.GetAll())
				}
			}
		})
	}
}

func TestInvestigateEventSkipsARepeatedPatternOnlyOnItsFirstAttempt(t *testing.T) {
	for _, attempts := range []int{0, 1} {
		t.Run(fmt.Sprintf("attempts=%d", attempts), func(t *testing.T) {
			client := &phaseClient{details: []eventDetail{{event: phaseEvent()}}}
			engine, assessments := newPhaseEngine(client, &phaseModel{})
			engine.patternTracker = NewPatternTracker(1)
			// An earlier event of the same pattern reaches the threshold.
			earlier := phaseEvent()
			engine.patternTracker.CheckAndTrack(Event{
				EventID: "earlier", ObjectType: earlier.ObjectType, TimeKind: earlier.TimeKind,
				Title: earlier.Title, Entity: earlier.Entity, Score: earlier.Score,
			})

			err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "event", Attempts: attempts})
			skipped := hasThinkingEntry(engine, PhaseSkipping, "Skipping repetitive pattern")
			if attempts == 0 {
				if !errors.Is(err, errTodoSkipped) || !skipped || !engine.state.IsEventProcessed("event") {
					t.Fatalf("investigateEvent() error = %v, skip traced %t; want the repeated pattern skipped and processed", err, skipped)
				}
				if calls := engine.state.GetStats().LLMCalls; calls != 0 || len(*assessments) != 0 {
					t.Fatalf("LLM calls = %d, assessments = %d; want the model never asked", calls, len(*assessments))
				}
				return
			}
			// A retry is another attempt at the same event, not another occurrence.
			if err != nil || skipped {
				t.Fatalf("investigateEvent() error = %v, skip traced %t; want the retry analyzed", err, skipped)
			}
			if calls := engine.state.GetStats().LLMCalls; calls != 2 || len(client.tagsAdded) != 1 {
				t.Fatalf("LLM calls = %d, tags = %v; want the retry analyzed and written", calls, client.tagsAdded)
			}
		})
	}
}

// failingBundleClient fails every atomic score-shadow annotation bundle.
type failingBundleClient struct {
	*scoreShadowForensicClient
	err error
}

func (c *failingBundleClient) ApplyAgentAnnotationBundle(context.Context, string, []string, string, bool, string, mcpclient.AnnotationProvenance) error {
	return c.err
}

func TestInvestigateEventScoreShadowChildWrites(t *testing.T) {
	event := mcpclient.Event{
		EventID: "event", ObjectType: "process", Title: "candidate", Entity: "candidate.exe",
		Score: 0, TimeKind: "UNTIMED", TsPrecision: "none",
	}
	relationship := "same source log access.log as seed seed; line distance 2"
	tests := []struct {
		name        string
		outcome     AssessmentWriteOutcome
		maxActions  int
		bundleErr   error
		wantErr     string
		wantIs      error
		wantBundles int
		wantTrace   string
	}{
		{name: "written", outcome: AssessmentWriteOutcome{MaterialChange: true}, wantBundles: 1},
		{
			name: "corroboration only", outcome: AssessmentWriteOutcome{Recorded: true},
			wantTrace: "Equivalent AI narrative skipped",
		},
		{
			name: "no action budget left", outcome: AssessmentWriteOutcome{MaterialChange: true}, maxActions: 1,
			wantErr: "limit reached: max actions (1)", wantIs: ErrLimitReached,
		},
		{
			name: "bundle fails", outcome: AssessmentWriteOutcome{MaterialChange: true},
			bundleErr: errors.New("bundle store unavailable"),
			wantErr:   "apply atomic score-shadow annotations: bundle store unavailable",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			inner := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"event": event}}
			var client forensicClient = inner
			if test.bundleErr != nil {
				client = &failingBundleClient{scoreShadowForensicClient: inner, err: test.bundleErr}
			}
			engine := newScoreShadowTestEngine(client)
			engine.llmClient = &lineageRecordingLLM{
				analysis: &llm.Analysis{
					Summary: "candidate assessment", Severity: "medium", Disposition: "suspicious", Confidence: 0.9,
					Correlation: &llm.CorrelationAssessment{
						Verdict: "verified", SeedEventID: "seed", ParentEventID: "parent",
						RelationType: scoreShadowRelationSameSourceLog, EvidenceEventIDs: []string{"seed", "parent", "event"},
						Relationship: relationship,
					},
				},
				actionPlan: &llm.ActionPlan{Actions: []llm.Action{
					{Type: "tag", EventID: "event", Value: "score-shadow-related"},
					{Type: "comment", EventID: "event", Value: "Verified correlated activity."},
				}},
			}
			if test.maxActions > 0 {
				engine.limits.maxActions = test.maxActions
			}
			engine.assessmentRecorder = func(context.Context, EventAssessment) (AssessmentWriteOutcome, error) {
				return test.outcome, nil
			}
			var todo TodoItem
			todo.ID = "todo"
			todo.Type = "investigate"
			todo.EventID = "event"
			todo.Depth = 1
			todo.SeedEventID = "seed"
			todo.ParentEventID = "parent"
			todo.Relationship = relationship
			todo.CandidateFamily = "discovery"
			todo.RelationType = scoreShadowRelationSameSourceLog
			todo.EvidenceEventIDs = []string{"seed", "parent", "event"}

			err := engine.investigateEvent(context.Background(), &todo)
			switch {
			case test.wantErr == "" && err != nil:
				t.Fatalf("investigateEvent() error = %v, want nil", err)
			case test.wantErr != "" && (err == nil || err.Error() != test.wantErr):
				t.Fatalf("investigateEvent() error = %v, want %q", err, test.wantErr)
			case test.wantIs != nil && !errors.Is(err, test.wantIs):
				t.Fatalf("investigateEvent() error = %v, want it to wrap %v", err, test.wantIs)
			}
			if len(inner.bundleProvenance) != test.wantBundles || len(inner.tagsAdded) != test.wantBundles {
				t.Fatalf("bundles = %d, tags = %v; want %d bundles", len(inner.bundleProvenance), inner.tagsAdded, test.wantBundles)
			}
			if got := engine.state.IsEventProcessed("event"); got != (test.wantErr == "") {
				t.Fatalf("event processed = %t, want %t", got, test.wantErr == "")
			}
			if test.wantTrace != "" && !hasThinkingEntry(engine, PhaseSkipping, test.wantTrace) {
				t.Fatalf("no trace entry %q: %+v", test.wantTrace, engine.thinkingLog.GetAll())
			}
		})
	}
}
