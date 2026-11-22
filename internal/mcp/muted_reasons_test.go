package mcp

import (
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// A rule the analyst muted for the case does not count for an MCP client
// either: the tools return and filter by the score of the reasons that are
// left, and the detail of an event names the score THOR gave it.
func TestToolsReturnTheScoresWithoutMutedRules(t *testing.T) {
	reason := func(kind, rule string, score string) string {
		return `{"type":"reason","summary":"` + kind + ` matched","signature":{"kind":"` + kind + `","rule_name":"` + rule + `","score":` + score + `},"matched":null}`
	}
	handler := newContractHandlerFromContent(t, strings.Join([]string{
		`{"id":"noisy-file","object":{"type":"file","path":"C:\\Windows\\WinSxS\\a.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":[` + reason("Sigma Rule", "WinSxS Executable File Creation", "50") + `],"references":null}`,
		`{"id":"shell-file","object":{"type":"file","path":"C:\\x\\shell.exe"},"timestamps":{"CREATED":"2026-08-03T18:01:00Z"},"reasons":[` + reason("YARA Rule", "SUSP_Shell", "70") + `,` + reason("Sigma Rule", "WinSxS Executable File Creation", "50") + `],"references":null}`,
	}, "\n")+"\n", "")
	noisyID, shellID := eventIDForObject(t, handler, "noisy-file"), eventIDForObject(t, handler, "shell-file")

	scored := func() int {
		t.Helper()
		var response struct {
			Count int `json:"count"`
		}
		result, err := callTool(handler, "get_high_score_events", map[string]any{"min_score": 40})
		decodeToolResult(t, mustCall(t, result, err), &response)
		return response.Count
	}
	detail := func(eventID string) EventDetailResponse {
		t.Helper()
		var response EventDetailResponse
		result, err := callTool(handler, "get_event", map[string]any{"event_id": eventID})
		decodeToolResult(t, mustCall(t, result, err), &response)
		return response
	}
	if got := scored(); got != 2 {
		t.Fatalf("events from the score 40 = %d, want both", got)
	}
	if event := detail(shellID); event.Score != 77 || event.ThorScore != nil {
		t.Fatalf("detail without a muted rule: score %g, THOR %v", event.Score, event.ThorScore)
	}

	if _, err := handler.query.SetMutedReasons(t.Context(), []storage.MutedReason{{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation"}}); err != nil {
		t.Fatalf("SetMutedReasons() error = %v", err)
	}
	if got := scored(); got != 1 {
		t.Fatalf("events from the score 40 with the rule muted = %d, want the YARA match alone", got)
	}
	if event := detail(shellID); event.Score != 70 || event.ThorScore == nil || *event.ThorScore != 77 {
		t.Fatalf("detail with the rule muted: score %g, THOR %v", event.Score, event.ThorScore)
	}
	// The event that lost its score is still there, with its reason.
	if event := detail(noisyID); event.Score != 0 || event.ThorScore == nil || *event.ThorScore != 50 || !strings.Contains(event.RawReasons, "WinSxS Executable File Creation") {
		t.Fatalf("detail of the event without a score = %+v", event)
	}
}
