package storage

import (
	"reflect"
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
