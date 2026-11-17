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

func TestOverBudgetPrimaryKeepsItsReasonsAndTellsTheModelWhatWasOmitted(t *testing.T) {
	primary := untimedBudgetEvent("finding", "Suspicious service binary")
	primary.RawObject = largeRawObject()
	primary.RawReasons = `[{"message":"matched rule"}]`
	engine, model := newEvidenceBudgetEngine(primary, nil, 500, 10)

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if model.analyzed.Reasons == nil || len(model.analyzed.Details) == 0 || len(model.analyzed.Details) >= 40 {
		t.Fatalf("model saw %d of 40 detail fields and reasons %#v, want the reasons and the fields that fit", len(model.analyzed.Details), model.analyzed.Reasons)
	}
	if notes := modelVisibleNotes(t, model.analyzed); !hasNote(notes, "details", "of 40 fields omitted") {
		t.Fatalf("evidence_notes = %#v, want a note that detail fields were omitted", notes)
	}
	if size, maxBytes := encodedSize(model.analyzed), 500*charsPerTokenEstimate; size > maxBytes {
		t.Fatalf("model input = %d bytes, budget %d", size, maxBytes)
	}
}

// evidenceBudgetSteps are the documented steps that fit an over-budget event,
// in order, by the start of the note each one leaves.
var evidenceBudgetSteps = []string{
	"existing comments:",
	"detail and reference values: long ones cut to 1024 bytes",
	"detail and reference values: long ones cut to 256 bytes",
	"references: 5 of",
	"references: omitted",
	"details:",
	"reasons: long values cut",
	"reasons: omitted",
}

// budgetSteps returns the step index of each note, in note order, and fails
// on a note that names no step.
func budgetSteps(t *testing.T, notes []string) []int {
	t.Helper()
	var steps []int
	for _, note := range notes {
		if strings.HasPrefix(note, "surrounding context shows") {
			continue
		}
		step := -1
		for index, prefix := range evidenceBudgetSteps {
			if strings.HasPrefix(note, prefix) {
				step = index
			}
		}
		if step < 0 {
			t.Fatalf("evidence note %q names no budget step", note)
		}
		steps = append(steps, step)
	}
	return steps
}

// paddedFinding is a process finding whose key fields are small and whose ten
// padding fields hold 3000 bytes each, with three THOR reasons and thirty
// references.
func paddedFinding() mcpclient.Event {
	event := untimedBudgetEvent("finding", "Suspicious process")
	fields := []string{
		`"command":"C:\\ProgramData\\upd.exe -enc SQBFAFgA"`,
		`"image":{"path":"C:\\ProgramData\\upd.exe","hashes":{"sha256":"4d42711b63f90ff9af3d6c8e4edb3ff08cab6fe5131d9a43f4d10d1ca51f7378"}}`,
	}
	for index := range 10 {
		fields = append(fields, fmt.Sprintf(`"pad_%02d":"%s"`, index, strings.Repeat("A", 3000)))
	}
	event.RawObject = "{" + strings.Join(fields, ",") + "}"
	event.RawReasons = `[{"summary":"YARA rule HKTL_Mimikatz_Jul22 matches","signature":{"rule_name":"HKTL_Mimikatz_Jul22","score":80}},` +
		`{"summary":"Filename IOC ProgramData upd.exe","signature":{"rule_name":"SUSP_ProgramData_Exe","score":60}},` +
		`{"summary":"Encoded PowerShell command","signature":{"rule_name":"SUSP_PS_Enc","score":70}}]`
	references := make([]string, 0, 30)
	for index := range 30 {
		references = append(references, fmt.Sprintf(`{"target_id":"File:C:\\ProgramData\\dep-%02d.dll","relation_name":"loads"}`, index))
	}
	event.RawReferences = "[" + strings.Join(references, ",") + "]"
	return event
}

// Padding an artefact must not blind the model: the long values are cut
// first, and the reasons, references, hashes and command stay.
func TestOverBudgetPrimaryCutsPaddingBeforeEvidence(t *testing.T) {
	engine, model := newEvidenceBudgetEngine(paddedFinding(), nil, 2000, 10)
	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	sent, _ := json.Marshal(model.analyzed)
	for _, kept := range []string{"HKTL_Mimikatz_Jul22", "SUSP_ProgramData_Exe", "SUSP_PS_Enc", "dep-29.dll", "upd.exe -enc SQBFAFgA",
		"4d42711b63f90ff9af3d6c8e4edb3ff08cab6fe5131d9a43f4d10d1ca51f7378", `"pad_09":"AAAA`} {
		if !strings.Contains(string(sent), kept) {
			t.Errorf("model input lost %q: %.400s", kept, sent)
		}
	}
	if steps := budgetSteps(t, modelVisibleNotes(t, model.analyzed)); fmt.Sprint(steps) != "[1 2]" {
		t.Errorf("budget steps = %v (%q), want the long values cut to 1024 and then 256 bytes only", steps, model.analyzed.EvidenceNotes)
	}
	if size := encodedSize(model.analyzed); size > 2000*charsPerTokenEstimate {
		t.Errorf("model input = %d bytes, budget %d", size, 2000*charsPerTokenEstimate)
	}
}

// Whatever the budget, the steps run in their documented order and the THOR
// reasons are the last evidence to go.
func TestOverBudgetPrimaryDegradesInOrderAndKeepsReasonsLongest(t *testing.T) {
	for _, maxTokens := range []int{8000, 2000, 1200, 600, 300, 150} {
		t.Run(fmt.Sprint(maxTokens), func(t *testing.T) {
			engine, model := newEvidenceBudgetEngine(paddedFinding(), nil, maxTokens, 10)
			if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			steps := budgetSteps(t, modelVisibleNotes(t, model.analyzed))
			for index := 1; index < len(steps); index++ {
				if steps[index] <= steps[index-1] {
					t.Fatalf("budget steps = %v (%q), want them in the documented order", steps, model.analyzed.EvidenceNotes)
				}
			}
			reasonsCut := len(steps) > 0 && steps[len(steps)-1] >= 6
			if reasonsCut && (len(model.analyzed.Details) > 0 || model.analyzed.References != nil) {
				t.Fatalf("reasons were cut while %d detail fields and references %v remained", len(model.analyzed.Details), model.analyzed.References != nil)
			}
			if !reasonsCut {
				if reasons, _ := json.Marshal(model.analyzed.Reasons); strings.Count(string(reasons), "rule_name") != 3 {
					t.Fatalf("reasons = %s, want all three while other evidence could be cut", reasons)
				}
			}
		})
	}
}

// Annotations are budgeted before the evidence: existing comments take at
// most a share of the budget, so they cannot crowd out the event's details
// and reasons.
func TestAnnotationsAreBudgetedBeforeTheEvidence(t *testing.T) {
	primary := untimedBudgetEvent("finding", "Suspicious service binary")
	primary.RawReasons = `[{"summary":"YARA rule HKTL_Mimikatz_Jul22 matches"}]`
	for index := range 20 {
		primary.Comments = append(primary.Comments, mcpclient.Comment{
			ID: int64(index + 1), Comment: fmt.Sprintf("note %02d %s", index, strings.Repeat("c", 1990)), Category: "human",
		})
	}
	engine, model := newEvidenceBudgetEngine(primary, nil, 8000, 10)
	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	if model.analyzed.Details == nil || model.analyzed.Reasons == nil {
		t.Fatalf("details %v and reasons %v were dropped for the comments", model.analyzed.Details != nil, model.analyzed.Reasons != nil)
	}
	annotations := model.analyzed.Annotations
	if annotations == nil || annotations.OmittedCommentCount == 0 || len(annotations.Comments)+annotations.OmittedCommentCount != 20 {
		t.Fatalf("annotations = %+v, want the comments that fit and the rest counted", annotations)
	}
	if last := annotations.Comments[len(annotations.Comments)-1].Text; !strings.HasPrefix(last, "note 19 ") {
		t.Fatalf("last comment kept = %.10q, want the newest ones kept", last)
	}
	if size := encodedSize(model.analyzed); size > 8000*charsPerTokenEstimate {
		t.Fatalf("model input = %d bytes, budget %d", size, 8000*charsPerTokenEstimate)
	}
}

func TestEvidenceTrimmingIsRecordedInTheTrace(t *testing.T) {
	engine, _ := newEvidenceBudgetEngine(paddedFinding(), nil, 2000, 10)
	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.EventID == "finding" && strings.Contains(entry.Details, "cut to 256 bytes") && strings.Contains(entry.Details, "reasons kept") {
			return
		}
	}
	t.Fatalf("trace = %+v, want an entry that names what was cut and that the reasons were kept", engine.thinkingLog.GetAll())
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
	if len(result) != 1 || result[0].EventID != "seed" || len(result[0].Details) >= 40 {
		t.Fatalf("lineage context = %#v, want the seed with the detail fields that fit", result)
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
