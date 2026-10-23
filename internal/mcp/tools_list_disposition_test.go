package mcp

import (
	"encoding/json"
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
