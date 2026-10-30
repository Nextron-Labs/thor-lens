package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// contextFailureClient serves the analyzed event and fails the configured
// context queries, as an MCP endpoint does when the case is deactivated or a
// request times out under load.
type contextFailureClient struct {
	event       mcpclient.Event
	related     []mcpclient.Event
	temporalErr error
	relatedErr  error
	logLineErr  error
}

func (c *contextFailureClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *contextFailureClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (c *contextFailureClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	if eventID != c.event.EventID {
		return nil, fmt.Errorf("get_event returned no event for %q", eventID)
	}
	event := c.event
	return &event, nil
}

func (c *contextFailureClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	if c.temporalErr != nil {
		return nil, c.temporalErr
	}
	return nil, nil
}

func (c *contextFailureClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	if c.relatedErr != nil {
		return nil, c.relatedErr
	}
	return c.related, nil
}

func (c *contextFailureClient) GetLogLineNeighborhood(context.Context, string, int, int) (*mcpclient.LogLineNeighborhoodResult, error) {
	if c.logLineErr != nil {
		return nil, c.logLineErr
	}
	return &mcpclient.LogLineNeighborhoodResult{}, nil
}

func (c *contextFailureClient) AddTag(context.Context, string, string, string) error { return nil }
func (c *contextFailureClient) AddComment(context.Context, string, string) error     { return nil }
func (c *contextFailureClient) SetBookmark(context.Context, string, bool) error      { return nil }

func timedContextGapFinding() mcpclient.Event {
	return mcpclient.Event{
		EventID: "finding", Hostname: "HOST-A", ObjectType: "file",
		Title: "Suspicious service binary", Entity: `C:\ProgramData\svc.exe`, Score: 80,
		Timestamp: time.Date(2026, 1, 13, 9, 17, 0, 0, time.UTC), TimeKind: "CREATED", TsPrecision: "second",
	}
}

// newContextGapEngine answers every analysis with the benign "nothing found"
// verdict that a model tends to write for an empty neighborhood.
func newContextGapEngine(client forensicClient, recorder AssessmentRecorder) (*Engine, *redactionRecordingModel) {
	model := &redactionRecordingModel{assessmentVerdictModel: assessmentVerdictModel{
		analysis: &llm.Analysis{
			Summary: "No related activity found", Severity: "low", Disposition: "benign", Confidence: 0.9,
		},
		plan: &llm.ActionPlan{},
	}}
	engine := newLoopTestEngine(NewInvestigationState("run-gaps", "gap-scenario", "Review findings", nil))
	engine.mcpClient = client
	engine.llmClient = model
	engine.assessmentRecorder = recorder
	engine.scenario = &scenario.Scenario{ID: "gap-scenario", Version: "1.0", Mission: "Review findings"}
	return engine, model
}

func contextErrorEntries(engine *Engine, eventID string) []ThinkingEntry {
	var entries []ThinkingEntry
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Phase == PhaseError && entry.EventID == eventID {
			entries = append(entries, entry)
		}
	}
	return entries
}

func TestAllContextQueriesFailingRetriesTheTodoInsteadOfPersistingAVerdict(t *testing.T) {
	queryErr := errors.New("MCP active case changed; reconnect before retrying")
	client := &contextFailureClient{event: timedContextGapFinding(), temporalErr: queryErr, relatedErr: queryErr}
	var assessments []EventAssessment
	engine, _ := newContextGapEngine(client, func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
		assessments = append(assessments, assessment)
		return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
	})
	if !engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "finding", Description: "investigate finding", Priority: 1}) {
		t.Fatal("AddTodo() rejected the todo")
	}

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}

	if len(assessments) != 0 {
		t.Fatalf("persisted %d assessment(s), first verdict %q %q, although every context query failed",
			len(assessments), assessments[0].Verdict, assessments[0].Summary)
	}
	if calls := engine.state.GetStats().LLMCalls; calls != 0 {
		t.Fatalf("model calls = %d, want 0 without any context evidence", calls)
	}
	if progress := engine.state.GetProgress(); progress.Failed != 1 || progress.Processed != 0 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want the todo failed after its retries", progress)
	}
	// Two failed context queries (temporal and related) on each attempt.
	entries := contextErrorEntries(engine, "finding")
	if len(entries) != 2*maxTodoAttempts {
		t.Fatalf("context error trace entries = %d, want %d; trace = %#v", len(entries), 2*maxTodoAttempts, engine.thinkingLog.GetAll())
	}
	for _, entry := range entries {
		if !strings.Contains(entry.Details, queryErr.Error()) {
			t.Fatalf("context error entry does not carry the query error: %#v", entry)
		}
	}
}

func TestPartialContextFailureIsTracedAndShownToTheModel(t *testing.T) {
	for _, redact := range []bool{false, true} {
		t.Run(fmt.Sprintf("redaction=%t", redact), func(t *testing.T) {
			queryErr := errors.New("MCP error (status 504): gateway timeout from HOST-A at 192.0.2.8")
			client := &contextFailureClient{
				event:       timedContextGapFinding(),
				temporalErr: queryErr,
				related: []mcpclient.Event{{
					EventID: "linked", ObjectType: "file", Title: "Linked artifact", TimeKind: "UNTIMED", TsPrecision: "none",
				}},
			}
			var assessments []EventAssessment
			engine, model := newContextGapEngine(client, func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
				assessments = append(assessments, assessment)
				return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
			})
			engine.config = &agentconfig.Config{}
			engine.config.Safety.Redaction = agentconfig.RedactionConfig{StripHostnames: redact, StripIPs: redact}

			if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
				t.Fatalf("investigateEvent() error = %v, want the surviving context analyzed", err)
			}
			if len(model.context) != 1 || model.context[0].EventID != "linked" || len(assessments) != 1 {
				t.Fatalf("model context = %#v, assessments = %d; want the linked event analyzed once", model.context, len(assessments))
			}

			for name, sent := range map[string]llm.EventData{"analyze": model.analyzed, "decide": model.decided} {
				payload, err := json.Marshal(sent)
				if err != nil {
					t.Fatal(err)
				}
				var visible struct {
					Investigation struct {
						EvidenceGaps []string `json:"evidence_gaps"`
					} `json:"investigation_context"`
				}
				if err := json.Unmarshal(payload, &visible); err != nil {
					t.Fatal(err)
				}
				gaps := visible.Investigation.EvidenceGaps
				if len(gaps) != 1 || !strings.Contains(gaps[0], "temporal") || !strings.Contains(gaps[0], "504") {
					t.Fatalf("%s request evidence_gaps = %#v, want the failed temporal query; payload %s", name, gaps, payload)
				}
				for _, secret := range []string{"HOST-A", "192.0.2.8"} {
					if strings.Contains(gaps[0], secret) == redact {
						t.Fatalf("%s request redaction=%t: gap %q, unexpected presence of %q", name, redact, gaps[0], secret)
					}
				}
			}

			entries := contextErrorEntries(engine, "finding")
			if len(entries) != 1 || entries[0].TodoID != "todo" || !strings.Contains(entries[0].Details, queryErr.Error()) {
				t.Fatalf("context error trace = %#v, want one entry for the failed temporal query", entries)
			}
		})
	}
}

// An untimed log line has no temporal window: when its source-log
// neighborhood cannot be retrieved, the linked context is still analyzed and
// the model is told which evidence is missing.
func TestFailedLogLineNeighborhoodIsTracedAndShownToTheModel(t *testing.T) {
	queryErr := errors.New("MCP error (status 504): gateway timeout")
	client := &contextFailureClient{
		event: mcpclient.Event{
			EventID: "finding", ObjectType: "log line", Title: "Suspicious request",
			Entity: "/var/log/apache2/access.log", Score: 80, TimeKind: "UNTIMED", TsPrecision: "none", LineIndex: 500,
		},
		logLineErr: queryErr,
		related: []mcpclient.Event{{
			EventID: "linked", ObjectType: "file", Title: "Linked artifact", TimeKind: "UNTIMED", TsPrecision: "none",
		}},
	}
	engine, model := newContextGapEngine(client, nil)

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v, want the linked context analyzed", err)
	}
	if len(model.context) != 1 || model.context[0].EventID != "linked" {
		t.Fatalf("model context = %#v, want the linked event", model.context)
	}
	for name, sent := range map[string]llm.EventData{"analyze": model.analyzed, "decide": model.decided} {
		gaps := modelVisibleGaps(t, sent)
		if len(gaps) != 1 || !strings.HasPrefix(gaps[0], "neighboring source log lines could not be retrieved: ") ||
			!strings.Contains(gaps[0], "504") {
			t.Fatalf("%s request evidence_gaps = %#v, want the failed log-line neighborhood", name, gaps)
		}
	}
	entries := contextErrorEntries(engine, "finding")
	if len(entries) != 1 || entries[0].ToolName != "get_log_line_neighborhood" || entries[0].TodoID != "todo" ||
		entries[0].Details != queryErr.Error() {
		t.Fatalf("context error trace = %#v, want one entry for the failed log-line neighborhood", entries)
	}
}
