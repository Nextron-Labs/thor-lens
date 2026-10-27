package storage

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"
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

	// Store the tags as given, like the add paths of older versions; AddTag
	// now trims them.
	for _, tag := range []struct{ eventID, name, category string }{
		{"event-1", " legacy\t", AnnotationCategoryAgent},
		{"event-2", "legacy", AnnotationCategoryAgent},
		{"event-2", "legacy ", AnnotationCategoryAgent},
		{"event-2", "other", AnnotationCategoryHuman},
		{"event-3", "other", AnnotationCategoryHuman},
	} {
		if _, err := store.db.Exec(
			"INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)", tag.eventID, tag.name, tag.category,
		); err != nil {
			t.Fatalf("store tag (%s, %q, %s): %v", tag.eventID, tag.name, tag.category, err)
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

// The tag list of list_tags and GET /api/tags names a tag as TrimTag leaves
// it and counts the events that carry it in any spelling, the events that the
// filter for it returns.
func TestTagCountsCountEverySpellingOfATagOnce(t *testing.T) {
	store := openAnnotationsStore(t)
	// Store the tags as given, like the add paths of older versions.
	for _, tag := range []struct{ eventID, name, category string }{
		{"event-1", " legacy\t", AnnotationCategoryAgent},
		{"event-2", "legacy", AnnotationCategoryAgent},
		{"event-2", "legacy ", AnnotationCategoryAgent},
		{"event-2", "legacy", AnnotationCategoryHuman},
		{"event-3", "other", AnnotationCategoryHuman},
		{"event-3", "Other", AnnotationCategoryHuman},
	} {
		if _, err := store.db.Exec(
			"INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)", tag.eventID, tag.name, tag.category,
		); err != nil {
			t.Fatalf("store tag (%s, %q, %s): %v", tag.eventID, tag.name, tag.category, err)
		}
	}

	counts, err := store.GetAllTagsWithCounts()
	if err != nil {
		t.Fatalf("GetAllTagsWithCounts() error = %v", err)
	}
	// Tags still differ in case, as the filter compares them.
	if want := map[string]int64{"legacy": 2, "other": 1, "Other": 1}; !maps.Equal(counts, want) {
		t.Fatalf("GetAllTagsWithCounts() = %#v, want %#v", counts, want)
	}
	for tag, count := range counts {
		eventIDs, err := store.GetEventIDsByTags([]string{tag}, "or")
		if err != nil || int64(len(eventIDs)) != count {
			t.Errorf("GetEventIDsByTags(%q) = %q, %v; want the %d events counted", tag, eventIDs, err, count)
		}
	}
}

// SQL trims a stored tag with trim(tag, blanks) and Go trims a requested one
// with TrimTag. Both must remove the same characters, and only around the
// tag, or a tag and the request for it could differ by a blank that one side
// left.
func TestSQLTrimRemovesTheBlanksTrimTagRemoves(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if listed := strings.ContainsRune(blanks, r); listed != unicode.IsSpace(r) {
			t.Errorf("%U: listed in blanks = %v, unicode.IsSpace = %v", r, listed, !listed)
		}
	}

	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	values := []string{
		// U+2026 and U+00A9 share their first UTF-8 bytes with blanks.
		"\u2026tag\u2026", "\u00a9tag\u00a9", "\u00a0 \t mixed \u3000\n",
	}
	for _, r := range blanks {
		values = append(values, string(r)+"in"+string(r)+"side"+string(r))
	}
	for _, value := range values {
		var trimmed string
		if err := store.db.QueryRow("SELECT trim(?, ?)", value, blanks).Scan(&trimmed); err != nil {
			t.Fatalf("SELECT trim(%q) error = %v", value, err)
		}
		if want := TrimTag(value); trimmed != want {
			t.Errorf("SQL trim(%q) = %q, TrimTag = %q", value, trimmed, want)
		}
	}
}
