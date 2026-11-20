package storage

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// searchRawEncodingBase is the time of the first searchRawEncodingEngine row.
var searchRawEncodingBase = time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)

// searchRawEncodingEngine opens a case whose raw objects and references are
// JSON as THOR writes it: backslashes, quotes and control characters are
// escaped, and so are <, > and &. Some rows hold a text only there.
func searchRawEncodingEngine(t *testing.T) *DuckDBEngine {
	t.Helper()
	event := func(offset int, id, objectType, entity, rawObject, rawReferences string, score int) timeline.Event {
		return timeline.Event{
			EventID: id, ObjectID: id,
			Ts:          searchRawEncodingBase.Add(time.Duration(offset) * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: objectType, Title: objectType, Entity: entity,
			RawObject: rawObject, RawReferences: rawReferences, Score: score,
		}
	}
	return operationsHostTestEngine(t, []timeline.Event{
		// The path is only in the command line, inside the raw object.
		event(0, "raw-only", "process", `C:\Windows\System32\svchost.exe`,
			`{"type":"process","image":"C:\\Windows\\System32\\svchost.exe","command_line":"C:\\Windows\\System32\\cmd.exe /c whoami"}`, "", 75),
		event(1, "entity", "file", `C:\Windows\System32\cmd.exe`,
			`{"type":"file","path":"C:\\Windows\\System32\\cmd.exe"}`, "", 10),
		// The path is only in the source reference.
		event(2, "reference-only", "log line", "service started",
			`{"type":"log line","line":"service started"}`,
			`[{"target_id":"File:C:\\Windows\\System32\\cmd.exe","relation_name":"origin"}]`, 0),
		event(3, "quoted", "log line", "log",
			`{"type":"log line","line":"user said \"run now\" twice"}`, "", 0),
		event(4, "markup", "log line", "web request",
			`{"type":"log line","line":"GET /?q=\u003cscript\u003ealert(1)\u003c/script\u003e \u0026 more"}`, "", 0),
		event(5, "tab", "log line", "table row",
			`{"type":"log line","line":"col1\tcol2"}`, "", 0),
		event(6, "percent", "file", "data.bin",
			`{"type":"file","path":"D:\\backup\\100%\\data.bin"}`, "", 0),
		event(7, "percent-like", "file", "data.bin",
			`{"type":"file","path":"D:\\backup\\100X\\data.bin"}`, "", 0),
		event(8, "unrelated", "file", `C:\Users\alice\notes.txt`,
			`{"type":"file","path":"C:\\Users\\alice\\notes.txt"}`, "", 0),
		event(9, "non-ascii", "file", "straße.txt",
			`{"type":"file","path":"C:\\Users\\jürgen\\straße.txt"}`, "", 0),
	})
}

func sortedIDs(events []EventRow) []string {
	ids := eventIDsOf(events)
	slices.Sort(ids)
	return ids
}

func TestSearchMatchesTextThatOnlyTheRawRecordEncodes(t *testing.T) {
	engine := searchRawEncodingEngine(t)
	tests := []struct {
		search string
		want   []string
	}{
		{`System32\cmd.exe`, []string{"entity", "raw-only", "reference-only"}},
		{`system32\CMD.EXE`, []string{"entity", "raw-only", "reference-only"}},
		{`said "run now"`, []string{"quoted"}},
		{`<script>`, []string{"markup"}},
		{`</script> & more`, []string{"markup"}},
		{"col1\tcol2", []string{"tab"}},
		// The encoded term escapes LIKE wildcards as the plain term does.
		{`100%\data.bin`, []string{"percent"}},
		// Case is ignored beyond ASCII, as for the other columns.
		{`\Users\JÜRGEN`, []string{"non-ascii"}},
	}
	for _, test := range tests {
		t.Run(test.search, func(t *testing.T) {
			result, err := engine.GetEventsContext(context.Background(), EventsFilter{Search: test.search, Limit: 100})
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if got := sortedIDs(result.Events); !slices.Equal(got, test.want) || result.Total != int64(len(test.want)) {
				t.Errorf("events = %v (total %d), want %v", got, result.Total, test.want)
			}
		})
	}
}

func TestSearchPlainTermIsUnchanged(t *testing.T) {
	engine := searchRawEncodingEngine(t)
	tests := []struct {
		search string
		want   []string
	}{
		{"cmd.exe", []string{"entity", "raw-only", "reference-only"}},
		{"WHOAMI", []string{"raw-only"}},
		{"100%", []string{"percent"}},
		// A plain term still matches the raw JSON text as stored, quotes
		// and escapes included.
		{`"line":"service started"`, []string{"reference-only"}},
		{`D:\\backup`, []string{"percent", "percent-like"}},
	}
	for _, test := range tests {
		t.Run(test.search, func(t *testing.T) {
			result, err := engine.GetEventsContext(context.Background(), EventsFilter{Search: test.search, Limit: 100})
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if got := sortedIDs(result.Events); !slices.Equal(got, test.want) || result.Total != int64(len(test.want)) {
				t.Errorf("events = %v (total %d), want %v", got, result.Total, test.want)
			}
		})
	}

	// A term that JSON writes as it is binds only the plain pattern, as
	// before: one per searched column and one per excluded column.
	if _, args, next := appendSearchFilter("", nil, 1, "powershell"); len(args) != 7 || next != 8 {
		t.Errorf("search binds %d arguments up to $%d, want 7 up to $7", len(args), next-1)
	}
	if _, args, next := appendExclusionFilter("", nil, 1, []string{"powershell"}); len(args) != 3 || next != 4 {
		t.Errorf("exclusion binds %d arguments up to $%d, want 3 up to $4", len(args), next-1)
	}
}

// TestExclusionHidesTextThatOnlyTheRawRecordEncodes checks that a pattern
// hides the rows that hold it only inside the raw object, and that every
// query applying the exclusion predicate agrees on those rows.
func TestExclusionHidesTextThatOnlyTheRawRecordEncodes(t *testing.T) {
	engine := searchRawEncodingEngine(t)
	ctx := context.Background()
	all, err := engine.GetEventsContext(ctx, EventsFilter{Limit: 100})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	tests := []struct {
		pattern  string
		hidden   []string
		maxScore float64
	}{
		// An exclusion does not look at references.
		{`System32\cmd.exe`, []string{"entity", "raw-only"}, 75},
		{`SAID "RUN NOW"`, []string{"quoted"}, 0},
		{`<script>`, []string{"markup"}, 0},
		{`100%\data.bin`, []string{"percent"}, 0},
	}
	for _, test := range tests {
		t.Run(test.pattern, func(t *testing.T) {
			filter := EventsFilter{ExclusionPatterns: []string{test.pattern}, Limit: 100}
			visible, err := engine.GetEventsContext(ctx, filter)
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			var hidden []string
			for _, id := range sortedIDs(all.Events) {
				if !slices.Contains(eventIDsOf(visible.Events), id) {
					hidden = append(hidden, id)
				}
			}
			if !slices.Equal(hidden, test.hidden) || visible.Total != all.Total-int64(len(test.hidden)) {
				t.Fatalf("hidden = %v (visible total %d of %d), want %v", hidden, visible.Total, all.Total, test.hidden)
			}

			matches, err := engine.CountExclusionMatchesContext(ctx, test.pattern)
			if err != nil {
				t.Fatalf("CountExclusionMatchesContext() error = %v", err)
			}
			if matches.HiddenRows != int64(len(test.hidden)) || matches.TotalRows != all.Total ||
				matches.MaxHiddenScore == nil || *matches.MaxHiddenScore != test.maxScore {
				t.Errorf("CountExclusionMatchesContext() = %+v (max %v), want %d of %d hidden, max %v",
					*matches, matches.MaxHiddenScore, len(test.hidden), all.Total, test.maxScore)
			}

			for _, id := range sortedIDs(all.Events) {
				hiding, err := engine.ExclusionPatternsHidingEventContext(ctx, id, []string{test.pattern})
				if err != nil {
					t.Fatalf("ExclusionPatternsHidingEventContext(%s) error = %v", id, err)
				}
				if got, want := len(hiding) == 1, slices.Contains(test.hidden, id); got != want {
					t.Errorf("ExclusionPatternsHidingEventContext(%s) = %v, want hidden %v", id, hiding, want)
				}
			}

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
			if counted != visible.Total || bucketed != visible.Total {
				t.Errorf("facet rows = %d, histogram rows = %d, want %d", counted, bucketed, visible.Total)
			}
		})
	}

	// The count of search hits outside the date range applies both
	// predicates too.
	result, err := engine.GetEventsContext(ctx, EventsFilter{
		Search:            `System32\cmd.exe`,
		ExclusionPatterns: []string{`System32\cmd.exe /c`},
		MinDate:           searchRawEncodingBase.Add(time.Hour).Format(time.RFC3339),
		Limit:             100,
	})
	if err != nil {
		t.Fatalf("GetEventsContext(hidden by date) error = %v", err)
	}
	if len(result.Events) != 0 || result.HiddenByTimeRange != 2 {
		t.Errorf("events = %v, hidden by time range = %d, want none and 2", eventIDsOf(result.Events), result.HiddenByTimeRange)
	}
}
