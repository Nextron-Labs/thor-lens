package storage

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// searchReasonsEngine opens a case whose findings name their rule, their
// indicator and their matched string only in the detection reasons, as THOR
// JSON Log v3 and the audit trail write them.
func searchReasonsEngine(t *testing.T) *DuckDBEngine {
	t.Helper()
	base := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	event := func(offset int, id, entity, rawObject, rawReasons string, score int) timeline.Event {
		return timeline.Event{
			EventID: id, ObjectID: id,
			Ts:          base.Add(time.Duration(offset) * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: "file", Title: "file", Entity: entity,
			RawObject: rawObject, RawReasons: rawReasons, Score: score,
		}
	}
	return operationsHostTestEngine(t, []timeline.Event{
		event(0, "yara", "test.exe", `{"type":"file","path":"C:\\inetpub\\test.exe"}`,
			`[{"type":"reason","summary":"YARA rule MAL_Metasploit_Dropper_Payload_Gen_Sep18 / Detects small malicious droppers","signature":{"rule_name":"MAL_Metasploit_Dropper_Payload_Gen_Sep18","kind":"YARA Rule","score":80}}]`, 84),
		// THOR writes the name of this indicator with the typing error.
		event(1, "filename-ioc", "msadce.dll", `{"type":"file","path":"C:\\Program Files\\Common Files\\System\\msadc\\msadce.dll"}`,
			`[{"type":"reason","summary":"Supicious EXE locations","signature":{"kind":"Filename IOC","score":65},"matched":[{"data":"/Program Files/Common Files/System/msadc/msadce.dll","field":"/path","offset":4}]}]`, 65),
		// The matched string is a path, which JSON writes with doubled
		// backslashes, and it differs from the path of the object.
		event(2, "matched-string", "run.lnk", `{"type":"file","path":"C:\\Users\\alice\\run.lnk"}`,
			`[{"type":"reason","summary":"Sigma rule Suspicious Shortcut Target","matched":[{"data":"C:\\ProgramData\\Updates\\stage.ps1","field":"/target"}]}]`, 70),
		event(3, "no-reasons", "notes.txt", `{"type":"file","path":"C:\\Users\\alice\\notes.txt"}`, "", 0),
		event(4, "null-reasons", "todo.txt", `{"type":"file","path":"C:\\Users\\alice\\todo.txt"}`, "null", 0),
	})
}

func TestSearchMatchesDetectionReasons(t *testing.T) {
	engine := searchReasonsEngine(t)
	ctx := context.Background()
	all, err := engine.GetEventsContext(ctx, EventsFilter{Limit: 100})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	scope := eventIDsOf(all.Events)
	tests := []struct {
		search string
		want   []string
	}{
		{"MAL_Metasploit_Dropper_Payload_Gen_Sep18", []string{"yara"}},
		{"metasploit_dropper", []string{"yara"}},
		{"Detects small malicious droppers", []string{"yara"}},
		{"Supicious EXE locations", []string{"filename-ioc"}},
		{"Filename IOC", []string{"filename-ioc"}},
		{"/System/msadc/msadce.dll", []string{"filename-ioc"}},
		// A path matches as it reads, inside the reasons as inside the
		// raw object.
		{`ProgramData\Updates\stage.ps1`, []string{"matched-string"}},
		{`programdata\UPDATES`, []string{"matched-string"}},
		// The spelling of the rule decides, not the one of the word.
		{"Suspicious EXE", nil},
		{"Suspicious Shortcut", []string{"matched-string"}},
		{`C:\Users\alice`, []string{"matched-string", "no-reasons", "null-reasons"}},
	}
	for _, test := range tests {
		t.Run(test.search, func(t *testing.T) {
			filter := EventsFilter{Search: test.search, Limit: 100}
			result, err := engine.GetEventsContext(ctx, filter)
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			got := sortedIDs(result.Events)
			if !slices.Equal(got, test.want) || result.Total != int64(len(test.want)) {
				t.Fatalf("events = %v (total %d), want %v", got, result.Total, test.want)
			}

			// The facet counts, the histogram and the search within a
			// Case lane agree with the event list.
			counts, err := engine.GetFilteredCountsWithFilterContext(ctx, filter)
			if err != nil {
				t.Fatalf("GetFilteredCountsWithFilterContext() error = %v", err)
			}
			var counted int64
			for _, count := range counts.ObjectTypes {
				counted += count
			}
			buckets, err := engine.GetBucketsWithFilterContext(ctx, "day", filter)
			if err != nil {
				t.Fatalf("GetBucketsWithFilterContext() error = %v", err)
			}
			var bucketed int64
			for _, bucket := range buckets {
				bucketed += bucket.Count
			}
			if counted != result.Total || bucketed != result.Total {
				t.Errorf("facet rows = %d, histogram rows = %d, want %d", counted, bucketed, result.Total)
			}
			matched, err := engine.SearchEventIDsContext(ctx, scope, test.search)
			if err != nil {
				t.Fatalf("SearchEventIDsContext() error = %v", err)
			}
			slices.Sort(matched)
			if !slices.Equal(matched, test.want) {
				t.Errorf("SearchEventIDsContext() = %v, want %v", matched, test.want)
			}
		})
	}
}

// An exclusion filter hides by entity, title and raw object. A rule name
// would hide every finding of that rule, the strong ones included, so the
// reasons stay outside it.
func TestExclusionDoesNotReadDetectionReasons(t *testing.T) {
	engine := searchReasonsEngine(t)
	ctx := context.Background()
	for _, pattern := range []string{"MAL_Metasploit_Dropper_Payload_Gen_Sep18", "Supicious EXE locations", `ProgramData\Updates\stage.ps1`} {
		visible, err := engine.GetEventsContext(ctx, EventsFilter{ExclusionPatterns: []string{pattern}, Limit: 100})
		if err != nil {
			t.Fatalf("GetEventsContext(%q) error = %v", pattern, err)
		}
		if visible.Total != 5 {
			t.Errorf("exclusion %q leaves %d of 5 events", pattern, visible.Total)
		}
		matches, err := engine.CountExclusionMatchesContext(ctx, pattern)
		if err != nil {
			t.Fatalf("CountExclusionMatchesContext(%q) error = %v", pattern, err)
		}
		if matches.HiddenRows != 0 {
			t.Errorf("exclusion %q would hide %d events, want none", pattern, matches.HiddenRows)
		}
	}
}
