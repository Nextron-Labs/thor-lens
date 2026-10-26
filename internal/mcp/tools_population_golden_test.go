package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

var updatePopulationGolden = flag.Bool("update-population-golden", false, "rewrite testdata/population_tools_golden.json from the current output")

const populationGoldenFile = "testdata/population_tools_golden.json"

// populationGoldenCall is one recorded tool call: its arguments and the
// complete JSON text the tool returned, error results included.
type populationGoldenCall struct {
	Name      string          `json:"name"`
	Tool      string          `json:"tool"`
	Arguments map[string]any  `json:"arguments"`
	IsError   bool            `json:"is_error,omitempty"`
	Output    json.RawMessage `json:"output"`
}

// TestMCPPopulationToolsMatchGoldenOutput pins the complete output of
// get_event_statistics, find_hosts and get_host for a range of conditions,
// limits and hosts, so a change to the population queries must return the same
// JSON. Rewrite the file with -update-population-golden only for an intended
// output change.
func TestMCPPopulationToolsMatchGoldenOutput(t *testing.T) {
	handler := newPopulationGoldenHandler(t)
	calls := []populationGoldenCall{
		{Name: "statistics query", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}}},
		{Name: "statistics query limit 1", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "distribution_limit": 1, "sample_limit": 1}},
		{Name: "statistics query limit 2", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "distribution_limit": 2, "sample_limit": 3}},
		{Name: "statistics query limit 3", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "distribution_limit": 3}},
		{Name: "statistics query limit 20", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "distribution_limit": 20, "sample_limit": 20}},
		{Name: "statistics every assessment", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"record_kind": "ASSESSMENT"}}, "distribution_limit": 4, "sample_limit": 20}},
		{Name: "statistics exact object type", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"object_type": "FILE"}}}},
		{Name: "statistics exact module", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"module": "processcheck"}}, "distribution_limit": 3}},
		{Name: "statistics exact object path", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"object.path": `C:\Tools\tool03.exe`}}}},
		{Name: "statistics min score", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "finding", "min_score": 40}}},
		{Name: "statistics max score detection bearing", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool", "max_score": 50, "detection_bearing": true}}},
		{Name: "statistics not detection bearing", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tool", "detection_bearing": false}, "distribution_limit": 2}},
		{Name: "statistics edge artifacts", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "edge"}, "distribution_limit": 20, "sample_limit": 20}},
		{Name: "statistics pivot", Tool: "get_event_statistics", Arguments: map[string]any{"event_id": populationGoldenEventID(3)}},
		{Name: "statistics pivot fields", Tool: "get_event_statistics", Arguments: map[string]any{"event_id": populationGoldenEventID(5), "match_fields": []any{"object_type", "module"}}},
		{Name: "statistics no match", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "no-such-evidence"}}},
		{Name: "hosts query", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}}},
		{Name: "hosts query page 1", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "limit": 1}},
		{Name: "hosts query page 2", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "limit": 2, "offset": 1}},
		{Name: "hosts query past the end", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tool"}, "offset": 10}},
		{Name: "hosts every assessment", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"record_kind": "assessment"}}}},
		{Name: "hosts exact process", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"exact": map[string]any{"object_type": "process"}}}},
		{Name: "hosts pivot", Tool: "find_hosts", Arguments: map[string]any{"event_id": populationGoldenEventID(3)}},
		{Name: "hosts no match", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "no-such-evidence"}}},
		{Name: "hosts tie", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tie"}}},
		{Name: "hosts tie page", Tool: "find_hosts", Arguments: map[string]any{"condition": map[string]any{"query": "tie"}, "limit": 2, "offset": 1}},
		{Name: "statistics tie", Tool: "get_event_statistics", Arguments: map[string]any{"condition": map[string]any{"query": "tie"}, "distribution_limit": 1, "sample_limit": 2}},
		{Name: "host a", Tool: "get_host", Arguments: map[string]any{"hostname": "host-a"}},
		{Name: "host a scan", Tool: "get_host", Arguments: map[string]any{"hostname": "HOST-A", "scan_id": "scan-a2", "min_score": 0}},
		{Name: "host b all findings", Tool: "get_host", Arguments: map[string]any{"hostname": "host-b", "min_score": 0, "finding_limit": 50}},
		{Name: "host c high findings", Tool: "get_host", Arguments: map[string]any{"hostname": "HOST-C", "min_score": 80, "finding_limit": 1}},
		{Name: "host d event only", Tool: "get_host", Arguments: map[string]any{"hostname": "HOST-D", "finding_limit": 3}},
		{Name: "host f metadata only", Tool: "get_host", Arguments: map[string]any{"hostname": "host-f"}},
		{Name: "host unknown scan", Tool: "get_host", Arguments: map[string]any{"hostname": "HOST-A", "scan_id": "missing-scan"}},
		{Name: "host missing", Tool: "get_host", Arguments: map[string]any{"hostname": "no-such-host"}},
	}
	for index := range calls {
		calls[index].IsError, calls[index].Output = runPopulationGoldenCall(t, handler, calls[index].Tool, calls[index].Arguments)
	}
	got, err := json.MarshalIndent(calls, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *updatePopulationGolden {
		if err := os.MkdirAll(filepath.Dir(populationGoldenFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(populationGoldenFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(populationGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-population-golden): %v", populationGoldenFile, err)
	}
	if bytes.Equal(got, want) {
		return
	}
	var wantCalls []populationGoldenCall
	if err := json.Unmarshal(want, &wantCalls); err != nil {
		t.Fatalf("decode %s: %v", populationGoldenFile, err)
	}
	if len(wantCalls) != len(calls) {
		t.Fatalf("%s records %d calls, the test makes %d", populationGoldenFile, len(wantCalls), len(calls))
	}
	for index, call := range calls {
		gotCall, _ := json.MarshalIndent(call, "", "  ")
		wantCall, _ := json.MarshalIndent(wantCalls[index], "", "  ")
		if !bytes.Equal(gotCall, wantCall) {
			t.Errorf("%s (%s) differs from %s\n%s", call.Name, call.Tool, populationGoldenFile, firstPopulationGoldenDifference(string(wantCall), string(gotCall)))
		}
	}
}

func runPopulationGoldenCall(t *testing.T, handler *Handler, name string, arguments map[string]any) (bool, json.RawMessage) {
	t.Helper()
	tool := handler.server.GetTool(name)
	if tool == nil {
		t.Fatalf("%s is not registered", name)
	}
	// Round-trip the arguments through JSON so numbers arrive as a client
	// sends them.
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	result, err := tool.Handler(context.Background(), callArgs(decoded))
	result = mustCall(t, result, err)
	if len(result.Content) != 1 {
		t.Fatalf("%s returned %d content items, want 1", name, len(result.Content))
	}
	text, ok := result.Content[0].(mcpgo.TextContent)
	if !ok {
		t.Fatalf("%s returned %T, want text content", name, result.Content[0])
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(text.Text), "", "  "); err != nil {
		t.Fatalf("%s returned invalid JSON: %v", name, err)
	}
	return result.IsError, json.RawMessage(indented.Bytes())
}

func firstPopulationGoldenDifference(want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	for index := 0; index < len(wantLines) || index < len(gotLines); index++ {
		var wantLine, gotLine string
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if wantLine != gotLine {
			return fmt.Sprintf("first difference at line %d:\n want: %s\n  got: %s", index+1, wantLine, gotLine)
		}
	}
	return "no line differs"
}

func populationGoldenEventID(index int) string {
	return fmt.Sprintf("%016x", 0x1000+index)
}

// newPopulationGoldenHandler builds a case whose evidence exercises every part
// of the population analysis: repeated scans, mixed-case and padded hostnames,
// rows without a host or scan, source records with several timeline rows that
// differ in score and title, legacy rows without provenance, every
// detection-bearing branch, every score band, artifact path and hash
// fallbacks, invalid JSON, and ties in every ranking.
func newPopulationGoldenHandler(t *testing.T) *Handler {
	t.Helper()
	caseDir := filepath.Join(t.TempDir(), "case")
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	hosts := []struct{ hostname, scanID string }{
		{"HOST-A", "scan-a1"}, {"HOST-B", "scan-b1"}, {"HOST-C", "scan-c1"}, {"HOST-D", "scan-d1"},
		{"host-a", "scan-a2"}, {" HOST-B ", "scan-b1"}, {"HOST-C", ""}, {"", "scan-x"}, {"", ""},
	}
	reasons := []string{`[]`, `{"rule":"r"}`, `[{"signature":{"score":80}}]`, `not json`, `null`, `{}`}
	modules := []string{"Files", "ProcessCheck", "", "Files", "Autoruns"}
	var events []timeline.Event
	next := 0
	add := func(event timeline.Event) {
		event.EventID = populationGoldenEventID(next)
		event.Ts = base.Add(time.Duration(next) * time.Minute)
		next++
		events = append(events, event)
	}
	for index := 0; index < 36; index++ {
		host := hosts[index%len(hosts)]
		toolIndex := (index * 7) % 13
		path := fmt.Sprintf(`C:\Tools\tool%02d.exe`, toolIndex)
		object := map[string]any{"type": "file", "path": path, "hashes": map[string]any{"sha256": fmt.Sprintf("%064x", toolIndex)}}
		switch index % 4 {
		case 1:
			object["hashes"] = map[string]any{"sha256": strings.ToUpper(fmt.Sprintf("%064x", toolIndex)), "md5": fmt.Sprintf("%032x", toolIndex%5)}
		case 2:
			object["image"] = map[string]any{"path": `C:\Image\` + path, "hashes": map[string]any{"sha1": fmt.Sprintf("%040x", toolIndex%3)}}
		}
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		objectType := "file"
		if index%5 == 0 {
			objectType = "process"
		} else if index == 17 {
			objectType = ""
		}
		event := timeline.Event{
			ObjectID: fmt.Sprintf("object-%02d", index), TsPrecision: "second", TimeKind: "MODIFIED",
			TimeBasis: timeline.TimeBasisArtifact, ObjectType: objectType,
			Title: fmt.Sprintf("Tool %d finding", index%7), Entity: path,
			RawObject: string(raw), RawReasons: reasons[index%len(reasons)], RawRecord: fmt.Sprintf(`{"record":%d,"object":%s}`, index, raw),
			Score: (index * 17) % 160, Hostname: host.hostname, Level: "Warning", Module: modules[index%len(modules)],
			ScanID: host.scanID, RecordKind: "assessment", SourceFile: "fleet.jsonl", SourceLine: int64(index + 1),
		}
		if index%9 == 4 {
			event.Entity = ""
		}
		if index%10 == 9 {
			// Legacy row without provenance: keyed by host, scan, object and record.
			event.SourceFile, event.SourceLine = "", 0
		}
		if index == 7 {
			event.RecordKind = "diagnostic"
			event.RawReasons = `[{"signature":{"score":90}}]`
		}
		add(event)
		if index%3 == 0 {
			// A second timeline row of the same source record.
			duplicate := event
			duplicate.TimeKind = "CREATED"
			if index%6 == 0 {
				duplicate.Score = event.Score + 5
				duplicate.Title = event.Title + " (created)"
			}
			add(duplicate)
		}
	}
	edges := []struct {
		hostname, scanID, title, entity, rawObject string
		score                                      int
	}{
		{"HOST-A", "scan-a1", "Edge invalid object", "edge-invalid", `{not json`, 55},
		{"HOST-A", "scan-a1", "Edge padded path", "edge-padded", `{"type":"file","path":"   ","image":{"path":" C:\\Edge\\image.exe ","hashes":{"md5":"ABCDEF0123456789ABCDEF0123456789"}}}`, 65},
		{"HOST-B", "scan-b1", "Edge numeric hash", "", `{"type":"file","path":"C:\\Edge\\numeric.exe","hashes":{"md5":12345,"sha1":" "}}`, 0},
		{"HOST-C", "scan-c1", "", "edge-untitled", `{"type":"file","path":"C:\\Edge\\untitled.exe","hashes":{"sha256":"  ` + strings.Repeat("ab", 32) + `  "}}`, 100},
		{"HOST-D", "scan-d1", "Edge array path", "edge-array", `{"type":"file","path":["a","b"],"hashes":{"sha256":{"nested":true}}}`, 101},
		{"", "", "Edge hostless", "edge-hostless", `{"type":"file","path":"C:\\Edge\\hostless.exe"}`, 85},
		// The smallest stored spelling of HOST-D is in its second scan group.
		{"host-d", "scan-d0", "Edge lowercase host", "edge-lowercase", `{"type":"file","path":"C:\\Edge\\lowercase.exe"}`, 30},
		// Hosts and values that tie on the maximum score, and all but HOST-D
		// also on the source-record count.
		{"HOST-D", "scan-d1", "Tie finding", "tie-b", `{"type":"file","path":"C:\\Tie\\b.exe"}`, 50},
		{"HOST-D", "scan-d1", "Tie finding", "tie-d", `{"type":"file","path":"C:\\Tie\\d.exe"}`, 40},
		{"HOST-C", "scan-c1", "Tie finding", "tie-a", `{"type":"file","path":"C:\\Tie\\a.exe"}`, 50},
		{"HOST-B", "scan-b1", "Tie finding", "tie-c", `{"type":"file","path":"C:\\Tie\\c.exe"}`, 50},
		{"HOST-A", "scan-a2", "Tie finding", "tie-a", `{"type":"file","path":"C:\\Tie\\a.exe"}`, 50},
	}
	for index, edge := range edges {
		add(timeline.Event{
			ObjectID: fmt.Sprintf("edge-%02d", index), TsPrecision: "second", TimeKind: "MODIFIED",
			TimeBasis: timeline.TimeBasisArtifact, ObjectType: "file", Title: edge.title, Entity: edge.entity,
			RawObject: edge.rawObject, RawReasons: `[{"signature":{"score":70}}]`, RawRecord: fmt.Sprintf(`{"edge":%d}`, index),
			Score: edge.score, Hostname: edge.hostname, Level: "Alert", Module: "Edge", ScanID: edge.scanID,
			RecordKind: "assessment", SourceFile: "edge.jsonl", SourceLine: int64(index + 1),
		})
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	first := base.Add(-time.Minute)
	last := base.Add(time.Hour)
	meta := &timeline.CaseMeta{
		CaseName: "population-golden", SourceFile: "network", ImportTime: base, ToolVersion: "test",
		InputLines: int64(len(events)), TimelineRows: int64(len(events)), SourceRecords: int64(len(events)),
		ObjectTypeCounts: map[string]int64{"file": int64(len(events))},
		Hostnames:        []string{"HOST-A", "HOST-B", "HOST-C", "HOST-D", "host-f"},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, Lifecycle: "open", Health: "healthy", Records: 40, MaterializedRecords: 40,
			FirstReceivedAt: &first, LastReceivedAt: &last,
			Scans: []timeline.IngestionScanMeta{
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a1", Records: 10, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a2", Records: 5, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "scan-b1", Records: 10, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "in_progress"},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-C", ScanID: "scan-c1", Records: 9, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_mismatch"},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-E", ScanID: "scan-e1", Records: 1, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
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
	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
