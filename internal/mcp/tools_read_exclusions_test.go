package mcp

import (
	"reflect"
	"sort"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

const (
	evilObject     = `file:C:\Temp\evil.exe`
	backdoorObject = `file:C:\Windows\System32\backdoor.dll`
	calcObject     = `file:C:\Windows\System32\calc.exe`
)

// listedObjectIDs is the sorted object IDs of a tool's events list.
func listedObjectIDs(t *testing.T, result map[string]any) any {
	t.Helper()
	events, ok := result["events"].([]any)
	if !ok {
		t.Fatalf("result has no events list: %v", result)
	}
	ids := make([]string, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.(map[string]any)["object_id"].(string))
	}
	sort.Strings(ids)
	return ids
}

// summedField adds up field over the entries of the list under key.
func summedField(t *testing.T, result map[string]any, key, field string) float64 {
	t.Helper()
	entries, ok := result[key].([]any)
	if !ok {
		t.Fatalf("result has no %s list: %v", key, result)
	}
	sum := 0.0
	for _, entry := range entries {
		sum += entry.(map[string]any)[field].(float64)
	}
	return sum
}

// countsByName turns the counts list of get_object_type_counts or
// get_time_kind_counts into a map.
func countsByName(t *testing.T, result map[string]any, name string) any {
	t.Helper()
	counts := map[string]float64{}
	for _, entry := range result["counts"].([]any) {
		count := entry.(map[string]any)
		counts[count[name].(string)] = count["count"].(float64)
	}
	return counts
}

// Every read tool that lists or counts timeline rows applies the analyst's
// saved exclusion filters unless the caller passes respect_exclusions false,
// and says in exclusions_applied whether a saved filter shaped the result.
// The fixture hides System32: backdoor.dll (score 90) and calc.exe (unscored)
// go, evil.exe (score 80) and three untimed log lines stay. evil.exe and
// backdoor.dll are bookmarked.
func TestReadToolsApplySavedExclusionFilters(t *testing.T) {
	fixture := newArgumentFixture(t)
	for _, eventID := range []string{fixture.evil, fixture.backdoor} {
		if err := fixture.handler.annotations.SetBookmarkWithCategory(eventID, "", storage.AnnotationCategoryHuman); err != nil {
			t.Fatal(err)
		}
	}
	const from, to = "2026-01-08T00:00:00Z", "2026-01-09T00:00:00Z"
	tests := []struct {
		name string
		tool string
		args map[string]any
		// read reduces the result to what a saved filter changes in it.
		read         func(t *testing.T, result map[string]any) any
		visible, all any
	}{
		{"high-score events", "get_high_score_events", map[string]any{"min_score": 50}, listedObjectIDs,
			[]string{evilObject}, []string{evilObject, backdoorObject}},
		{"events around a timestamp", "get_events_around_time", map[string]any{"timestamp": "2026-01-08T14:06:07Z"}, listedObjectIDs,
			[]string{evilObject}, []string{evilObject, backdoorObject, calcObject}},
		// The pivot was named by the caller and stays even though it is hidden.
		{"events around a hidden pivot", "get_events_around_time", map[string]any{"event_id": fixture.backdoor}, listedObjectIDs,
			[]string{evilObject, backdoorObject}, []string{evilObject, backdoorObject, calcObject}},
		{"file activity", "get_file_activity", map[string]any{}, listedObjectIDs,
			[]string{evilObject}, []string{evilObject, backdoorObject, calcObject}},
		{"events by tag", "get_events_by_tags", map[string]any{"tags": []any{"a"}},
			func(t *testing.T, result map[string]any) any {
				return []any{listedObjectIDs(t, result), result["total_matches"], result["has_more"]}
			},
			[]any{[]string{evilObject}, 1.0, false}, []any{[]string{evilObject, backdoorObject}, 2.0, false}},
		{"bookmarked events", "get_bookmarked_events", map[string]any{},
			func(t *testing.T, result map[string]any) any {
				return []any{listedObjectIDs(t, result), result["total_bookmarks"], result["has_more"]}
			},
			[]any{[]string{evilObject}, 1.0, false}, []any{[]string{evilObject, backdoorObject}, 2.0, false}},
		{"top entities", "get_top_entities", map[string]any{"object_type": "file"},
			func(t *testing.T, result map[string]any) any {
				entities := []string{}
				for _, entry := range result["entities"].([]any) {
					entities = append(entities, entry.(map[string]any)["entity"].(string))
				}
				sort.Strings(entities)
				return entities
			},
			[]string{`C:\Temp\evil.exe`}, []string{`C:\Temp\evil.exe`, `C:\Windows\System32\backdoor.dll`, `C:\Windows\System32\calc.exe`}},
		{"time range summary", "summarize_time_range", map[string]any{"from": from, "to": to},
			func(t *testing.T, result map[string]any) any {
				return []any{result["total_events"], result["high_score_count"]}
			},
			[]any{1.0, 1.0}, []any{3.0, 2.0}},
		{"time buckets", "get_time_buckets", map[string]any{"bucket": "day"},
			func(t *testing.T, result map[string]any) any {
				return []any{summedField(t, result, "buckets", "count"), result["excluded"].(map[string]any)["untimed_rows"]}
			},
			[]any{1.0, 3.0}, []any{3.0, 3.0}},
		{"buckets by type", "get_buckets_by_type", map[string]any{"bucket": "day"},
			func(t *testing.T, result map[string]any) any { return summedField(t, result, "buckets", "total") },
			1.0, 3.0},
		{"buckets by score", "get_buckets_by_score", map[string]any{"bucket": "day"},
			func(t *testing.T, result map[string]any) any {
				return []any{summedField(t, result, "buckets", "count"), summedField(t, result, "buckets", "sum_score")}
			},
			[]any{1.0, 80.0}, []any{3.0, 170.0}},
		{"filtered counts", "get_filtered_counts", map[string]any{},
			func(t *testing.T, result map[string]any) any { return result["object_types"] },
			map[string]any{"file": 1.0, "log line": 3.0}, map[string]any{"file": 3.0, "log line": 3.0}},
		{"object type counts", "get_object_type_counts", map[string]any{},
			func(t *testing.T, result map[string]any) any { return countsByName(t, result, "object_type") },
			map[string]float64{"file": 1, "log line": 3}, map[string]float64{"file": 3, "log line": 3}},
		{"time kind counts", "get_time_kind_counts", map[string]any{},
			func(t *testing.T, result map[string]any) any { return countsByName(t, result, "time_kind") },
			map[string]float64{"MODIFIED": 1, "UNTIMED": 3}, map[string]float64{"MODIFIED": 3, "UNTIMED": 3}},
		{"hostname counts", "get_hostname_counts", map[string]any{},
			func(t *testing.T, result map[string]any) any { return result["hostname_counts"] },
			map[string]any{"(unknown)": 4.0}, map[string]any{"(unknown)": 6.0}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, run := range []struct {
				respect bool
				want    any
			}{{true, test.visible}, {false, test.all}} {
				args := test.args
				if !run.respect {
					args = withArgument(test.args, "respect_exclusions", false)
				}
				result := dispatchTool(t, fixture.handler, test.tool, args)
				if result.IsError || result.RPCError != "" {
					t.Fatalf("%s %v failed: %s%s", test.tool, args, result.Text, result.RPCError)
				}
				decoded := decodeJSONObject(t, result.Text)
				if got := test.read(t, decoded); !reflect.DeepEqual(got, run.want) {
					t.Errorf("%s %v = %#v, want %#v", test.tool, args, got, run.want)
				}
				if applied := decoded["exclusions_applied"]; applied != run.respect {
					t.Errorf("%s %v: exclusions_applied = %#v, want %v", test.tool, args, applied, run.respect)
				}
			}
		})
	}

	// Without a saved filter nothing is applied, and the result says so.
	filters, err := fixture.handler.annotations.GetExclusionFilters()
	if err != nil || len(filters) != 1 {
		t.Fatalf("saved filters = %v (%v), want the fixture's one", filters, err)
	}
	if err := fixture.handler.annotations.RemoveExclusionFilter(filters[0].ID); err != nil {
		t.Fatal(err)
	}
	decoded := decodeJSONObject(t, dispatchTool(t, fixture.handler, "get_high_score_events", map[string]any{"min_score": 50}).Text)
	if got := listedObjectIDs(t, decoded); !reflect.DeepEqual(got, []string{evilObject, backdoorObject}) || decoded["exclusions_applied"] != false {
		t.Errorf("get_high_score_events without saved filters = %v, exclusions_applied %#v; want both events and false", got, decoded["exclusions_applied"])
	}
}
