package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// scanStateEvent is one event of the scan-state response fixture. Its
// identity spelling differs from meta.json where the comment says so.
type scanStateEvent struct {
	hostname, scanID, objectType, at string
}

var scanStateEvents = []scanStateEvent{
	{"HOST-A", "scan-a", "file", "2026-03-01T10:00:00Z"},         // complete: the host matches case-insensitively
	{" host-a ", "scan-a ", "process", "2026-03-01T11:00:00Z"},   // complete: spaces are trimmed
	{"host-a\t", "scan-a", "file", "2026-03-01T12:00:00Z"},       // complete: other whitespace is trimmed too
	{"host-a", "scan-other", "file", "2026-03-01T13:00:00Z"},     // unknown: another scan of a known host
	{"host-b", "scan-b", "registry key", "2026-03-02T10:00:00Z"}, // unfinished: receiving while open, partial once sealed
	{"host-b", "scan-b", "file", "2026-03-02T11:00:00Z"},         // unfinished
	{"host-b", "SCAN-B", "file", "2026-03-02T12:00:00Z"},         // unknown: scan IDs are case-sensitive
	{"host-c", "scan-c", "process", "2026-03-02T13:00:00Z"},      // unknown: meta.json lists the scan twice
	{"Höst-E", "scan-e", "file", "2026-03-03T10:00:00Z"},         // complete: non-ASCII case folding
	{"", "", "file", "2026-03-03T11:00:00Z"},                     // unknown: no identity
	{"host-f", "scan-f", "service", "2026-03-03T12:00:00Z"},      // unknown: not in meta.json
}

// scanStateScans is the scan inventory of meta.json: it spells identities
// differently from the events and lists host-c's scan twice, which makes it
// ambiguous. host-g's scan has no events, and the last entry has no host.
var scanStateScans = []timeline.IngestionScanMeta{
	{ScanEvidence: timeline.ScanEvidence{Hostname: "host-a", ScanID: "scan-a", FinishObserved: true}, Coverage: "complete", PopulationEligible: true},
	{ScanEvidence: timeline.ScanEvidence{Hostname: " HOST-B ", ScanID: " scan-b "}, Coverage: "unknown"},
	{ScanEvidence: timeline.ScanEvidence{Hostname: "host-c", ScanID: "scan-c", FinishObserved: true}},
	{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-C", ScanID: "scan-c"}},
	{ScanEvidence: timeline.ScanEvidence{Hostname: "HÖST-E", ScanID: "scan-e", FinishObserved: true}},
	{ScanEvidence: timeline.ScanEvidence{Hostname: "host-g", ScanID: "scan-g"}},
	{ScanEvidence: timeline.ScanEvidence{Hostname: "", ScanID: "scan-z", FinishObserved: true}},
}

// newScanStateCaseHost activates a case with scanStateEvents through the
// service routes. With a lifecycle, meta.json describes a receiver case with
// scanStateScans; without one, it is a file import without scans.
func newScanStateCaseHost(t *testing.T, lifecycle string) http.Handler {
	t.Helper()
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := filepath.Join(casesDir, "scan-states")
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for index, event := range scanStateEvents {
		at, err := time.Parse(time.RFC3339, event.at)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("%016x", index+1)
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: at, TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: event.objectType, Title: id, Entity: id, RawObject: `{}`,
			Hostname: event.hostname, ScanID: event.scanID, Score: 10 * (index + 1),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	meta := &timeline.CaseMeta{CaseName: "scan-states", InputBytes: 4096, SourceFormat: "thor_log"}
	if lifecycle != "" {
		meta.Ingestion = &timeline.IngestionMeta{
			NetworkReceived: true, Lifecycle: lifecycle, Records: 11, MaterializedRecords: 11,
			Scans: scanStateScans,
		}
	} else {
		meta.Hostnames = []string{"host-a", "host-b"}
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return mux
}

func getScanStateResponse(t *testing.T, handler http.Handler, path string) []byte {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d: %s", path, response.Code, response.Body.String())
	}
	return response.Body.Bytes()
}

// compactJSON re-encodes a response, so maps print with sorted keys.
func compactJSON(t *testing.T, body []byte) string {
	t.Helper()
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// eventScanStates lists an event page as "id:scan_state" in ID order, with the total.
func eventScanStates(t *testing.T, body []byte) string {
	t.Helper()
	var page struct {
		Events []struct {
			EventID   string `json:"event_id"`
			ScanState string `json:"scan_state"`
		} `json:"events"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	rows := make([]string, 0, len(page.Events))
	for _, event := range page.Events {
		rows = append(rows, strings.TrimLeft(event.EventID, "0")+":"+event.ScanState)
	}
	sort.Strings(rows)
	return fmt.Sprintf("total=%d %s", page.Total, strings.Join(rows, " "))
}

// The facet counts, event pages and histograms classify events by scan state
// from host and scan identities. These responses are pinned as they were
// before the facet count stopped evaluating one OR term per known scan, except
// that event 3, whose host ends in a tab, now counts as complete everywhere,
// as its row label always said.
func TestScanStateResponsesArePinned(t *testing.T) {
	const counts = "/api/filtered-counts?include_untimed=true"
	const events = "/api/events?include_untimed=true&limit=100"
	const buckets = "/api/buckets-by-type?bucket=day"
	tests := []struct {
		lifecycle string
		path      string
		want      string
		page      bool
	}{
		{"open", counts, `{"hostnames":{" host-a ":1,"(unknown)":1,"HOST-A":1,"Höst-E":1,"host-a":1,"host-a\t":1,"host-b":3,"host-c":1,"host-f":1},"object_types":{"file":7,"process":2,"registry key":1,"service":1},"record_kinds":{"(empty)":11},"scan_states":{"complete":4,"receiving":2,"unknown":5},"time_bases":{"(empty)":11},"time_kinds":{"MODIFIED":11}}`, false},
		{"open", counts + "&scan_states=complete", `{"hostnames":{" host-a ":1,"HOST-A":1,"Höst-E":1,"host-a\t":1},"object_types":{"file":3,"process":1},"record_kinds":{"(empty)":4},"scan_states":{"complete":4,"receiving":2,"unknown":5},"time_bases":{"(empty)":4},"time_kinds":{"MODIFIED":4}}`, false},
		{"open", counts + "&scan_states=unknown", `{"hostnames":{"(unknown)":1,"host-a":1,"host-b":1,"host-c":1,"host-f":1},"object_types":{"file":3,"process":1,"service":1},"record_kinds":{"(empty)":5},"scan_states":{"complete":4,"receiving":2,"unknown":5},"time_bases":{"(empty)":5},"time_kinds":{"MODIFIED":5}}`, false},
		{"open", counts + "&scan_states=receiving,unknown&scan_state_mode=exclude", `{"hostnames":{" host-a ":1,"HOST-A":1,"Höst-E":1,"host-a\t":1},"object_types":{"file":3,"process":1},"record_kinds":{"(empty)":4},"scan_states":{"complete":4,"receiving":2,"unknown":5},"time_bases":{"(empty)":4},"time_kinds":{"MODIFIED":4}}`, false},
		{"open", counts + "&hostnames=host-b&scan_states=receiving", `{"hostnames":{"host-b":2},"object_types":{"file":1,"registry key":1},"record_kinds":{"(empty)":2},"scan_states":{"receiving":2,"unknown":1},"time_bases":{"(empty)":2},"time_kinds":{"MODIFIED":2}}`, false},
		{"open", counts + "&object_types=file", `{"hostnames":{"(unknown)":1,"HOST-A":1,"Höst-E":1,"host-a":1,"host-a\t":1,"host-b":2},"object_types":{"file":7,"process":2,"registry key":1,"service":1},"record_kinds":{"(empty)":7},"scan_states":{"complete":3,"receiving":1,"unknown":3},"time_bases":{"(empty)":7},"time_kinds":{"MODIFIED":7}}`, false},
		{"open", counts + "&from=2026-03-02T00:00:00Z&to=2026-03-02T23:59:59Z", `{"hostnames":{"host-b":3,"host-c":1},"object_types":{"file":2,"process":1,"registry key":1},"record_kinds":{"(empty)":4},"scan_states":{"receiving":2,"unknown":2},"time_bases":{"(empty)":4},"time_kinds":{"MODIFIED":4}}`, false},
		{"open", events + "&scan_states=receiving", `total=2 5:receiving 6:receiving`, true},
		{"open", events + "&scan_states=unknown", `total=5 4:unknown 7:unknown 8:unknown a:unknown b:unknown`, true},
		{"open", events + "&scan_states=complete&scan_state_mode=exclude", `total=7 4:unknown 5:receiving 6:receiving 7:unknown 8:unknown a:unknown b:unknown`, true},
		{"open", buckets + "&scan_states=complete", `[{"bucket":"2026-03-01T00:00:00Z","hostname_counts":{" host-a ":1,"HOST-A":1,"host-a\t":1},"latest_ts":"2026-03-01T12:00:00Z","max_score":30,"total":3,"type_counts":{"file":2,"process":1}},{"bucket":"2026-03-03T00:00:00Z","hostname_counts":{"Höst-E":1},"latest_ts":"2026-03-03T10:00:00Z","max_score":90,"total":1,"type_counts":{"file":1}}]`, false},
		{"published", counts, `{"hostnames":{" host-a ":1,"(unknown)":1,"HOST-A":1,"Höst-E":1,"host-a":1,"host-a\t":1,"host-b":3,"host-c":1,"host-f":1},"object_types":{"file":7,"process":2,"registry key":1,"service":1},"record_kinds":{"(empty)":11},"scan_states":{"complete":4,"partial":2,"unknown":5},"time_bases":{"(empty)":11},"time_kinds":{"MODIFIED":11}}`, false},
		{"published", counts + "&scan_states=partial", `{"hostnames":{"host-b":2},"object_types":{"file":1,"registry key":1},"record_kinds":{"(empty)":2},"scan_states":{"complete":4,"partial":2,"unknown":5},"time_bases":{"(empty)":2},"time_kinds":{"MODIFIED":2}}`, false},
		{"published", events + "&scan_states=partial,complete", `total=6 1:complete 2:complete 3:complete 5:partial 6:partial 9:complete`, true},
		{"", counts, `{"hostnames":{" host-a ":1,"(unknown)":1,"HOST-A":1,"Höst-E":1,"host-a":1,"host-a\t":1,"host-b":3,"host-c":1,"host-f":1},"object_types":{"file":7,"process":2,"registry key":1,"service":1},"record_kinds":{"(empty)":11},"scan_states":{"unknown":11},"time_bases":{"(empty)":11},"time_kinds":{"MODIFIED":11}}`, false},
		{"", counts + "&scan_states=unknown", `{"hostnames":{" host-a ":1,"(unknown)":1,"HOST-A":1,"Höst-E":1,"host-a":1,"host-a\t":1,"host-b":3,"host-c":1,"host-f":1},"object_types":{"file":7,"process":2,"registry key":1,"service":1},"record_kinds":{"(empty)":11},"scan_states":{"unknown":11},"time_bases":{"(empty)":11},"time_kinds":{"MODIFIED":11}}`, false},
		{"", counts + "&scan_states=complete", `{"hostnames":{},"object_types":{},"record_kinds":{},"scan_states":{"unknown":11},"time_bases":{},"time_kinds":{}}`, false},
		{"", events + "&scan_states=complete&scan_state_mode=exclude", `total=11 1:unknown 2:unknown 3:unknown 4:unknown 5:unknown 6:unknown 7:unknown 8:unknown 9:unknown a:unknown b:unknown`, true},
	}
	handlers := map[string]http.Handler{}
	for _, test := range tests {
		if _, ok := handlers[test.lifecycle]; !ok {
			handlers[test.lifecycle] = newScanStateCaseHost(t, test.lifecycle)
		}
	}
	for _, test := range tests {
		name := test.lifecycle
		if name == "" {
			name = "file import"
		}
		t.Run(name+" "+test.path, func(t *testing.T) {
			body := getScanStateResponse(t, handlers[test.lifecycle], test.path)
			got := compactJSON(t, body)
			if test.page {
				got = eventScanStates(t, body)
			}
			if got != test.want {
				t.Errorf("GET %s\n got %s\nwant %s", test.path, got, test.want)
			}
		})
	}
}
