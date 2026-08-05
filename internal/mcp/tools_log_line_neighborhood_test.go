package mcp

import (
	"context"
	"strings"
	"testing"
)

type logLineNeighborhoodToolResponse struct {
	Pivot struct {
		EventID       string   `json:"event_id"`
		TimeKind      string   `json:"time_kind"`
		LineIndex     int64    `json:"line_index"`
		Line          string   `json:"line"`
		OriginIDs     []string `json:"origin_ids"`
		RawReferences string   `json:"raw_references"`
	} `json:"pivot"`
	Events       []logLineNeighborhoodEventResponse `json:"events"`
	Count        int                                `json:"count"`
	Total        int64                              `json:"total"`
	HasMore      bool                               `json:"has_more"`
	Radius       int                                `json:"radius"`
	IncludePivot bool                               `json:"include_pivot"`
	Ordering     string                             `json:"ordering"`
}

func TestGetLogLineNeighborhoodReturnsUntimedLinesWithCorrelationMetadata(t *testing.T) {
	origin := `[{"target_id":"File:C:\\xampp\\apache\\logs\\access.log","relation_name":"origin","relation_type":"derived from"}]`
	auditLines := []string{
		`{"id":"line-710","object":{"type":"log line","line_index":710,"line":"GET /index.php"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-711","object":{"type":"log line","line_index":711,"line":"GET /wp2shell.php?cmd=whoami"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-712","object":{"type":"log line","line_index":712,"line":"GET /wp2shell.php?cmd=hostname"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"same-index","object":{"type":"log line","line_index":711,"line":"duplicate source line"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"other-origin","object":{"type":"log line","line_index":711,"line":"must not match"},"timestamps":{},"reasons":null,"references":[{"target_id":"File:C:\\other.log","relation_name":"origin"}]}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")
	pivotID := eventIDForObject(t, handler, "line-711")

	var response logLineNeighborhoodToolResponse
	result, err := handler.handleGetLogLineNeighborhood(context.Background(), callArgs(map[string]any{
		"event_id": pivotID,
		"radius":   1,
		"limit":    10,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)

	if response.Pivot.EventID != pivotID || response.Pivot.LineIndex != 711 || response.Pivot.Line != "GET /wp2shell.php?cmd=whoami" {
		t.Fatalf("pivot = %#v", response.Pivot)
	}
	if len(response.Pivot.OriginIDs) != 1 || response.Pivot.OriginIDs[0] != `file:c:\xampp\apache\logs\access.log` {
		t.Fatalf("pivot origin IDs = %#v", response.Pivot.OriginIDs)
	}
	if response.Count != 3 || response.Total != 3 || response.HasMore || response.Radius != 1 || response.IncludePivot {
		t.Fatalf("result metadata = %#v", response)
	}
	if response.Ordering != "line_distance,line_index,event_id" {
		t.Fatalf("ordering = %q", response.Ordering)
	}

	// A separate event at the same line index sorts first, followed by the
	// previous and next source lines at equal distance.
	wantObjects := []string{"same-index", "line-710", "line-712"}
	wantOffsets := []int64{0, -1, 1}
	wantDirections := []string{"same_line", "before", "after"}
	for i, event := range response.Events {
		if event.ObjectID != wantObjects[i] || event.LineOffset != wantOffsets[i] || event.Direction != wantDirections[i] {
			t.Fatalf("event %d = %#v", i, event)
		}
		if event.EventID == "" || len(event.SharedOriginIDs) != 1 {
			t.Fatalf("event %d identity/origin metadata = %#v", i, event)
		}
		if !equalStrings(event.MatchTypes, []string{"shared_origin_reference", "line_index_proximity"}) {
			t.Fatalf("event %d match types = %#v", i, event.MatchTypes)
		}
	}
}

func TestGetLogLineNeighborhoodAcceptsTimedPivotAndReturnsMixedTimeKinds(t *testing.T) {
	origin := `[{"target_id":"File:C:\\logs\\application.log","relation_name":"origin"}]`
	auditLines := []string{
		`{"id":"untimed-before","object":{"type":"log line","line_index":20,"line":"before"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"timed-pivot","object":{"type":"log line","line_index":21,"line":"pivot"},"timestamps":{"LOG_TIME":"2026-08-03T18:48:00Z"},"reasons":null,"references":` + origin + `}`,
		`{"id":"timed-after","object":{"type":"log line","line_index":22,"line":"after"},"timestamps":{"LOG_TIME":"2026-08-03T18:48:01Z"},"reasons":null,"references":` + origin + `}`,
		`{"id":"untimed-after","object":{"type":"log line","line_index":23,"line":"later"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")
	pivotID := eventIDForObject(t, handler, "timed-pivot")

	var response logLineNeighborhoodToolResponse
	result, err := handler.handleGetLogLineNeighborhood(context.Background(), callArgs(map[string]any{
		"event_id": pivotID,
		"radius":   2,
		"limit":    10,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)

	if response.Pivot.EventID != pivotID || response.Pivot.TimeKind != "LOG_TIME" {
		t.Fatalf("timed pivot = %#v", response.Pivot)
	}
	if response.Count != 3 || response.Total != 3 {
		t.Fatalf("mixed neighborhood metadata = %#v", response)
	}
	wantObjects := []string{"untimed-before", "timed-after", "untimed-after"}
	wantKinds := []string{"UNTIMED", "LOG_TIME", "UNTIMED"}
	for i, event := range response.Events {
		if event.ObjectID != wantObjects[i] || event.TimeKind != wantKinds[i] {
			t.Fatalf("mixed event %d = %#v, want object=%q time_kind=%q", i, event, wantObjects[i], wantKinds[i])
		}
	}
}

func TestGetLogLineNeighborhoodReportsInvalidPivotKind(t *testing.T) {
	auditLine := `{"id":"file-event","object":{"type":"file","path":"C:\\case\\file.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}`
	handler := newContractHandlerFromContent(t, auditLine+"\n", "")
	eventID := eventIDForObject(t, handler, "file-event")

	var response map[string]any
	result, err := handler.handleGetLogLineNeighborhood(context.Background(), callArgs(map[string]any{
		"event_id": eventID,
	}))
	decodeToolError(t, mustCall(t, result, err), &response)
	if response["error"] != "Event is not a log-line pivot" {
		t.Fatalf("error response = %#v", response)
	}
}
