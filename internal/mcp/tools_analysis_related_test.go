package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

type relatedEventsToolResponse struct {
	Scope            relatedEventScopeResponse `json:"scope"`
	ReferenceMatches struct {
		Events []referenceRelatedResponse `json:"events"`
		Count  int                        `json:"count"`
	} `json:"reference_matches"`
	EntityMatches struct {
		Events []EventResponse `json:"events"`
		Count  int             `json:"count"`
	} `json:"entity_matches"`
	TemporalMatches struct {
		Events    []EventResponse `json:"events"`
		Count     int             `json:"count"`
		Available bool            `json:"available"`
		Reason    string          `json:"reason"`
	} `json:"temporal_matches"`
	TotalRelated int `json:"total_related"`
}

func TestFindRelatedEventsTraversesReferencesForUntimedSource(t *testing.T) {
	auditLines := []string{
		`{"id":"untimed-source","object":{"type":"file","path":"C:\\Cases\\source.bin"},"timestamps":{},"reasons":[{"signature":{"score":90}}],"references":[{"target_id":"target-object","relation_name":"output","relation_type":"relates to"}]}`,
		`{"id":"target-object","object":{"type":"file","path":"C:\\Cases\\target.bin"},"timestamps":{},"reasons":null,"references":[{"target_id":"untimed-source","relation_name":"input","relation_type":"derived from"}]}`,
		`{"id":"reverse-object","object":{"type":"scheduled task","name":"ReverseTask","command":"reverse.exe"},"timestamps":{},"reasons":null,"references":[{"target_id":"untimed-source","relation_name":"input","relation_type":"derived from"}]}`,
		`{"id":"shared-target-object","object":{"type":"process","name":"shared.exe","command_line":"shared.exe"},"timestamps":{},"reasons":null,"references":[{"target_id":"target-object","relation_name":"artifact","relation_type":"relates to"}]}`,
		`{"id":"unrelated-object","object":{"type":"file","path":"C:\\Cases\\unrelated.bin"},"timestamps":{},"reasons":null,"references":null}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")
	sourceID := eventIDForObject(t, handler, "untimed-source")

	var response relatedEventsToolResponse
	result, err := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
		"event_id": sourceID,
		"limit":    10,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)

	if response.ReferenceMatches.Count != 3 || len(response.ReferenceMatches.Events) != 3 {
		t.Fatalf("reference matches = %#v, want three direct/shared reference matches", response.ReferenceMatches)
	}
	if response.TotalRelated != 3 {
		t.Fatalf("total_related = %d, want 3", response.TotalRelated)
	}
	if response.TemporalMatches.Available || response.TemporalMatches.Reason != "source event is untimed" {
		t.Fatalf("temporal metadata = %#v, want unavailable untimed reason", response.TemporalMatches)
	}

	want := []struct {
		objectID  string
		matchType string
		direct    bool
	}{
		{objectID: "target-object", matchType: referenceSourceTarget, direct: true},
		{objectID: "reverse-object", matchType: referenceReverse, direct: true},
		{objectID: "shared-target-object", matchType: referenceSharedTarget, direct: false},
	}
	for i, expected := range want {
		match := response.ReferenceMatches.Events[i]
		if match.ObjectID != expected.objectID {
			t.Fatalf("reference match %d object_id = %q, want %q", i, match.ObjectID, expected.objectID)
		}
		if !containsString(match.MatchTypes, expected.matchType) {
			t.Fatalf("reference match %q types = %#v, want %q", match.ObjectID, match.MatchTypes, expected.matchType)
		}
		if match.ObjectID == "target-object" && !containsString(match.MatchTypes, referenceReverse) {
			t.Fatalf("deduplicated target match types = %#v, want outgoing and reverse relationships", match.MatchTypes)
		}
		if match.ObjectID == "reverse-object" && !strings.Contains(match.RawReferences, "untimed-source") {
			t.Fatalf("reverse match raw_references = %q, want source identifier", match.RawReferences)
		}
		if match.Direct != expected.direct {
			t.Fatalf("reference match %q direct = %v, want %v", match.ObjectID, match.Direct, expected.direct)
		}
	}
}

func TestFindRelatedEventsIncludesSharedObjectTimestamps(t *testing.T) {
	auditLine := `{"id":"multi-time-object","object":{"type":"file","path":"C:\\Cases\\multi.bin"},"timestamps":{"CREATED":"2026-01-13T09:00:00Z","MODIFIED":"2026-01-13T09:01:00Z"},"reasons":[{"signature":{"score":75}}],"references":null}`
	handler := newContractHandlerFromContent(t, auditLine+"\n", "")
	sourceID := eventIDForObjectAndTimeKind(t, handler, "multi-time-object", "CREATED")

	var response relatedEventsToolResponse
	result, err := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
		"event_id": sourceID,
		"limit":    1,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)

	if response.ReferenceMatches.Count != 1 {
		t.Fatalf("reference match count = %d, want 1", response.ReferenceMatches.Count)
	}
	match := response.ReferenceMatches.Events[0]
	if match.TimeKind != "MODIFIED" || !containsString(match.MatchTypes, referenceSharedObject) || !match.Direct {
		t.Fatalf("shared-object match = %#v, want MODIFIED direct shared_object_id match", match)
	}
	if response.TotalRelated != 1 {
		t.Fatalf("total_related = %d, want limit-constrained total 1", response.TotalRelated)
	}
}

func TestFindRelatedEventsBalancesEntityAndNearestTemporalMatches(t *testing.T) {
	auditLines := []string{
		`{"id":"timed-source","object":{"type":"file","path":"C:\\Cases\\seed.exe"},"timestamps":{"MODIFIED":"2026-01-13T10:00:00Z"},"reasons":[{"signature":{"score":90}}],"references":null}`,
		`{"id":"entity-near","object":{"type":"file","path":"C:\\Cases\\seed.exe"},"timestamps":{"MODIFIED":"2026-01-13T10:00:30Z"},"reasons":null,"references":null}`,
		`{"id":"entity-far","object":{"type":"file","path":"C:\\Cases\\seed.exe"},"timestamps":{"MODIFIED":"2026-01-13T12:00:00Z"},"reasons":null,"references":null}`,
		`{"id":"nearest-before","object":{"type":"file","path":"C:\\Cases\\before.bin"},"timestamps":{"MODIFIED":"2026-01-13T09:59:59Z"},"reasons":null,"references":null}`,
		`{"id":"nearest-after","object":{"type":"file","path":"C:\\Cases\\after.bin"},"timestamps":{"MODIFIED":"2026-01-13T10:00:01Z"},"reasons":null,"references":null}`,
		`{"id":"older-before","object":{"type":"file","path":"C:\\Cases\\older.bin"},"timestamps":{"MODIFIED":"2026-01-13T09:56:00Z"},"reasons":null,"references":null}`,
		`{"id":"later-after","object":{"type":"file","path":"C:\\Cases\\later.bin"},"timestamps":{"MODIFIED":"2026-01-13T10:04:00Z"},"reasons":null,"references":null}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")
	sourceID := eventIDForObject(t, handler, "timed-source")

	var response relatedEventsToolResponse
	result, err := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
		"event_id":            sourceID,
		"time_window_minutes": 5,
		"limit":               4,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)

	if response.ReferenceMatches.Count != 0 {
		t.Fatalf("reference match count = %d, want 0", response.ReferenceMatches.Count)
	}
	if response.EntityMatches.Count != 2 || response.TemporalMatches.Count != 2 {
		t.Fatalf("branch counts = entity %d, temporal %d; want 2 and 2", response.EntityMatches.Count, response.TemporalMatches.Count)
	}
	if response.TotalRelated != 4 {
		t.Fatalf("total_related = %d, want 4", response.TotalRelated)
	}
	if got := objectIDs(response.EntityMatches.Events); !equalStrings(got, []string{"entity-near", "entity-far"}) {
		t.Fatalf("entity match order = %#v, want near then far", got)
	}
	if got := objectIDs(response.TemporalMatches.Events); !equalStrings(got, []string{"nearest-before", "nearest-after"}) {
		t.Fatalf("temporal matches = %#v, want nearest events on both sides", got)
	}
}

func TestFindRelatedEventsScopesInferredBranchesToPivotScan(t *testing.T) {
	thorLines := []string{
		`{"log_version":"2","time":"2026-01-13T10:00:00Z","hostname":"HOST-A","level":"Alert","module":"FileCheck","message":"Scoped pivot","scanid":"scan-a","score":90,"file":{"path":"C:\\Cases\\shared.exe"}}`,
		`{"log_version":"2","time":"2026-01-13T10:04:00Z","hostname":"HOST-A","level":"Notice","module":"FileCheck","message":"Local entity match","scanid":"scan-a","score":0,"file":{"path":"C:\\Cases\\shared.exe"}}`,
		`{"log_version":"2","time":"2026-01-13T10:00:01Z","hostname":"HOST-A","level":"Notice","module":"FileCheck","message":"Local temporal match","scanid":"scan-a","score":0,"file":{"path":"C:\\Cases\\local.bin"}}`,
		`{"log_version":"2","time":"2026-01-13T10:00:00Z","hostname":"HOST-B","level":"Notice","module":"FileCheck","message":"Remote entity match","scanid":"scan-b","score":0,"file":{"path":"C:\\Cases\\shared.exe"}}`,
		`{"log_version":"2","time":"2026-01-13T10:00:00.5Z","hostname":"HOST-B","level":"Notice","module":"FileCheck","message":"Remote temporal match","scanid":"scan-b","score":0,"file":{"path":"C:\\Cases\\remote.bin"}}`,
	}
	handler := newContractHandlerFromContent(t, "", strings.Join(thorLines, "\n")+"\n")
	events, err := handler.query.GetEvents(storage.EventsFilter{Hostname: "HOST-A", Search: "Scoped pivot", Limit: 10})
	if err != nil || len(events.Events) != 1 {
		t.Fatalf("find pivot = %#v / %v", events, err)
	}

	var response relatedEventsToolResponse
	result, callErr := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
		"event_id": events.Events[0].EventID, "time_window_minutes": 5, "limit": 10,
	}))
	decodeToolResult(t, mustCall(t, result, callErr), &response)

	if response.Scope.Mode != "source_scan" || response.Scope.Hostname != "HOST-A" || response.Scope.ScanID != "scan-a" ||
		!strings.Contains(response.Scope.Note, "Only explicit") {
		t.Fatalf("scope = %#v", response.Scope)
	}
	if got := objectIDs(response.EntityMatches.Events); len(got) != 1 {
		t.Fatalf("entity matches = %#v, want one same-scan match", response.EntityMatches.Events)
	}
	if response.TemporalMatches.Count != 1 {
		t.Fatalf("temporal matches = %#v, want one same-scan match", response.TemporalMatches.Events)
	}
	for _, event := range append(response.EntityMatches.Events, response.TemporalMatches.Events...) {
		if event.Hostname != "HOST-A" || event.ScanID != "scan-a" {
			t.Fatalf("cross-scan inferred match leaked into response: %#v", event)
		}
	}
}

func TestRelatedReferenceScopeAllowsOnlyExplicitCrossScanMatches(t *testing.T) {
	source := &storage.EventRow{Hostname: "HOST-A", ScanID: "scan-a"}
	other := &storage.EventRow{Hostname: "HOST-B", ScanID: "scan-b"}
	if sameRelatedEventScope(source, other) {
		t.Fatal("different composite scans were treated as one relationship scope")
	}
	for _, matchType := range []string{referenceSourceTarget, referenceReverse} {
		if !referenceMatchMayCrossScan(matchType) {
			t.Fatalf("explicit reference type %q cannot cross scans", matchType)
		}
	}
	for _, matchType := range []string{referenceSharedObject, referenceSharedTarget} {
		if referenceMatchMayCrossScan(matchType) {
			t.Fatalf("shared-characteristic type %q can cross scans", matchType)
		}
	}
}

func TestParseReferenceTargetIDs(t *testing.T) {
	raw := `[{"target_id":"Object-B"},"object-a",{"metadata":["file","origin"],"nested":[{"target_id":"OBJECT-C"}]},{"target_id":"object-a"}]`
	got := parseReferenceTargetIDs(raw)
	want := []string{"object-a", "object-b", "object-c"}
	if !equalStrings(got, want) {
		t.Fatalf("parseReferenceTargetIDs() = %#v, want %#v", got, want)
	}
}

func eventIDForObject(t *testing.T, handler *Handler, objectID string) string {
	t.Helper()
	return eventIDForObjectAndTimeKind(t, handler, objectID, "")
}

func eventIDForObjectAndTimeKind(t *testing.T, handler *Handler, objectID, timeKind string) string {
	t.Helper()
	result, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 100})
	if err != nil {
		t.Fatalf("get fixture events: %v", err)
	}
	for _, event := range result.Events {
		if event.ObjectID == objectID && (timeKind == "" || event.TimeKind == timeKind) {
			return event.EventID
		}
	}
	t.Fatalf("fixture event object_id=%q time_kind=%q not found", objectID, timeKind)
	return ""
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func objectIDs(events []EventResponse) []string {
	result := make([]string, len(events))
	for i, event := range events {
		result[i] = event.ObjectID
	}
	return result
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
