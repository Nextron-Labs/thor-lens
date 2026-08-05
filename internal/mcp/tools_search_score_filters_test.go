package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestSearchEventsSupportsMaxScoreZeroAndUntimedEvidence(t *testing.T) {
	auditLines := []string{
		`{"id":"timed-zero","object":{"type":"process","name":"cmd.exe","command_line":"cmd.exe /c whoami"},"timestamps":{"STARTED":"2026-08-03T18:48:00Z"},"reasons":null,"references":null}`,
		`{"id":"timed-five","object":{"type":"process","name":"cmd.exe","command_line":"cmd.exe /c hostname"},"timestamps":{"STARTED":"2026-08-03T18:48:01Z"},"reasons":[{"signature":{"score":5}}],"references":null}`,
		`{"id":"untimed-zero","object":{"type":"log line","line_index":712,"line":"cmd.exe /c whoami"},"timestamps":{},"reasons":null,"references":[{"target_id":"File:C:\\access.log","relation_name":"origin"}]}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")

	var response struct {
		Events []EventResponse `json:"events"`
		Count  int             `json:"count"`
	}
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"query":           "cmd.exe",
		"from":            "2026-08-03T18:47:00Z",
		"to":              "2026-08-03T18:49:00Z",
		"max_score":       0,
		"include_untimed": true,
		"limit":           10,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)
	if response.Count != 2 || len(response.Events) != 2 {
		t.Fatalf("events = %#v, want timed and untimed score-zero matches", response.Events)
	}
	if response.Events[0].ObjectID != "timed-zero" || response.Events[1].ObjectID != "untimed-zero" {
		t.Fatalf("event order/IDs = %#v", objectIDs(response.Events))
	}
}

func TestSearchEventsRejectsInvertedScoreRange(t *testing.T) {
	auditLine := `{"id":"event","object":{"type":"file","path":"C:\\case\\file.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}`
	handler := newContractHandlerFromContent(t, auditLine+"\n", "")

	var response map[string]any
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"min_score": 50,
		"max_score": 10,
	}))
	decodeToolError(t, mustCall(t, result, err), &response)
	if response["error"] != "min_score must be less than or equal to max_score" {
		t.Fatalf("error = %#v", response)
	}
}

func TestSearchEventsMatchesOriginSourcePath(t *testing.T) {
	auditLines := []string{
		`{"id":"trace-start-line","object":{"type":"log line","line_index":5,"line":"Process started. PID 3596."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\ad.trace","relation_name":"origin","relation_type":"derived from"}]}`,
		`{"id":"trace-line","object":{"type":"log line","line_index":14,"line":"Installation cancelled. Invalid parameters."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\ad.trace","relation_name":"origin","relation_type":"derived from"}]}`,
		`{"id":"other-line","object":{"type":"log line","line_index":1,"line":"unrelated"},"timestamps":{},"reasons":null,"references":[{"target_id":"File:C:\\xampp\\apache\\logs\\access.log","relation_name":"origin","relation_type":"derived from"}]}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")

	var response struct {
		Events []EventResponse `json:"events"`
		Count  int             `json:"count"`
	}
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"query":           "ad.trace",
		"object_type":     "log line",
		"max_score":       0,
		"include_untimed": true,
		"limit":           10,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)
	seen := make(map[string]bool, len(response.Events))
	for _, event := range response.Events {
		seen[event.ObjectID] = true
	}
	if response.Count != 2 || len(response.Events) != 2 || !seen["trace-start-line"] || !seen["trace-line"] {
		t.Fatalf("events = %#v, want both log lines from matching origin reference", response.Events)
	}
}
