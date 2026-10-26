package mcp

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestGetBookmarkedEventsPagesEventsInTimelineOrder checks that
// get_bookmarked_events pages through the bookmarked events in timeline order,
// whatever order SQLite keeps the bookmarks in, and that total_bookmarks counts
// the bookmarked events the call pages through. The fixture's event IDs run
// against the timeline, one bookmark names no event, one bookmarked event
// carries both categories, and a saved filter hides one bookmarked event.
// Without bookmarks the tool returns an empty page with the same fields.
func TestGetBookmarkedEventsPagesEventsInTimelineOrder(t *testing.T) {
	base := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	id := func(index int) string { return fmt.Sprintf("%016x", 0x4000+index) }
	rows := []struct {
		index  int
		ts     time.Time
		entity string
	}{
		{4, base, `C:\a\first.exe`},
		{3, base.Add(time.Minute), `C:\a\second.exe`},
		{2, base.Add(2 * time.Minute), `C:\noise\third.exe`},
		{1, base.Add(3 * time.Minute), `C:\a\fourth.exe`},
		{0, timeline.UntimedTimestamp(), `C:\a\untimed.bin`},
		{5, base.Add(-time.Hour), `C:\a\not-bookmarked.exe`},
	}
	events := make([]timeline.Event, 0, len(rows))
	for _, row := range rows {
		precision, timeKind, basis := "second", "MODIFIED", timeline.TimeBasisArtifact
		if row.ts.Equal(timeline.UntimedTimestamp()) {
			precision, timeKind, basis = timeline.UntimedTsPrecision, timeline.UntimedTimeKind, ""
		}
		events = append(events, timeline.Event{
			EventID: id(row.index), ObjectID: "file:" + row.entity, Ts: row.ts, TsPrecision: precision,
			TimeKind: timeKind, TimeBasis: basis, ObjectType: "file", Title: row.entity, Entity: row.entity,
			RawObject: `{}`, RawReasons: `[]`, RawReferences: `null`, RawRecord: `{}`, RecordKind: "assessment",
		})
	}
	handler := newCountOrderHandler(t, events)
	none := map[string]any{
		"events": []string{}, "count": 0.0, "offset": 0.0, "limit": 100.0,
		"has_more": false, "total_bookmarks": 0.0, "exclusions_applied": false,
	}
	if got := bookmarkedEventsPage(t, handler, map[string]any{}); !reflect.DeepEqual(got, none) {
		t.Errorf("get_bookmarked_events without bookmarks =\n %v\nwant\n %v", got, none)
	}

	for _, bookmark := range []struct {
		eventID, category string
	}{
		{id(0), storage.AnnotationCategoryAgent}, {id(1), storage.AnnotationCategoryHuman},
		{id(1), storage.AnnotationCategoryAgent}, {id(2), storage.AnnotationCategoryAgent},
		{id(3), storage.AnnotationCategoryHuman}, {id(4), storage.AnnotationCategoryAgent},
		{"00000000000040ff", storage.AnnotationCategoryHuman},
	} {
		if err := handler.annotations.SetBookmarkWithCategory(bookmark.eventID, "", bookmark.category); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := handler.annotations.AddExclusionFilter("noise", "entity"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		args map[string]any
		want map[string]any
	}{
		{"first page", map[string]any{"limit": 2}, map[string]any{
			"events": []string{id(4), id(3)}, "count": 2.0, "offset": 0.0, "limit": 2.0,
			"has_more": true, "next_offset": 2.0, "total_bookmarks": 4.0, "exclusions_applied": true,
		}},
		{"last page", map[string]any{"limit": 2, "offset": 2}, map[string]any{
			"events": []string{id(1), id(0)}, "count": 2.0, "offset": 2.0, "limit": 2.0,
			"has_more": false, "total_bookmarks": 4.0, "exclusions_applied": true,
		}},
		{"past the end", map[string]any{"offset": 10}, map[string]any{
			"events": []string{}, "count": 0.0, "offset": 10.0, "limit": 100.0,
			"has_more": false, "total_bookmarks": 4.0, "exclusions_applied": true,
		}},
		{"without exclusions", map[string]any{"limit": 3, "respect_exclusions": false}, map[string]any{
			"events": []string{id(4), id(3), id(2)}, "count": 3.0, "offset": 0.0, "limit": 3.0,
			"has_more": true, "next_offset": 3.0, "total_bookmarks": 5.0, "exclusions_applied": false,
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := bookmarkedEventsPage(t, handler, test.args); !reflect.DeepEqual(got, test.want) {
				t.Errorf("get_bookmarked_events %v =\n %v\nwant\n %v", test.args, got, test.want)
			}
		})
	}
}

// bookmarkedEventsPage calls get_bookmarked_events and returns its result with
// the event IDs in place of the events.
func bookmarkedEventsPage(t *testing.T, handler *Handler, args map[string]any) map[string]any {
	t.Helper()
	result := dispatchTool(t, handler, "get_bookmarked_events", args)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_bookmarked_events %v failed: %s%s", args, result.Text, result.RPCError)
	}
	decoded := decodeJSONObject(t, result.Text)
	listed, _ := decoded["events"].([]any)
	ids := make([]string, 0, len(listed))
	for _, event := range listed {
		ids = append(ids, event.(map[string]any)["event_id"].(string))
	}
	decoded["events"] = ids
	return decoded
}
