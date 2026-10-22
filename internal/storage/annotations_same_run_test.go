package storage

import (
	"testing"
)

// A run that already commented on an event used to have every later comment
// or bundle it sent for that event dropped while the call returned nil, so
// callers reported annotations that were never written.

func TestAgentAnnotationBundleFromSecondSeedIsNotDroppedSilently(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	viaSeedA := validScoreShadowBundleProvenance("child-event", "seed-a", "seed-a")
	if err := store.ApplyAgentAnnotationBundle(
		"child-event", []string{"first-tag"}, "[AI agent] Reached from seed A.", false, "", viaSeedA,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle(seed A) error = %v", err)
	}

	// The same run reaches the child again from another seed, with another
	// tag, comment and a bookmark.
	viaSeedB := validScoreShadowBundleProvenance("child-event", "seed-b", "seed-b")
	err = store.ApplyAgentAnnotationBundle(
		"child-event", []string{"second-tag"}, "[AI agent] Reached from seed B.", true, "Seed B", viaSeedB,
	)
	if err == nil {
		t.Fatal("ApplyAgentAnnotationBundle(seed B) = nil, but the run already commented on the event and the bundle was not written")
	}

	tags, err := store.GetTags("child-event")
	if err != nil || len(tags) != 1 || tags[0].Name != "first-tag" {
		t.Fatalf("tags = %#v, err = %v; want only the first bundle's tag", tags, err)
	}
	comments, err := store.GetComments("child-event")
	if err != nil || len(comments) != 1 || comments[0].Comment != "[AI agent] Reached from seed A." {
		t.Fatalf("comments = %#v, err = %v; want only the first bundle's comment", comments, err)
	}
	bookmarks, err := store.GetBookmarks("child-event")
	if err != nil || len(bookmarks) != 0 {
		t.Fatalf("bookmarks = %#v, err = %v; want none", bookmarks, err)
	}
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child-event"})
	if err != nil || len(records) != 2 {
		t.Fatalf("provenance = %#v, err = %v; want the first bundle's tag and comment records", records, err)
	}
}

func TestAgentAnnotationBundleIdenticalRetryWritesNothing(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := validScoreShadowBundleProvenance("child-event", "seed-event", "seed-event")
	if err := store.ApplyAgentAnnotationBundle(
		"child-event", []string{"needs-review", " correlated ", "needs-review"},
		" [AI agent] Same source log. ", true, " Score shadow ", provenance,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}
	// Tag order, duplicate tags and surrounding blanks do not make a payload
	// different.
	for attempt := 1; attempt <= 2; attempt++ {
		if err := store.ApplyAgentAnnotationBundle(
			"child-event", []string{"correlated", "needs-review"},
			"[AI agent] Same source log.", true, "Score shadow", provenance,
		); err != nil {
			t.Fatalf("ApplyAgentAnnotationBundle(identical retry %d) error = %v", attempt, err)
		}
	}

	comments, err := store.GetComments("child-event")
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments = %#v, err = %v; want one", comments, err)
	}
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child-event"})
	if err != nil || len(records) != 4 {
		t.Fatalf("provenance = %#v, err = %v; want two tags, one comment and one bookmark record", records, err)
	}
}

func TestAgentCommentFromSameRunWithOtherContentIsNotDroppedSilently(t *testing.T) {
	tests := []struct {
		name       string
		comment    string
		provenance AnnotationProvenance
	}{
		{
			name:       "different text",
			comment:    "[AI agent] A second, different observation.",
			provenance: AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-a"},
		},
		{
			name:       "same text from another seed",
			comment:    "[AI agent] First observation.",
			provenance: AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-b"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })

			first := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-a"}
			if err := store.AddCommentWithProvenance("event-1", "[AI agent] First observation.", first); err != nil {
				t.Fatalf("AddCommentWithProvenance(first) error = %v", err)
			}
			if err := store.AddCommentWithProvenance("event-1", "[AI agent] First observation.", first); err != nil {
				t.Fatalf("AddCommentWithProvenance(identical retry) error = %v", err)
			}
			if err := store.AddCommentWithProvenance("event-1", test.comment, test.provenance); err == nil {
				t.Fatal("AddCommentWithProvenance(other content) = nil, but the run already commented on the event and the comment was not written")
			}

			comments, err := store.GetComments("event-1")
			if err != nil || len(comments) != 1 || comments[0].Comment != "[AI agent] First observation." {
				t.Fatalf("comments = %#v, err = %v; want the first comment only", comments, err)
			}
		})
	}
}
