package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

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
		ingestion.Sources = append(ingestion.Sources, timeline.IngestionSourceMeta{
			Name: source, Hostname: hostname, ScanID: scanID, Records: 1000, Bytes: 4 << 20,
		})
		ingestion.Scans = append(ingestion.Scans, timeline.IngestionScanMeta{
			ScanRef: fmt.Sprintf("%064x", index), Hostname: hostname, ScanID: scanID, Records: 1000,
			FirstReceivedAt: &received, LastReceivedAt: &received, StartupObservedAt: &received, StartupTimeBasis: "thor_time",
			Assessments:         map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 900},
			Messages:            map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 983},
			ReportedAssessments: map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 900},
			ReportedMessages:    map[string]int64{"alert": 1, "warning": 4, "notice": 12, "info": 983},
			FinishObserved:      true, CompletionMarkerCount: 1, FinishObservedAt: &received, FinishEndTime: &received,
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
