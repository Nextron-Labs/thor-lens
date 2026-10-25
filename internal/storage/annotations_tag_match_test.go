package storage

import (
	"slices"
	"testing"
)

// Older versions stored a tag as sent, blanks included: the web API until July
// 2026, the MCP tools until #176. Removing a tag and finding events by tag
// compare the stored tag without its blanks as well, so such a tag is removed
// and found under the spelling the UI shows for it and under its trimmed one,
// and counts as one tag next to its trimmed copy.
func TestTagRemovalAndLookupMatchTagsStoredWithBlanks(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// AddTag stores the tag as given, like the add paths of older versions.
	for _, tag := range []struct{ eventID, name, category string }{
		{"event-1", " legacy\t", AnnotationCategoryAgent},
		{"event-2", "legacy", AnnotationCategoryAgent},
		{"event-2", "legacy ", AnnotationCategoryAgent},
		{"event-2", "other", AnnotationCategoryHuman},
		{"event-3", "other", AnnotationCategoryHuman},
	} {
		if err := store.AddTag(tag.eventID, tag.name, tag.category); err != nil {
			t.Fatalf("AddTag(%s, %q, %s) error = %v", tag.eventID, tag.name, tag.category, err)
		}
	}

	for _, test := range []struct {
		name  string
		tags  []string
		logic string
		want  []string
	}{
		{"or trimmed spelling", []string{"legacy"}, "or", []string{"event-1", "event-2"}},
		{"or other blanks", []string{"\nlegacy  "}, "or", []string{"event-1", "event-2"}},
		{"and two tags, one stored twice", []string{"legacy", "other"}, "and", []string{"event-2"}},
		{"and two spellings of one tag", []string{"legacy", " legacy"}, "and", []string{"event-1", "event-2"}},
	} {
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

	for _, test := range []struct {
		eventID, tag string
		remaining    []string
	}{
		{"event-1", "legacy", nil},
		// Every spelling of the tag goes; the analyst's tag stays.
		{"event-2", " legacy", []string{"human:other"}},
	} {
		removed, err := store.DeleteTagWithCategoryIfPresent(test.eventID, test.tag, AnnotationCategoryAgent)
		if err != nil || !removed {
			t.Errorf("DeleteTagWithCategoryIfPresent(%s, %q) = %v, %v; want true, nil", test.eventID, test.tag, removed, err)
		}
		tags, err := store.GetTags(test.eventID)
		if err != nil {
			t.Fatalf("GetTags(%s) error = %v", test.eventID, err)
		}
		var remaining []string
		for _, tag := range tags {
			remaining = append(remaining, tag.Category+":"+tag.Name)
		}
		if !slices.Equal(remaining, test.remaining) {
			t.Errorf("tags of %s after removing %q = %q, want %q", test.eventID, test.tag, remaining, test.remaining)
		}
	}
}
