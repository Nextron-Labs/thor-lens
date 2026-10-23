package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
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

// Scan IDs are not unique across hosts: the pivot's scope is the composite
// hostname and scan ID. Entity and temporal matches stay inside it even when
// another host reports the same scan ID, the same entity, and rows at the
// pivot's time. Explicit references (source target, reverse) still cross it;
// a shared object ID or a shared reference target does not.
func TestFindRelatedEventsKeepsInferredMatchesInsideTheCompositeScanIdentity(t *testing.T) {
	center := time.Date(2026, 1, 13, 10, 0, 0, 0, time.UTC)
	const sharedPath = `C:\Cases\shared.exe`
	row := func(objectID, hostname, scanID, path string, offset time.Duration, references string) timeline.Event {
		ts := center.Add(offset)
		rawObject := fmt.Sprintf(`{"type":"file","path":%q}`, path)
		return timeline.Event{
			EventID:  timeline.GenerateEventID("composite-scope", objectID+"|"+hostname+"|"+scanID, "file", "MODIFIED", ts),
			ObjectID: objectID, Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: path, Entity: path, RawObject: rawObject, RawRecord: rawObject, RawReferences: references,
			Hostname: hostname, ScanID: scanID, RecordKind: "assessment",
		}
	}
	events := []timeline.Event{
		row("pivot-object", "HOST-A", "shared-scan", sharedPath, 0, `[{"target_id":"a-target"},{"target_id":"b-target"}]`),
		row("a-entity", "HOST-A", "shared-scan", sharedPath, 30*time.Second, ""),
		row("a-temporal", "HOST-A", "shared-scan", `C:\Cases\local.bin`, time.Second, ""),
		row("a-target", "HOST-A", "shared-scan", `C:\Cases\a-target.bin`, 2*time.Minute, ""),
		// HOST-A in another scan.
		row("a-other-scan", "HOST-A", "other-scan", sharedPath, time.Second, ""),
		// HOST-B reuses the scan ID.
		row("b-entity", "HOST-B", "shared-scan", sharedPath, 0, ""),
		row("b-temporal", "HOST-B", "shared-scan", `C:\Cases\remote.bin`, -time.Second, ""),
		row("pivot-object", "HOST-B", "shared-scan", sharedPath, 2*time.Second, ""),
		row("b-cotarget", "HOST-B", "shared-scan", `C:\Cases\b-cotarget.bin`, time.Minute, `[{"target_id":"a-target"}]`),
		row("b-target", "HOST-B", "shared-scan", `C:\Cases\b-target.bin`, 3*time.Minute, ""),
		row("b-reverse", "HOST-B", "shared-scan", `C:\Cases\b-reverse.bin`, 4*time.Minute, `[{"target_id":"pivot-object"}]`),
	}
	caseDir := filepath.Join(t.TempDir(), "case")
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	meta := &timeline.CaseMeta{
		CaseName: "composite-scope", SourceFile: "fixture", ImportTime: center, ToolVersion: "test",
		TimelineRows: int64(len(events)), Hostnames: []string{"HOST-A", "HOST-B"},
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatal(err)
	}

	relatedTo := func(pivot timeline.Event) relatedEventsToolResponse {
		t.Helper()
		var response relatedEventsToolResponse
		result, callErr := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
			"event_id": pivot.EventID, "time_window_minutes": 5, "limit": 20,
		}))
		decodeToolResult(t, mustCall(t, result, callErr), &response)
		return response
	}

	response := relatedTo(events[0])
	if response.Scope.Mode != "source_scan" || response.Scope.Hostname != "HOST-A" || response.Scope.ScanID != "shared-scan" {
		t.Fatalf("scope = %#v, want HOST-A / shared-scan", response.Scope)
	}
	if got := objectIDs(response.EntityMatches.Events); !equalStrings(got, []string{"a-entity"}) {
		t.Errorf("entity matches = %v, want only a-entity from HOST-A / shared-scan", got)
	}
	if got := objectIDs(response.TemporalMatches.Events); !equalStrings(got, []string{"a-temporal"}) {
		t.Errorf("temporal matches = %v, want only a-temporal from HOST-A / shared-scan", got)
	}
	for _, match := range append(response.EntityMatches.Events, response.TemporalMatches.Events...) {
		if match.Hostname != "HOST-A" || match.ScanID != "shared-scan" {
			t.Errorf("inferred match %s from %s / %s is outside the pivot's scan", match.ObjectID, match.Hostname, match.ScanID)
		}
	}
	type referenceMatch struct {
		objectID, hostname string
		matchTypes         []string
	}
	gotReferences := make([]referenceMatch, 0, len(response.ReferenceMatches.Events))
	for _, match := range response.ReferenceMatches.Events {
		gotReferences = append(gotReferences, referenceMatch{match.ObjectID, match.Hostname, match.MatchTypes})
	}
	wantReferences := []referenceMatch{
		{"a-target", "HOST-A", []string{referenceSourceTarget}},
		{"b-target", "HOST-B", []string{referenceSourceTarget}},
		{"b-reverse", "HOST-B", []string{referenceReverse}},
	}
	if !reflect.DeepEqual(gotReferences, wantReferences) {
		t.Errorf("reference matches = %v, want %v: explicit references cross the scan, the HOST-B shared object ID and shared target do not", gotReferences, wantReferences)
	}

	// The HOST-B rows are visible from a HOST-B pivot, so the scope, not the
	// fixture, keeps them out above.
	response = relatedTo(events[5]) // b-entity
	if got := objectIDs(response.EntityMatches.Events); !equalStrings(got, []string{"pivot-object"}) {
		t.Errorf("HOST-B pivot entity matches = %v, want the HOST-B row of the shared entity", got)
	}
	if got := objectIDs(response.TemporalMatches.Events); !equalStrings(got, []string{"b-temporal", "b-cotarget", "b-target", "b-reverse"}) {
		t.Errorf("HOST-B pivot temporal matches = %v, want the HOST-B rows by distance", got)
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
