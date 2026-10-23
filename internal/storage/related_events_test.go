package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func newRelatedEventsEngine(t *testing.T, center time.Time) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	timed := func(id, entity string, offset time.Duration) timeline.Event {
		return timeline.Event{
			EventID: id, ObjectID: id, Ts: center.Add(offset), TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: "file", Title: "File " + id, Entity: entity, RawObject: `{"path":"` + id + `"}`,
		}
	}
	for _, event := range []timeline.Event{
		timed("before-3", `C:\Tools\a.exe`, -3*time.Second),
		timed("before-2", `c:\tools\A.EXE`, -2*time.Second),
		timed("before-1", ` C:\Tools\a.exe `, -time.Second),
		timed("pivot", `C:\Tools\a.exe`, 0),
		timed("same-time", `C:\Tools\a.exe`, 0),
		timed("after-1", `C:\Tools\a.exe`, time.Second),
		timed("after-2", `C:\Tools\a.exe`, 2*time.Second),
		timed("other-entity", `C:\Tools\b.exe`, time.Second),
		{
			EventID: "untimed", ObjectID: "untimed", Ts: timeline.UntimedTimestamp(),
			TsPrecision: timeline.UntimedTsPrecision, TimeKind: timeline.UntimedTimeKind,
			ObjectType: "file", Title: "File untimed", Entity: `C:\Tools\a.exe`,
		},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write %q: %v", event.EventID, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

func eventIDsOf(events []EventRow) []string {
	ids := make([]string, len(events))
	for i, event := range events {
		ids[i] = event.EventID
	}
	return ids
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestGetNearestEventsContextGroupsEventsAroundTheCenter(t *testing.T) {
	center := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	engine := newRelatedEventsEngine(t, center)
	// The entity filter ignores case and surrounding blanks on both sides.
	filter := EventsFilter{Entities: []string{` c:\TOOLS\a.exe`}}

	for _, test := range []struct {
		name              string
		center            time.Time
		limit             int
		before, at, after []string
		hasMore           bool
	}{
		{
			name: "all", center: center, limit: 10,
			before: []string{"before-1", "before-2", "before-3"},
			at:     []string{"pivot", "same-time"},
			after:  []string{"after-1", "after-2", "untimed"},
		},
		{
			name: "cut", center: center, limit: 1,
			before: []string{"before-1"}, at: []string{"pivot"}, after: []string{"after-1"},
			hasMore: true,
		},
		{
			// Without a center every event counts as after it, timed ones first.
			name: "no center", center: time.Time{}, limit: 10,
			after: []string{"before-3", "before-2", "before-1", "pivot", "same-time", "after-1", "after-2", "untimed"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			nearest, err := engine.GetNearestEventsContext(context.Background(), filter, test.center, test.limit)
			if err != nil {
				t.Fatalf("GetNearestEventsContext() error = %v", err)
			}
			for _, group := range []struct {
				name      string
				got, want []string
			}{
				{"before", eventIDsOf(nearest.Before), test.before},
				{"at", eventIDsOf(nearest.At), test.at},
				{"after", eventIDsOf(nearest.After), test.after},
			} {
				if !sameIDs(group.got, group.want) {
					t.Errorf("%s = %v, want %v", group.name, group.got, group.want)
				}
			}
			if nearest.HasMore != test.hasMore {
				t.Errorf("HasMore = %v, want %v", nearest.HasMore, test.hasMore)
			}
		})
	}

	// The time bounds, like every other filter condition, apply to all groups.
	windowed, err := engine.GetNearestEventsContext(context.Background(), EventsFilter{
		From: center.Add(-time.Second).Format(time.RFC3339), To: center.Add(time.Second).Format(time.RFC3339),
		ExclusionPatterns: []string{"same-time"},
	}, center, 10)
	if err != nil {
		t.Fatalf("GetNearestEventsContext(window) error = %v", err)
	}
	got := append(append(eventIDsOf(windowed.Before), eventIDsOf(windowed.At)...), eventIDsOf(windowed.After)...)
	if want := []string{"before-1", "pivot", "after-1", "other-entity"}; !sameIDs(got, want) {
		t.Errorf("windowed events = %v, want %v", got, want)
	}
}

func TestEntitiesFilterAppliesToEventPages(t *testing.T) {
	engine := newRelatedEventsEngine(t, time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC))
	result, err := engine.GetEventsContext(context.Background(), EventsFilter{Entities: []string{`C:\TOOLS\B.EXE`}, Limit: 10})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	if got := eventIDsOf(result.Events); !sameIDs(got, []string{"other-entity"}) || result.Total != 1 {
		t.Fatalf("events = %v (total %d), want only other-entity", got, result.Total)
	}
}

func TestExclusionPatternsHidingEventContext(t *testing.T) {
	engine := newRelatedEventsEngine(t, time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC))
	// Entity, title and raw object are matched as case-insensitive substrings.
	patterns := []string{`\TOOLS\`, "file PIVOT", `"path":"pivot"`, "other-entity", "pivot-not-there"}
	hiding, err := engine.ExclusionPatternsHidingEventContext(context.Background(), "pivot", patterns)
	if err != nil {
		t.Fatalf("ExclusionPatternsHidingEventContext() error = %v", err)
	}
	if want := []string{`\TOOLS\`, "file PIVOT", `"path":"pivot"`}; !sameIDs(hiding, want) {
		t.Fatalf("hiding patterns = %v, want %v", hiding, want)
	}
	if none, err := engine.ExclusionPatternsHidingEventContext(context.Background(), "pivot", nil); err != nil || len(none) != 0 {
		t.Fatalf("without patterns = %v, %v; want none", none, err)
	}
}
