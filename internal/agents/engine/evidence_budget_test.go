package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// newEvidenceBudgetEngine analyzes primary with related as its linked context
// under the given evidence limits and records what the model receives.
func newEvidenceBudgetEngine(primary mcpclient.Event, related []mcpclient.Event, maxTokens, maxEvents int) (*Engine, *redactionRecordingModel) {
	engine, model := newContextGapEngine(&contextFailureClient{event: primary, related: related}, nil)
	engine.config = &agentconfig.Config{}
	engine.config.DefaultLimits.MaxContextTokens = maxTokens
	engine.config.DefaultLimits.MaxEventsPerExpansion = maxEvents
	return engine, model
}

func untimedBudgetEvent(eventID, title string) mcpclient.Event {
	return mcpclient.Event{
		EventID: eventID, ObjectType: "file", TimeKind: "UNTIMED", TsPrecision: "none",
		Title: title, Entity: `C:\ProgramData\` + eventID + `.exe`, Score: 40,
		RawObject: fmt.Sprintf(`{"type":"file","path":"C:\\ProgramData\\%s.exe","size":4096}`, eventID),
	}
}

func budgetContextEvents(count int) []mcpclient.Event {
	events := make([]mcpclient.Event, 0, count)
	for index := range count {
		events = append(events, untimedBudgetEvent(fmt.Sprintf("context-%02d", index), "Linked artifact "+strings.Repeat("x", 80)))
	}
	return events
}

func TestEvidenceBudgetCoversTheInvestigationContextSentToTheModel(t *testing.T) {
	engine, model := newEvidenceBudgetEngine(untimedBudgetEvent("finding", "Suspicious service binary"), budgetContextEvents(30), 1000, 50)
	engine.state.Mission = strings.Repeat("Review persistence and lateral movement on the host. ", 30)

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if len(model.context) == 0 || model.analyzed.Investigation == nil {
		t.Fatalf("model input has %d context events and investigation %#v; the test needs both", len(model.context), model.analyzed.Investigation)
	}
	_, maxBytes := engine.evidenceLimits()
	sent := encodedSize(model.analyzed)
	for _, contextEvent := range model.context {
		sent += encodedSize(contextEvent)
	}
	if sent > maxBytes {
		t.Fatalf("model input = %d bytes (%d context events, investigation_context %d bytes), budget %d bytes",
			sent, len(model.context), encodedSize(model.analyzed.Investigation), maxBytes)
	}
}

// largeRawObject is a raw object of about 7 KB, more than a 500-token budget.
func largeRawObject() string {
	fields := make([]string, 0, 40)
	for index := range 40 {
		fields = append(fields, fmt.Sprintf(`"field_%02d":"%s"`, index, strings.Repeat("v", 160)))
	}
	return "{" + strings.Join(fields, ",") + "}"
}

// modelVisibleNotes decodes evidence_notes from the JSON the model receives.
func modelVisibleNotes(t *testing.T, data llm.EventData) []string {
	t.Helper()
	payload, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var visible struct {
		EvidenceNotes []string `json:"evidence_notes"`
	}
	if err := json.Unmarshal(payload, &visible); err != nil {
		t.Fatal(err)
	}
	return visible.EvidenceNotes
}

func hasNote(notes []string, parts ...string) bool {
	for _, note := range notes {
		matched := true
		for _, part := range parts {
			matched = matched && strings.Contains(note, part)
		}
		if matched {
			return true
		}
	}
	return false
}

func TestOverBudgetPrimaryTellsTheModelItsDetailsWereOmitted(t *testing.T) {
	primary := untimedBudgetEvent("finding", "Suspicious service binary")
	primary.RawObject = largeRawObject()
	primary.RawReasons = `[{"message":"matched rule"}]`
	engine, model := newEvidenceBudgetEngine(primary, nil, 500, 10)

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if model.analyzed.Details != nil || model.analyzed.Reasons != nil {
		t.Fatalf("over-budget details were sent: %#v", model.analyzed)
	}
	if notes := modelVisibleNotes(t, model.analyzed); !hasNote(notes, "details", "reasons", "omitted") {
		t.Fatalf("evidence_notes = %#v, want a note that details and reasons were omitted", notes)
	}
}

func TestOmittedContextIsCountedForTheModel(t *testing.T) {
	oversized := untimedBudgetEvent("oversized", "Oversized linked artifact")
	oversized.RawObject = largeRawObject()
	tests := []struct {
		name      string
		related   []mcpclient.Event
		maxTokens int
		maxEvents int
		want      string
	}{
		{name: "event cap", related: budgetContextEvents(30), maxTokens: 8000, maxEvents: 5, want: "5 of 30"},
		{name: "oversized event", related: append(budgetContextEvents(2), oversized), maxTokens: 1000, maxEvents: 10, want: "2 of 3"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine, model := newEvidenceBudgetEngine(untimedBudgetEvent("finding", "Suspicious service binary"), test.related, test.maxTokens, test.maxEvents)

			if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			if notes := modelVisibleNotes(t, model.analyzed); !hasNote(notes, test.want) {
				t.Fatalf("model saw %d context events, evidence_notes = %#v, want a note with %q", len(model.context), notes, test.want)
			}
		})
	}
}

func TestOversizedLineageEvidenceTellsTheModelItsDetailsWereOmitted(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.config = &agentconfig.Config{}
	engine.config.DefaultLimits.MaxEventsPerExpansion = 3
	engine.config.DefaultLimits.MaxContextTokens = 500
	seed := untimedBudgetEvent("seed", "seed command")
	seed.RawObject = largeRawObject()
	engine.eventCache["seed"] = seed

	result := engine.ensureLineageEvidence(llm.EventData{EventID: "child"}, nil, &TodoItem{EventID: "child", Lineage: Lineage{SeedEventID: "seed"}, Depth: 1})
	if len(result) != 1 || result[0].EventID != "seed" || result[0].Details != nil {
		t.Fatalf("lineage context = %#v, want the seed without its details", result)
	}
	if notes := modelVisibleNotes(t, result[0]); !hasNote(notes, "details", "omitted") {
		t.Fatalf("seed evidence_notes = %#v, want a note that its details were omitted", notes)
	}
}

func TestExistingTagsBeyondTheCapAreCounted(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	event := &mcpclient.Event{EventID: "finding"}
	for index := range maxAnnotationTags + 3 {
		event.Tags = append(event.Tags, mcpclient.Tag{Name: fmt.Sprintf("tag-%02d", index), Category: "human"})
	}

	payload, err := json.Marshal(engine.prepareEventData(event).Annotations)
	if err != nil {
		t.Fatal(err)
	}
	var visible struct {
		Tags    []json.RawMessage `json:"tags"`
		Omitted int               `json:"omitted_tag_count"`
	}
	if err := json.Unmarshal(payload, &visible); err != nil {
		t.Fatal(err)
	}
	if len(visible.Tags) != maxAnnotationTags || visible.Omitted != 3 {
		t.Fatalf("model saw %d tags and omitted_tag_count %d, want %d and 3: %s", len(visible.Tags), visible.Omitted, maxAnnotationTags, payload)
	}
}
