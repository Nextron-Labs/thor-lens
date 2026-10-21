package storage

import (
	"reflect"
	"slices"
	"testing"
)

func TestGetAllTagsWithCountsCountsEventsNotRows(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// A human and an agent may apply the same tag to one event. That is two
	// rows but one event, and one event is what the tag filter returns for it.
	for _, tag := range []struct{ eventID, name, category string }{
		{"event-1", "persistence", AnnotationCategoryHuman},
		{"event-1", "persistence", AnnotationCategoryAgent},
		{"event-2", "persistence", AnnotationCategoryAgent},
		{"event-2", "reviewed", AnnotationCategoryHuman},
	} {
		if err := store.AddTag(tag.eventID, tag.name, tag.category); err != nil {
			t.Fatalf("AddTag(%s, %s, %s) error = %v", tag.eventID, tag.name, tag.category, err)
		}
	}

	counts, err := store.GetAllTagsWithCounts()
	if err != nil {
		t.Fatalf("GetAllTagsWithCounts() error = %v", err)
	}
	want := map[string]int64{"persistence": 2, "reviewed": 1}
	if !reflect.DeepEqual(counts, want) {
		t.Fatalf("tag counts = %#v, want %#v", counts, want)
	}

	for name, count := range counts {
		eventIDs, err := store.GetEventIDsByTags([]string{name}, "or")
		if err != nil {
			t.Fatalf("GetEventIDsByTags(%s) error = %v", name, err)
		}
		if int64(len(eventIDs)) != count {
			t.Fatalf("tag %q: facet count %d != %d events returned by the filter (%v)", name, count, len(eventIDs), eventIDs)
		}
	}
}

func TestGetEventIDsByTags(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, tag := range []struct{ eventID, name, category string }{
		{"event-1", "a", AnnotationCategoryHuman},
		{"event-1", "b", AnnotationCategoryHuman},
		{"event-2", "a", AnnotationCategoryHuman},
		{"event-3", "b", AnnotationCategoryHuman},
		{"event-3", "b", AnnotationCategoryAgent}, // one event, two rows
		{"event-4", "c", AnnotationCategoryAgent},
	} {
		if err := store.AddTag(tag.eventID, tag.name, tag.category); err != nil {
			t.Fatalf("AddTag(%s, %s, %s) error = %v", tag.eventID, tag.name, tag.category, err)
		}
	}

	tests := []struct {
		name  string
		tags  []string
		logic string
		want  []string
	}{
		{"or one tag", []string{"a"}, "or", []string{"event-1", "event-2"}},
		{"or several tags", []string{"a", "b"}, "or", []string{"event-1", "event-2", "event-3"}},
		{"or skips unknown tag", []string{"a", "missing"}, "or", []string{"event-1", "event-2"}},
		{"or only unknown tags", []string{"missing"}, "or", nil},
		{"or repeated tag", []string{"a", "a"}, "or", []string{"event-1", "event-2"}},
		{"and one tag", []string{"a"}, "and", []string{"event-1", "event-2"}},
		{"and several tags", []string{"a", "b"}, "and", []string{"event-1"}},
		{"and unknown tag matches nothing", []string{"a", "missing"}, "and", nil},
		{"and repeated tag", []string{"a", "a"}, "and", []string{"event-1", "event-2"}},
		{"and repeated tags", []string{"a", "b", "b", "a"}, "and", []string{"event-1"}},
		{"and skips blank entries", []string{"a", "", "  "}, "and", []string{"event-1", "event-2"}},
		{"and only blank entries", []string{"", "  "}, "and", nil},
		{"and no tags", nil, "and", nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := store.GetEventIDsByTags(test.tags, test.logic)
			if err != nil {
				t.Fatalf("GetEventIDsByTags(%q, %s) error = %v", test.tags, test.logic, err)
			}
			slices.Sort(got)
			if !slices.Equal(got, test.want) {
				t.Fatalf("GetEventIDsByTags(%q, %s) = %v, want %v", test.tags, test.logic, got, test.want)
			}
		})
	}
}
