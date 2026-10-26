package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// writeManyScanCaseMeta gives the case the metadata of a network case with
// count scans, each from its own host and source file.
func writeManyScanCaseMeta(t *testing.T, handler *Handler, count int) {
	t.Helper()
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	received := time.Date(2026, 8, 24, 10, 0, 0, 0, time.UTC)
	ingestion := &timeline.IngestionMeta{
		NetworkReceived: true, Transport: "tcp", Lifecycle: "finalized", Health: "healthy", Completeness: "complete",
		Coverage: "complete", Records: int64(count) * 1000, IdentifiedScans: count, ReportedCompleteScans: count,
		PopulationEligibleScans: count, FirstReceivedAt: &received, LastReceivedAt: &received,
	}
	meta.Hostnames = nil
	meta.SourceFiles = nil
	meta.SkippedFiles = nil
	for index := range count {
		hostname := fmt.Sprintf("WORKSTATION-%05d", index)
		scanID := fmt.Sprintf("S-%011d", index)
		source := fmt.Sprintf("%s_%s_%016x.jsonl", strings.ToLower(hostname), scanID, index)
		meta.Hostnames = append(meta.Hostnames, hostname)
		meta.SourceFiles = append(meta.SourceFiles, source)
		meta.SkippedFiles = append(meta.SkippedFiles, `C:\Collect\`+source+".tmp")
		ingestion.Sources = append(ingestion.Sources, timeline.IngestionSourceMeta{SourceEvidence: timeline.SourceEvidence{
			Name: source, Hostname: hostname, ScanID: scanID, Records: 1000, Bytes: 4 << 20,
		}})
		ingestion.Scans = append(ingestion.Scans, timeline.IngestionScanMeta{
			ScanRef: fmt.Sprintf("%064x", index),
			ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID, Records: 1000,
				FirstReceivedAt: &received, LastReceivedAt: &received, StartupObservedAt: &received, StartupTimeBasis: "thor_time",
				Assessments:         map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 900},
				Messages:            map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 983},
				ReportedAssessments: map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 900},
				ReportedMessages:    map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 983},
				FinishObserved:      true, CompletionMarkerCount: 1, FinishObservedAt: &received, FinishEndTime: &received,
			},
			Coverage: "complete", PopulationEligible: true,
		})
	}
	meta.SourceFile = strings.Join(meta.SourceFiles, ", ")
	meta.Ingestion = ingestion
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}
}

type caseInfoListCountForTest struct {
	Returned int `json:"returned"`
	Total    int `json:"total"`
}

type caseInfoForBoundsTest struct {
	SourceFile   string   `json:"source_file"`
	SourceFiles  []string `json:"source_files"`
	Hostnames    []string `json:"hostnames"`
	SkippedFiles []string `json:"skipped_files"`
	Ingestion    *struct {
		Scans   []timeline.IngestionScanMeta   `json:"scans"`
		Sources []timeline.IngestionSourceMeta `json:"sources"`
	} `json:"ingestion"`
	ListBounds *struct {
		Truncated        bool                     `json:"truncated"`
		Hostnames        caseInfoListCountForTest `json:"hostnames"`
		SourceFiles      caseInfoListCountForTest `json:"source_files"`
		SkippedFiles     caseInfoListCountForTest `json:"skipped_files"`
		IngestionScans   caseInfoListCountForTest `json:"ingestion_scans"`
		IngestionSources caseInfoListCountForTest `json:"ingestion_sources"`
		Hint             string                   `json:"hint"`
	} `json:"list_bounds"`
}

func TestGetCaseInfoListsOnlyTheFirstScansSourcesAndNames(t *testing.T) {
	const scans = 5000
	handler := newContractHandler(t)
	writeManyScanCaseMeta(t, handler, scans)

	result := dispatchTool(t, handler, "get_case_info", nil)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_case_info for %d scans failed: %.300q", scans, result.Text)
	}
	if len(result.Text) > 64*1024 {
		t.Errorf("get_case_info for %d scans is %d bytes, want at most 64 KiB", scans, len(result.Text))
	}
	var info caseInfoForBoundsTest
	if err := json.Unmarshal([]byte(result.Text), &info); err != nil {
		t.Fatal(err)
	}
	bounds := info.ListBounds
	if bounds == nil || info.Ingestion == nil {
		t.Fatalf("get_case_info for %d scans has no list_bounds (%d scans, %d hostnames listed)", scans, scanCount(info), len(info.Hostnames))
	}
	if !bounds.Truncated || !strings.Contains(bounds.Hint, "list_scans") {
		t.Errorf("list_bounds = %+v, want truncated with a list_scans hint", *bounds)
	}
	for _, list := range []struct {
		name   string
		count  caseInfoListCountForTest
		listed int
	}{
		{"hostnames", bounds.Hostnames, len(info.Hostnames)},
		{"source_files", bounds.SourceFiles, len(info.SourceFiles)},
		{"skipped_files", bounds.SkippedFiles, len(info.SkippedFiles)},
		{"ingestion_scans", bounds.IngestionScans, len(info.Ingestion.Scans)},
		{"ingestion_sources", bounds.IngestionSources, len(info.Ingestion.Sources)},
	} {
		if list.count.Total != scans || list.count.Returned != list.listed || list.listed == 0 || list.listed >= scans {
			t.Errorf("%s: list_bounds %+v, %d listed; want the first entries of %d", list.name, list.count, list.listed, scans)
		}
	}
	if info.Ingestion.Scans[0].ScanID != "S-00000000000" || info.Hostnames[0] != "WORKSTATION-00000" || info.SourceFiles[0] != "workstation-00000_S-00000000000_0000000000000000.jsonl" {
		t.Errorf("lists do not start with the first entries: scan %q, host %q, file %q", info.Ingestion.Scans[0].ScanID, info.Hostnames[0], info.SourceFiles[0])
	}
	wantLabel := strings.Join(info.SourceFiles, ", ") + fmt.Sprintf(" and %d more", scans-len(info.SourceFiles))
	if info.SourceFile != wantLabel {
		t.Errorf("source_file = %.120q (%d bytes), want the listed source files and %q", info.SourceFile, len(info.SourceFile), fmt.Sprintf(" and %d more", scans-len(info.SourceFiles)))
	}

	// case://info is the same overview and is bounded the same way.
	contents, err := handler.handleCaseInfoResource(context.Background(), mcpgo.ReadResourceRequest{Params: mcpgo.ReadResourceParams{URI: "case://info"}})
	if err != nil || len(contents) != 1 {
		t.Fatalf("case://info = %#v, %v", contents, err)
	}
	resource, ok := contents[0].(mcpgo.TextResourceContents)
	if !ok {
		t.Fatalf("case://info content = %T", contents[0])
	}
	var resourceInfo caseInfoForBoundsTest
	if err := json.Unmarshal([]byte(resource.Text), &resourceInfo); err != nil {
		t.Fatal(err)
	}
	if len(resource.Text) > 64*1024 || resourceInfo.ListBounds == nil || scanCount(resourceInfo) != len(info.Ingestion.Scans) {
		t.Errorf("case://info is %d bytes with %d scans, want the bounded overview", len(resource.Text), scanCount(resourceInfo))
	}
}

func TestGetCaseInfoKeepsShortListsComplete(t *testing.T) {
	handler := newContractHandler(t)
	writeManyScanCaseMeta(t, handler, 3)

	result := dispatchTool(t, handler, "get_case_info", nil)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_case_info = %.300q", result.Text)
	}
	var info caseInfoForBoundsTest
	if err := json.Unmarshal([]byte(result.Text), &info); err != nil {
		t.Fatal(err)
	}
	if info.ListBounds == nil || info.ListBounds.Truncated || info.ListBounds.Hint != "" {
		t.Fatalf("list_bounds = %+v, want present and not truncated", info.ListBounds)
	}
	if scanCount(info) != 3 || len(info.Ingestion.Sources) != 3 || len(info.Hostnames) != 3 || len(info.SourceFiles) != 3 ||
		info.ListBounds.IngestionScans != (caseInfoListCountForTest{Returned: 3, Total: 3}) {
		t.Fatalf("short lists were cut: %d scans, list_bounds %+v", scanCount(info), *info.ListBounds)
	}
	if info.SourceFile != strings.Join(info.SourceFiles, ", ") {
		t.Fatalf("source_file = %q, want every source file", info.SourceFile)
	}
}

func scanCount(info caseInfoForBoundsTest) int {
	if info.Ingestion == nil {
		return 0
	}
	return len(info.Ingestion.Scans)
}

func requireCompactJSON(t *testing.T, call, text string) {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(text)); err != nil {
		t.Fatalf("%s returned invalid JSON %q: %v", call, text, err)
	}
	if compact.String() != text {
		t.Errorf("%s returned indented JSON (%d bytes, %d compact): %.120q", call, len(text), compact.Len(), text)
	}
}

func TestToolResultsAreCompactJSON(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	for _, call := range []struct {
		tool      string
		arguments map[string]any
		wantError bool
	}{
		{tool: "get_case_info"},
		{tool: "get_object_type_counts"},
		{tool: "search_events", arguments: map[string]any{"limit": 10}},
		{tool: "get_event", arguments: map[string]any{"event_id": fileID}},
		{tool: "get_event", arguments: map[string]any{"event_id": "0000000000000000"}, wantError: true},
	} {
		result := dispatchTool(t, handler, call.tool, call.arguments)
		if result.IsError != call.wantError || result.RPCError != "" {
			t.Fatalf("%s(%v) = %#v, want error %v", call.tool, call.arguments, result, call.wantError)
		}
		requireCompactJSON(t, call.tool, result.Text)
	}

	population := newPopulationContractHandler(t)
	result := dispatchTool(t, population, "list_scans", nil)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("list_scans = %#v", result)
	}
	requireCompactJSON(t, "list_scans", result.Text)
}

// toolResultBoundBytes is the 256 KiB bound that every tool result shares with
// the population tools.
const toolResultBoundBytes = 256 * 1024

// largeAuditTrailLine returns an audit-trail record for C:\Temp\<name> whose
// raw object carries contentBytes bytes of file content.
func largeAuditTrailLine(name string, contentBytes int) string {
	return fmt.Sprintf(`{"id":"file:C:\\Temp\\%s","object":{"type":"file","path":"C:\\Temp\\%s","content":"%s"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`,
		name, name, strings.Repeat("A", contentBytes))
}

func TestToolResultOverTheBoundFailsWithANarrowingHint(t *testing.T) {
	const contentBytes = 100 * 1024
	lines := []string{
		largeAuditTrailLine("large-1.bin", contentBytes),
		largeAuditTrailLine("large-2.bin", contentBytes),
		largeAuditTrailLine("large-3.bin", contentBytes),
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	ids := []any{
		eventIDForObject(t, handler, `file:C:\Temp\large-1.bin`),
		eventIDForObject(t, handler, `file:C:\Temp\large-2.bin`),
		eventIDForObject(t, handler, `file:C:\Temp\large-3.bin`),
	}

	// Complete raw fields: three events of about 200 KiB each.
	result := dispatchTool(t, handler, "get_events_by_ids", map[string]any{"event_ids": ids, "max_raw_bytes": 0})
	if !result.IsError || result.RPCError != "" {
		t.Fatalf("get_events_by_ids over the bound returned %d bytes without an error", len(result.Text))
	}
	if len(result.Text) > 1024 {
		t.Fatalf("bound error is %d bytes, want a short error: %.200q", len(result.Text), result.Text)
	}
	var failure struct {
		Error            string `json:"error"`
		Tool             string `json:"tool"`
		ResponseBytes    int    `json:"response_bytes"`
		MaxResponseBytes int    `json:"max_response_bytes"`
		Hint             string `json:"hint"`
	}
	if err := json.Unmarshal([]byte(result.Text), &failure); err != nil {
		t.Fatalf("decode bound error %q: %v", result.Text, err)
	}
	if !strings.Contains(failure.Error, "response bound") || failure.Tool != "get_events_by_ids" || failure.MaxResponseBytes != toolResultBoundBytes ||
		failure.ResponseBytes <= toolResultBoundBytes || failure.ResponseBytes < 3*contentBytes {
		t.Fatalf("bound error = %#v", failure)
	}
	// The hint names this tool's own arguments only: get_events_by_ids has no limit.
	if !strings.Contains(failure.Hint, "event_ids") || !strings.Contains(failure.Hint, "get_event") || strings.Contains(failure.Hint, "limit") {
		t.Errorf("hint %q, want event_ids and get_event named and no limit", failure.Hint)
	}

	// The same tool still returns a result under the bound, unchanged. Each of
	// these events is about 200 KiB: raw_object and raw_record both carry the
	// content.
	result = dispatchTool(t, handler, "get_events_by_ids", map[string]any{"event_ids": ids[:1], "max_raw_bytes": 0})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_events_by_ids under the bound = %.200q", result.Text)
	}
	var events struct {
		Events []EventDetailResponse `json:"events"`
		Count  int                   `json:"count"`
	}
	if err := json.Unmarshal([]byte(result.Text), &events); err != nil {
		t.Fatal(err)
	}
	if events.Count != 1 || len(events.Events) != 1 || !strings.Contains(events.Events[0].RawObject, strings.Repeat("A", contentBytes)) {
		t.Fatalf("events under the bound: count %d, %d events", events.Count, len(events.Events))
	}
}

// The built-in agents ask get_event for complete raw fields (max_raw_bytes 0)
// because they decode them, so a single event above the bound must stay
// readable that way.
func TestGetEventReturnsOneEventLargerThanTheBound(t *testing.T) {
	const contentBytes = 300 * 1024
	handler := newContractHandlerFromContent(t, largeAuditTrailLine("huge.bin", contentBytes)+"\n", "")
	eventID := eventIDForObject(t, handler, `file:C:\Temp\huge.bin`)

	result := dispatchTool(t, handler, "get_event", map[string]any{"event_id": eventID, "max_raw_bytes": 0})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_event for a %d-byte event failed: %.300q", contentBytes, result.Text)
	}
	var event EventDetailResponse
	if err := json.Unmarshal([]byte(result.Text), &event); err != nil {
		t.Fatal(err)
	}
	if len(result.Text) <= toolResultBoundBytes || event.EventID != eventID || !strings.Contains(event.RawObject, strings.Repeat("A", contentBytes)) {
		t.Fatalf("get_event returned %d bytes for %s, raw_object %d bytes", len(result.Text), event.EventID, len(event.RawObject))
	}
}

// largeRowAuditTrailLines returns count file records with score 60, one second
// apart from 2026-01-08T14:00:00Z, whose paths are about pathBytes long. A list
// row carries the path twice (object_id and entity).
func largeRowAuditTrailLines(count, pathBytes int) []string {
	lines := make([]string, 0, count)
	start := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for index := range count {
		path := largeRowPath(index, pathBytes)
		jsonPath := strings.ReplaceAll(path, `\`, `\\`)
		lines = append(lines, fmt.Sprintf(`{"id":"file:%s","object":{"type":"file","path":"%s"},"timestamps":{"MODIFIED":"%s"},"reasons":[{"signature":{"score":60}}],"references":null}`,
			jsonPath, jsonPath, start.Add(time.Duration(index)*time.Second).Format(time.RFC3339)))
	}
	return lines
}

func largeRowPath(index, pathBytes int) string {
	return fmt.Sprintf(`C:\Data\%s\file-%04d.bin`, strings.Repeat("d", pathBytes), index)
}

// The built-in agent engine reads these results in full and asks for up to
// 500 rows: a deterministic_discovery page (the scenario schema allows 500)
// and the temporal context of every analyzed event (maxContextCandidates).
// None of its requests may fail on the result bound, however large the rows.
func TestBuiltInEngineRequestsAreNotCutByTheResultBound(t *testing.T) {
	const pathBytes = 2500
	lines := largeRowAuditTrailLines(520, pathBytes)
	origin := `[{"target_id":"File:C:\\logs\\large.log","relation_name":"origin"}]`
	for index := range 120 {
		lines = append(lines, fmt.Sprintf(`{"id":"large-line-%d","object":{"type":"log line","line_index":%d,"line":"%s"},"timestamps":{},"reasons":null,"references":%s}`,
			index, index, strings.Repeat("L", 3000), origin))
	}
	lines = append(lines, largeAuditTrailLine("huge.bin", 300*1024))
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	all, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: len(lines)})
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string, len(all.Events))
	for _, event := range all.Events {
		ids[event.ObjectID] = event.EventID
	}
	pivot, line, huge := ids["file:"+largeRowPath(260, pathBytes)], ids["large-line-60"], ids[`file:C:\Temp\huge.bin`]
	if len(ids) != len(lines) || pivot == "" || line == "" || huge == "" {
		t.Fatalf("fixture has %d of %d events; pivot %q, line %q, huge %q", len(ids), len(lines), pivot, line, huge)
	}

	// Each request, with the largest arguments the engine sends, returns more
	// than the bound.
	for _, call := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"search_events", map[string]any{"limit": 500, "include_untimed": true, "sort_by": "discovery", "sort_descending": true}},
		{"get_high_score_events", map[string]any{"min_score": 50, "limit": 500}},
		{"get_events_around_time", map[string]any{"event_id": pivot, "window_minutes": 10, "limit": 500}},
		{"find_related_events", map[string]any{"event_id": pivot, "time_window_minutes": 60, "limit": 100}},
		{"get_log_line_neighborhood", map[string]any{"event_id": line, "radius": 100, "limit": 100, "max_raw_bytes": 0}},
		{"get_event", map[string]any{"event_id": huge, "max_raw_bytes": 0}},
	} {
		result := dispatchTool(t, handler, call.tool, call.arguments)
		if result.IsError || result.RPCError != "" || len(result.Text) <= toolResultBoundBytes {
			t.Errorf("%s returned %d bytes (error %v): %.200q; want the full result, larger than the bound",
				call.tool, len(result.Text), result.IsError, result.Text)
		}
	}

	// The same requests through the client the engine uses.
	endpoint := httptest.NewServer(handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)
	ctx := t.Context()
	if page, err := client.SearchEventsPage(ctx, mcpclient.SearchParams{IncludeUntimed: true, SortBy: "discovery", SortDescending: true, Limit: 500}); err != nil || len(page.Events) != 500 || !page.HasMore {
		t.Errorf("deterministic discovery page of 500: %v", err)
	}
	maxScore := 100
	if events, err := client.SearchEvents(ctx, mcpclient.SearchParams{Query: "file-", MaxScore: &maxScore, IncludeUntimed: true, Limit: 100, Offset: 100}); err != nil || len(events) != 100 {
		t.Errorf("candidate harvest page of 100: %d events, %v", len(events), err)
	}
	if seeds, err := client.GetHighScoreEventsUpTo(ctx, 50, 100, 500); err != nil || len(seeds.Events) != 500 {
		t.Errorf("high-score seeds in pages of 100: %v", err)
	}
	if events, err := client.GetHighScoreEvents(ctx, 50, 500); err != nil || len(events) != 500 {
		t.Errorf("high-score seeds in one page of 500: %d events, %v", len(events), err)
	}
	if events, err := client.GetEventsAroundTimeWithLimit(ctx, pivot, 10, 500); err != nil || len(events) != 500 {
		t.Errorf("temporal context of 500: %d events, %v", len(events), err)
	}
	if events, err := client.FindRelatedEventsWithWindow(ctx, pivot, 60, 100); err != nil || len(events) != 100 {
		t.Errorf("related events, limit 100: %d events, %v", len(events), err)
	}
	if _, err := client.FindRelatedEvents(ctx, pivot, "entity", 50); err != nil {
		t.Errorf("linked context, limit 50: %v", err)
	}
	if neighborhood, err := client.GetLogLineNeighborhood(ctx, line, 100, 100); err != nil || len(neighborhood.Events) != 100 {
		t.Errorf("log-line neighborhood, radius 100, limit 100: %v", err)
	}
	if event, err := client.GetEvent(ctx, huge); err != nil || len(event.RawObject) < 300*1024 {
		t.Errorf("get_event of a 300 KiB event: %v", err)
	}
	if _, err := client.GetCaseInfo(ctx); err != nil {
		t.Errorf("get_case_info: %v", err)
	}
}
