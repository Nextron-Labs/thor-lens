package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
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
