package mcp

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

var updateEventGolden = flag.Bool("update-event-golden", false, "rewrite testdata/event_tools_golden.json from the current output")

const eventGoldenFile = "testdata/event_tools_golden.json"

// eventGoldenRecordedTime matches the annotation times the store records when
// the fixture is built; the golden file holds a placeholder instead.
var eventGoldenRecordedTime = regexp.MustCompile(`"(created_at|updated_at)": "[^"]*"`)

// TestMCPEventToolsMatchGoldenOutput pins the complete output of the tools
// that list events with their annotations, page, parse string arrays, bound
// limits or order counts, for a range of arguments, so a change to that
// plumbing must return the same JSON. Rewrite the file with
// -update-event-golden only for an intended output change.
func TestMCPEventToolsMatchGoldenOutput(t *testing.T) {
	handler := newEventGoldenHandler(t)
	id := eventGoldenEventID
	calls := []populationGoldenCall{
		{Name: "search default", Tool: "search_events", Arguments: map[string]any{}},
		{Name: "search page 1", Tool: "search_events", Arguments: map[string]any{"limit": 3}},
		{Name: "search page 2", Tool: "search_events", Arguments: map[string]any{"limit": 3, "offset": 3}},
		{Name: "search last page", Tool: "search_events", Arguments: map[string]any{"limit": 5, "offset": 15}},
		{Name: "search past the end", Tool: "search_events", Arguments: map[string]any{"offset": 100}},
		{Name: "search score order", Tool: "search_events", Arguments: map[string]any{"sort_by": "score", "sort_descending": true, "limit": 4}},
		{Name: "search query", Tool: "search_events", Arguments: map[string]any{"query": "evil"}},
		{Name: "search score range", Tool: "search_events", Arguments: map[string]any{"min_score": 50, "max_score": 80}},
		{Name: "search receiving scan", Tool: "search_events", Arguments: map[string]any{"scan_states": "receiving", "limit": 2}},
		{Name: "search time range with untimed", Tool: "search_events", Arguments: map[string]any{"from": "2026-03-01T10:00:00Z", "to": "2026-03-01T10:06:00Z", "include_untimed": true}},
		{Name: "search stale data version", Tool: "search_events", Arguments: map[string]any{"data_version": "7"}},
		{Name: "high score default", Tool: "get_high_score_events", Arguments: map[string]any{}},
		{Name: "high score page 1", Tool: "get_high_score_events", Arguments: map[string]any{"min_score": 60, "limit": 2}},
		{Name: "high score page 2", Tool: "get_high_score_events", Arguments: map[string]any{"min_score": 60, "limit": 2, "offset": 2}},
		{Name: "high score without exclusions", Tool: "get_high_score_events", Arguments: map[string]any{"min_score": 1, "respect_exclusions": false}},
		{Name: "around event", Tool: "get_events_around_time", Arguments: map[string]any{"event_id": id(0), "window_minutes": 10}},
		{Name: "around timestamp limit", Tool: "get_events_around_time", Arguments: map[string]any{"timestamp": "2026-03-01T10:05:00Z", "window_minutes": 3, "limit": 2}},
		{Name: "file activity", Tool: "get_file_activity", Arguments: map[string]any{}},
		{Name: "file activity limit", Tool: "get_file_activity", Arguments: map[string]any{"limit": 2}},
		{Name: "process activity query", Tool: "get_process_activity", Arguments: map[string]any{"query": "exe", "min_score": 1}},
		{Name: "registry activity", Tool: "get_registry_activity", Arguments: map[string]any{"limit": 3}},
		{Name: "log lines", Tool: "get_log_line_neighborhood", Arguments: map[string]any{"event_id": id(19), "radius": 2}},
		{Name: "log lines limit with pivot", Tool: "get_log_line_neighborhood", Arguments: map[string]any{"event_id": id(19), "radius": 2, "limit": 2, "include_pivot": true, "max_raw_bytes": 16}},
		{Name: "related", Tool: "find_related_events", Arguments: map[string]any{"event_id": id(0)}},
		{Name: "related limit", Tool: "find_related_events", Arguments: map[string]any{"event_id": id(0), "limit": 2, "time_window_minutes": 5}},
		{Name: "related without exclusions", Tool: "find_related_events", Arguments: map[string]any{"event_id": id(0), "respect_exclusions": false, "time_window_minutes": 30}},
		{Name: "by tags or", Tool: "get_events_by_tags", Arguments: map[string]any{"tags": []any{"ioc", "reviewed"}}},
		{Name: "by tags and", Tool: "get_events_by_tags", Arguments: map[string]any{"tags": []any{"ioc", "reviewed"}, "logic": "and"}},
		{Name: "by tags limit", Tool: "get_events_by_tags", Arguments: map[string]any{"tags": []any{"ioc"}, "limit": 1}},
		{Name: "by tags none", Tool: "get_events_by_tags", Arguments: map[string]any{"tags": []any{"no-such-tag"}}},
		{Name: "bookmarked", Tool: "get_bookmarked_events", Arguments: map[string]any{}},
		{Name: "bookmarked limit", Tool: "get_bookmarked_events", Arguments: map[string]any{"limit": 1}},
		{Name: "bookmarked page 2", Tool: "get_bookmarked_events", Arguments: map[string]any{"limit": 1, "offset": 1}},
		{Name: "bookmarked without exclusions", Tool: "get_bookmarked_events", Arguments: map[string]any{"respect_exclusions": false}},
		{Name: "by ids", Tool: "get_events_by_ids", Arguments: map[string]any{"event_ids": []any{id(3), id(0), "ffffffffffffffff", id(3)}, "max_raw_bytes": 24}},
		{Name: "event detail", Tool: "get_event", Arguments: map[string]any{"event_id": id(0)}},
		{Name: "top entities", Tool: "get_top_entities", Arguments: map[string]any{"min_score": 1}},
		{Name: "top entities limit", Tool: "get_top_entities", Arguments: map[string]any{"limit": 2}},
		{Name: "top entities with ties", Tool: "get_top_entities", Arguments: map[string]any{}},
		{Name: "object type counts", Tool: "get_object_type_counts", Arguments: map[string]any{}},
		{Name: "object type counts without exclusions", Tool: "get_object_type_counts", Arguments: map[string]any{"respect_exclusions": false}},
		{Name: "time kind counts", Tool: "get_time_kind_counts", Arguments: map[string]any{}},
		{Name: "hostname counts", Tool: "get_hostname_counts", Arguments: map[string]any{}},
		{Name: "tags", Tool: "list_tags", Arguments: map[string]any{}},
		{Name: "bookmarks", Tool: "list_bookmarks", Arguments: map[string]any{}},
		{Name: "scans", Tool: "list_scans", Arguments: map[string]any{}},
		{Name: "scans page", Tool: "list_scans", Arguments: map[string]any{"limit": 1, "offset": 1}},
		{Name: "scans receiving", Tool: "list_scans", Arguments: map[string]any{"states": []any{"receiving"}}},
		{Name: "bulk tag", Tool: "bulk_add_tag", Arguments: map[string]any{"event_ids": []any{id(2), id(0), "ffffffffffffffff", "not-an-id", id(2)}, "tag": "bulk"}},
		{Name: "bulk selection", Tool: "bulk_add_to_selection", Arguments: map[string]any{"selection_id": 1, "event_ids": []any{id(5), id(6)}}},
		{Name: "tag with evidence", Tool: "add_tag", Arguments: map[string]any{
			"event_id": id(9), "tag": "linked", "run_id": "run-1", "scenario_id": "scenario-1",
			"evidence_event_ids": []any{" " + id(0) + " ", id(8)},
		}},
		{Name: "bundle", Tool: "apply_agent_annotation_bundle", Arguments: map[string]any{
			"event_id": id(10), "tags": []any{" shadow ", "child"}, "comment": "Child of the pivot.",
			"bookmark": true, "run_id": "run-1", "scenario_id": "scenario-1", "seed_event_id": id(0),
			"parent_event_id": id(0), "relationship": "same source log as the pivot", "relation_type": "same_source_log",
			"evidence_event_ids": []any{id(0), " " + id(10) + " "}, "candidate_family": "dropper", "severity": "high",
			"disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1, "reason": "Verified child",
		}},
	}
	for index := range calls {
		calls[index].IsError, calls[index].Output = runPopulationGoldenCall(t, handler, calls[index].Tool, calls[index].Arguments)
		calls[index].Output = eventGoldenRecordedTime.ReplaceAll(calls[index].Output, []byte(`"$1": "<recorded>"`))
	}
	got, err := json.MarshalIndent(calls, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *updateEventGolden {
		if err := os.MkdirAll(filepath.Dir(eventGoldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(eventGoldenFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(eventGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-event-golden): %v", eventGoldenFile, err)
	}
	if bytes.Equal(got, want) {
		return
	}
	var wantCalls []populationGoldenCall
	if err := json.Unmarshal(want, &wantCalls); err != nil {
		t.Fatalf("decode %s: %v", eventGoldenFile, err)
	}
	if len(wantCalls) != len(calls) {
		t.Fatalf("%s records %d calls, the test makes %d", eventGoldenFile, len(wantCalls), len(calls))
	}
	for index, call := range calls {
		gotCall, _ := json.MarshalIndent(call, "", "  ")
		wantCall, _ := json.MarshalIndent(wantCalls[index], "", "  ")
		if !bytes.Equal(gotCall, wantCall) {
			t.Errorf("%s (%s) differs from %s\n%s", call.Name, call.Tool, eventGoldenFile, firstPopulationGoldenDifference(string(wantCall), string(gotCall)))
		}
	}
}

func eventGoldenEventID(index int) string {
	return fmt.Sprintf("%016x", 0x2000+index)
}

// newEventGoldenHandler builds a two-host case for the event list tools:
// every list object type, distinct counts per object type, time kind and tag,
// timed and untimed rows, log lines of one origin file, reference, entity and
// temporal relations of event 0, a complete and a receiving scan, tags of
// both categories, bookmarks, comments, a case disposition, a selection and a
// saved exclusion filter that hides event 4.
func newEventGoldenHandler(t *testing.T) *Handler {
	t.Helper()
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	untimed := timeline.UntimedTimestamp()
	at := func(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }
	origin := `[{"target_id":"file:C:\\logs\\app.log","relation_name":"origin","relation_type":"derived from"}]`
	ws1, ws2 := [2]string{"WS1", "scan-1"}, [2]string{"WS2", "scan-2"}
	rows := []struct {
		objectID, objectType, timeKind string
		ts                             time.Time
		title, entity                  string
		score                          int
		scan                           [2]string
		object, references             string
	}{
		{"file:evil", "file", "MODIFIED", at(0), "evil.exe", `C:\Temp\evil.exe`, 90, ws1, `{"type":"file","path":"C:\\Temp\\evil.exe","size":4096}`, `[{"target_id":"process:4242","relation_name":"parent","relation_type":"created by"}]`},
		{"file:evil", "file", "CREATED", at(-30), "evil.exe", `C:\Temp\evil.exe`, 90, ws1, `{"type":"file","path":"C:\\Temp\\evil.exe","size":4096}`, `null`},
		{"file:notes", "file", "MODIFIED", at(5), "notes.txt", `C:\Users\a\notes.txt`, 0, ws1, `{"type":"file","path":"C:\\Users\\a\\notes.txt"}`, `null`},
		{"file:dropper", "file", "ACCESSED", at(7), "dropper.dll", `C:\Temp\dropper.dll`, 70, ws1, `{"type":"file","path":"C:\\Temp\\dropper.dll","note":"loaded by evil.exe"}`, `null`},
		{"file:noise", "file", "MODIFIED", at(20), "noise.tmp", `C:\Temp\noise.tmp`, 10, ws1, `{"type":"file","path":"C:\\Temp\\noise.tmp"}`, `null`},
		{"file:report", "file", "MODIFIED", at(120), "report.pdf", `C:\Users\b\report.pdf`, 40, ws2, `{"type":"file","path":"C:\\Users\\b\\report.pdf"}`, `null`},
		{"file:orphan", "file", timeline.UntimedTimeKind, untimed, "orphan.bin", `C:\orphan.bin`, 55, ws2, `{"type":"file","path":"C:\\orphan.bin"}`, `null`},
		{"process:4242", "process", "CREATED", at(1), "cmd.exe", `C:\Windows\System32\cmd.exe`, 60, ws1, `{"type":"process","pid":4242,"command_line":"cmd.exe /c C:\\Temp\\evil.exe"}`, `[{"target_id":"file:evil","relation_name":"image","relation_type":"relates to"}]`},
		{"process:4300", "process", "CREATED", at(2), "powershell.exe", `C:\Windows\System32\powershell.exe`, 75, ws1, `{"type":"process","pid":4300}`, `null`},
		{"process:800", "process", "CREATED", at(180), "svchost.exe", `C:\Windows\System32\svchost.exe`, 0, ws2, `{"type":"process","pid":800}`, `null`},
		{"process:4400", "process", "MODIFIED", at(4), "rundll32.exe", `C:\Temp\evil.exe`, 65, ws1, `{"type":"process","pid":4400}`, `null`},
		{"registry:run-evil", "registry value", "MODIFIED", at(6), `Run\evil = C:\Temp\evil.exe`, `HKLM\Software\Microsoft\Windows\CurrentVersion\Run\evil`, 80, ws1, `{"type":"registry value","value":"C:\\Temp\\evil.exe"}`, `null`},
		{"registry:run-updater", "registry value", "MODIFIED", at(90), `Run\updater`, `HKLM\Software\Microsoft\Windows\CurrentVersion\Run\updater`, 30, ws2, `{"type":"registry value"}`, `null`},
		{"registry:service", "registry value", "MODIFIED", at(8), `Services\x`, `HKLM\System\CurrentControlSet\Services\x`, 20, ws1, `{"type":"registry value"}`, `null`},
		{"start:4242", "process start", "LOGGED", at(1), "cmd.exe started", `C:\Windows\System32\cmd.exe`, 50, ws1, `{"type":"process start","pid":4242}`, `null`},
		{"start:800", "process start", "LOGGED", at(180), "svchost.exe started", `C:\Windows\System32\svchost.exe`, 0, ws2, `{"type":"process start","pid":800}`, `null`},
		{"registry:run", "registry key", "MODIFIED", at(9), "Run", `HKLM\Software\Microsoft\Windows\CurrentVersion\Run`, 45, ws1, `{"type":"registry key"}`, `null`},
		{"line-100", "log line", "LOGGED", at(3), "GET /index.php", `C:\logs\app.log`, 0, ws1, `{"type":"log line","line_index":100,"line":"GET /index.php"}`, origin},
		{"line-101", "log line", "LOGGED", at(3), "GET /login.php", `C:\logs\app.log`, 0, ws1, `{"type":"log line","line_index":101,"line":"GET /login.php"}`, origin},
		{"line-102", "log line", "LOGGED", at(4), "GET /shell.php?cmd=whoami", `C:\logs\app.log`, 85, ws1, `{"type":"log line","line_index":102,"line":"GET /shell.php?cmd=whoami"}`, origin},
		{"line-103", "log line", timeline.UntimedTimeKind, untimed, "GET /shell.php?cmd=hostname", `C:\logs\app.log`, 0, ws1, `{"type":"log line","line_index":103,"line":"GET /shell.php?cmd=hostname"}`, origin},
		{"line-104", "log line", timeline.UntimedTimeKind, untimed, "GET /favicon.ico", `C:\logs\app.log`, 0, ws1, `{"type":"log line","line_index":104,"line":"GET /favicon.ico"}`, origin},
	}
	events := make([]timeline.Event, 0, len(rows))
	for index, item := range rows {
		precision, basis := "second", timeline.TimeBasisArtifact
		if item.timeKind == timeline.UntimedTimeKind {
			precision, basis = timeline.UntimedTsPrecision, ""
		}
		events = append(events, timeline.Event{
			EventID: eventGoldenEventID(index), ObjectID: item.objectID, Ts: item.ts, TsPrecision: precision,
			TimeKind: item.timeKind, TimeBasis: basis, ObjectType: item.objectType, Title: item.title,
			Entity: item.entity, RawObject: item.object, RawReasons: `[]`, RawReferences: item.references,
			RawRecord: fmt.Sprintf(`{"record":%d}`, index), Score: item.score, Hostname: item.scan[0],
			Level: "Notice", Module: "Golden", ScanID: item.scan[1], RecordKind: "assessment",
			SourceFile: "golden.jsonl", SourceLine: int64(index + 1),
		})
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
	first, last := base.Add(-time.Hour), base.Add(4*time.Hour)
	meta := &timeline.CaseMeta{
		CaseName: "event-golden", SourceFile: "network", ImportTime: base, ToolVersion: "test",
		InputLines: int64(len(events)), TimelineRows: int64(len(events)), SourceRecords: int64(len(events)),
		Hostnames: []string{"WS1", "WS2"},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, Lifecycle: "open", Health: "healthy",
			Records: int64(len(events)), MaterializedRecords: int64(len(events)),
			FirstReceivedAt: &first, LastReceivedAt: &last,
			Scans: []timeline.IngestionScanMeta{
				{ScanEvidence: timeline.ScanEvidence{Hostname: "WS1", ScanID: "scan-1", Records: 17, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "WS2", ScanID: "scan-2", Records: 5, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "in_progress"},
			},
		},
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

	id := eventGoldenEventID
	// Distinct tag counts: ioc 4, reviewed 3, suspicious 2, and the reserved
	// tag of the case disposition below 1.
	for _, tag := range []struct {
		event          int
		name, category string
	}{
		{0, "ioc", storage.AnnotationCategoryHuman}, {7, "ioc", storage.AnnotationCategoryAgent},
		{11, "ioc", storage.AnnotationCategoryAgent}, {13, "ioc", storage.AnnotationCategoryHuman},
		{0, "reviewed", storage.AnnotationCategoryHuman}, {2, "reviewed", storage.AnnotationCategoryHuman},
		{8, "reviewed", storage.AnnotationCategoryAgent},
		{8, "suspicious", storage.AnnotationCategoryAgent}, {10, "suspicious", storage.AnnotationCategoryAgent},
	} {
		if err := annotations.AddTag(id(tag.event), tag.name, tag.category); err != nil {
			t.Fatal(err)
		}
	}
	for _, bookmark := range []struct {
		event           int
		label, category string
	}{
		{0, "pivot", storage.AnnotationCategoryAgent}, {11, "", storage.AnnotationCategoryHuman}, {20, "shell", storage.AnnotationCategoryAgent},
	} {
		if err := annotations.SetBookmarkWithCategory(id(bookmark.event), bookmark.label, bookmark.category); err != nil {
			t.Fatal(err)
		}
	}
	for _, comment := range []struct {
		event          int
		text, category string
	}{
		{0, "Dropped by the phishing mail.", storage.AnnotationCategoryHuman},
		{0, "Same hash as the sample.", storage.AnnotationCategoryAgent},
		{8, "Encoded command line.", storage.AnnotationCategoryAgent},
	} {
		if err := annotations.AddCommentWithCategory(id(comment.event), comment.text, comment.category); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := annotations.DismissCaseEvent(id(3), "benign_expected", "Signed vendor library."); err != nil {
		t.Fatal(err)
	}
	if _, err := annotations.CreateSelection("golden"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := annotations.AddExclusionFilter("noise", "entity"); err != nil {
		t.Fatal(err)
	}

	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatal(err)
	}
	handler.SetAgentRuns(acceptAnyAgentRun{})
	return handler
}
