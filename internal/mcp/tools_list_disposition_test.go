package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// TestListRowsCarryTheHumanCaseDisposition pins that a list row shows an
// analyst's dismissal the same way get_event does, so a client working from
// search results does not treat a dismissed event as open.
func TestListRowsCarryTheHumanCaseDisposition(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	if _, err := handler.annotations.DismissCaseEvent(fileID, storage.CaseDispositionReasonFalsePositive, "Validated software component"); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		tool string
		args map[string]any
	}{
		{"search_events", map[string]any{}},
		{"get_high_score_events", map[string]any{"min_score": 1}},
	} {
		result := dispatchTool(t, handler, test.tool, test.args)
		if result.IsError {
			t.Fatalf("%s: %s", test.tool, result.Text)
		}
		var page struct {
			Events []EventResponse `json:"events"`
		}
		if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
			t.Fatalf("%s: decode %q: %v", test.tool, result.Text, err)
		}
		found := false
		for _, event := range page.Events {
			if event.EventID != fileID {
				if event.CaseDisposition != nil {
					t.Errorf("%s: undismissed event %s has disposition %#v", test.tool, event.EventID, event.CaseDisposition)
				}
				continue
			}
			found = true
			disposition := event.CaseDisposition
			if disposition == nil || disposition.Status != storage.CaseDispositionDismissed || disposition.Reason != storage.CaseDispositionReasonFalsePositive {
				t.Errorf("%s: dismissed event %s has disposition %#v, want dismissed as %s", test.tool, fileID, disposition, storage.CaseDispositionReasonFalsePositive)
			}
		}
		if !found {
			t.Fatalf("%s: dismissed event %s is not listed: %s", test.tool, fileID, result.Text)
		}
	}
}

// An analyst's confirmation reaches an MCP client as the same
// case_disposition, and unlike a dismissal it leaves the event open to agent
// annotations. No tool sets a disposition.
func TestConfirmedCaseDispositionReachesAgentsAndAllowsAnnotations(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	if _, err := handler.annotations.ConfirmCaseEvent(fileID, storage.CaseConfirmationMalicious, "Beacon to known C2"); err != nil {
		t.Fatal(err)
	}

	result := dispatchTool(t, handler, "get_event", map[string]any{"event_id": fileID})
	if result.IsError {
		t.Fatalf("get_event: %s", result.Text)
	}
	var event struct {
		CaseDisposition *storage.CaseDisposition `json:"case_disposition"`
	}
	if err := json.Unmarshal([]byte(result.Text), &event); err != nil {
		t.Fatalf("decode get_event %q: %v", result.Text, err)
	}
	if got := event.CaseDisposition; got == nil || got.Status != storage.CaseDispositionConfirmed ||
		got.Reason != storage.CaseConfirmationMalicious || got.Note != "Beacon to known C2" {
		t.Fatalf("get_event case_disposition = %#v, want the confirmation", got)
	}

	for _, call := range []toolCall{
		{"add_tag", map[string]any{"event_id": fileID, "tag": "c2-beacon", "run_id": "run-1", "scenario_id": "case-review"}},
		{"add_comment", map[string]any{"event_id": fileID, "comment": "Same interval as the seed.", "run_id": "run-1", "scenario_id": "case-review"}},
	} {
		if result := dispatchTool(t, handler, call.tool, call.args); result.IsError {
			t.Fatalf("%s on a confirmed event: %s", call.tool, result.Text)
		}
	}
	for tool := range handler.server.ListTools() {
		if strings.Contains(tool, "disposition") || strings.Contains(tool, "dismiss") || strings.Contains(tool, "confirm") {
			t.Fatalf("MCP tool %q could set a human case disposition", tool)
		}
	}
}
