package storage

import (
	"errors"
	"strings"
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
	if !errors.Is(err, ErrAgentAnnotationConflict) {
		t.Fatalf("ApplyAgentAnnotationBundle(seed B) error = %v, want ErrAgentAnnotationConflict", err)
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
	if created, err := store.ApplyAgentAnnotationBundleIfMissing(
		"child-event", []string{"needs-review", " correlated ", "needs-review"},
		" [AI agent] Same source log. ", true, " Score shadow ", provenance,
	); err != nil || !created {
		t.Fatalf("ApplyAgentAnnotationBundleIfMissing() = %v, %v; want true, nil", created, err)
	}
	// Tag order, duplicate tags and surrounding blanks do not make a payload
	// different.
	for attempt := 1; attempt <= 2; attempt++ {
		if created, err := store.ApplyAgentAnnotationBundleIfMissing(
			"child-event", []string{"correlated", "needs-review"},
			"[AI agent] Same source log.", true, "Score shadow", provenance,
		); err != nil || created {
			t.Fatalf("ApplyAgentAnnotationBundleIfMissing(identical retry %d) = %v, %v; want false, nil", attempt, created, err)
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
			if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "[AI agent] First observation.", first); err != nil || !created {
				t.Fatalf("AddCommentWithProvenanceIfMissing(first) = %v, %v; want true, nil", created, err)
			}
			if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "[AI agent] First observation.", first); err != nil || created {
				t.Fatalf("AddCommentWithProvenanceIfMissing(identical retry) = %v, %v; want false, nil", created, err)
			}
			if err := store.AddCommentWithProvenance("event-1", test.comment, test.provenance); !errors.Is(err, ErrAgentAnnotationConflict) {
				t.Fatalf("AddCommentWithProvenance(other content) error = %v, want ErrAgentAnnotationConflict", err)
			}

			comments, err := store.GetComments("event-1")
			if err != nil || len(comments) != 1 || comments[0].Comment != "[AI agent] First observation." {
				t.Fatalf("comments = %#v, err = %v; want the first comment only", comments, err)
			}
		})
	}
}

// The digest is stored with each agent comment and compared with later
// deliveries, possibly by a newer version: a changed encoding would turn a
// repeated delivery into a conflict.
func TestAgentCommentPayloadDigestEncodingIsStable(t *testing.T) {
	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed", ParentEventID: "parent"}
	for _, test := range []struct {
		name string
		got  string
		want string
	}{
		{
			name: "comment",
			got:  agentCommentPayloadDigest("[AI agent] Note.", nil, false, "", provenance),
			// sha256 of {"comment":"[AI agent] Note.","tags":[],"bookmark":false,"bookmark_label":"","seed_event_id":"seed","parent_event_id":"parent"}
			want: "0347a8306e8e3ffaa2cfa188558a1f342ee03f081a516d888d8deccc815893fc",
		},
		{
			name: "bundle",
			got:  agentCommentPayloadDigest("[AI agent] Note.", []string{"b", "a"}, true, "Label", provenance),
			// sha256 of {"comment":"[AI agent] Note.","tags":["a","b"],"bookmark":true,"bookmark_label":"Label","seed_event_id":"seed","parent_event_id":"parent"}
			want: "37e0283646eef625aa8a03c4bcc2f5b7497ee732d3b64d36d53fca497119410a",
		},
	} {
		if test.got != test.want {
			t.Errorf("%s digest = %s, want %s", test.name, test.got, test.want)
		}
	}
}

// Comments written before payload digests were recorded match no payload, so
// the run that wrote one cannot add another comment to that event, not even an
// identical one; it is not reported as applied either.
func TestAgentCommentWithoutPayloadDigestConflicts(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	if err := store.AddCommentWithProvenance("event-1", "[AI agent] Earlier note.", provenance); err != nil {
		t.Fatalf("AddCommentWithProvenance() error = %v", err)
	}
	// Turn the database into one written by an earlier version, which had no
	// schema version, then open it again so the column is added back without a
	// digest for the comment.
	if _, err := store.db.Exec("ALTER TABLE annotation_provenance DROP COLUMN payload_digest"); err != nil {
		t.Fatalf("drop payload_digest: %v", err)
	}
	if _, err := store.db.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatalf("clear the schema version: %v", err)
	}
	store = reopenAnnotationsStore(t, store, dir)
	if _, err := store.db.Exec("SELECT payload_digest FROM annotation_provenance"); err != nil {
		t.Fatalf("reopened store has no payload_digest column: %v", err)
	}

	created, err := store.AddCommentWithProvenanceIfMissing("event-1", "[AI agent] Earlier note.", provenance)
	if !errors.Is(err, ErrAgentAnnotationConflict) || created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(same text) = %v, %v; want false, ErrAgentAnnotationConflict", created, err)
	}
	other := AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario-1"}
	if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "[AI agent] Later note.", other); err != nil || !created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(another run) = %v, %v; want true, nil", created, err)
	}
}

// Only an active agent comment by the same run on the same event decides
// whether the run's next comment on that event is written, skipped as a
// repeated delivery, or refused as a conflict. Each case is one condition of
// that check. The next comment names the run with blanks around it, which
// still name the same run.
func TestAgentCommentChecksOnlyTheRunsActiveCommentOnTheEvent(t *testing.T) {
	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-a"}
	const earlier, next = "[AI agent] Earlier note.", "[AI agent] Next note."
	tests := []struct {
		name         string
		setup        func(t *testing.T, store *AnnotationsStore)
		wantCreated  bool
		wantConflict bool
	}{
		{
			name:        "nothing before",
			setup:       func(*testing.T, *AnnotationsStore) {},
			wantCreated: true,
		},
		{
			name: "the run commented on another event",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-2", earlier, run)
			},
			wantCreated: true,
		},
		{
			name: "another run commented on the event",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario-1"})
			},
			wantCreated: true,
		},
		{
			name: "the run tagged and bookmarked the event",
			setup: func(t *testing.T, store *AnnotationsStore) {
				if err := store.AddTagWithProvenance("event-1", "suspicious", run); err != nil {
					t.Fatalf("AddTagWithProvenance() error = %v", err)
				}
				if err := store.SetBookmarkWithProvenance("event-1", "label", run); err != nil {
					t.Fatalf("SetBookmarkWithProvenance() error = %v", err)
				}
			},
			wantCreated: true,
		},
		{
			name: "the run's comment on the event was reverted",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, run)
				if _, err := store.RevertAgentAnnotations("run-1"); err != nil {
					t.Fatalf("RevertAgentAnnotations() error = %v", err)
				}
			},
			wantCreated: true,
		},
		{
			name: "the run's comment record is closed but its row remains",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, run)
				if _, err := store.db.Exec("UPDATE annotation_provenance SET reverted_at = CURRENT_TIMESTAMP WHERE event_id = 'event-1'"); err != nil {
					t.Fatalf("close comment record: %v", err)
				}
			},
			wantCreated: true,
		},
		{
			name: "the run's comment row is gone but its record is open",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, run)
				if _, err := store.db.Exec("DELETE FROM comments WHERE event_id = 'event-1'"); err != nil {
					t.Fatalf("delete comment row: %v", err)
				}
			},
			wantCreated: true,
		},
		{
			name: "the run's comment row is no longer an agent comment",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, run)
				if _, err := store.db.Exec("UPDATE comments SET category = ? WHERE event_id = 'event-1'", AnnotationCategoryHuman); err != nil {
					t.Fatalf("relabel comment row: %v", err)
				}
			},
			wantCreated: true,
		},
		{
			name: "the run commented on the event with other text",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", earlier, run)
			},
			wantConflict: true,
		},
		{
			name: "the run sent the same comment",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAddAgentComment(t, store, "event-1", next, run)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			test.setup(t, store)

			padded := run
			padded.RunID = "  run-1 "
			created, err := store.AddCommentWithProvenanceIfMissing("event-1", next, padded)
			if created != test.wantCreated || errors.Is(err, ErrAgentAnnotationConflict) != test.wantConflict ||
				(err != nil && !test.wantConflict) {
				t.Fatalf("AddCommentWithProvenanceIfMissing() = %v, %v; want created %v, conflict %v",
					created, err, test.wantCreated, test.wantConflict)
			}
			comments, err := store.GetComments("event-1")
			if err != nil {
				t.Fatalf("GetComments() error = %v", err)
			}
			var nextComments int
			for _, comment := range comments {
				if comment.Comment == next {
					nextComments++
				}
			}
			wantNext := 1
			if test.wantConflict {
				wantNext = 0
			}
			if nextComments != wantNext {
				t.Fatalf("event-1 has %d comments %q, want %d (all comments %#v)", nextComments, next, wantNext, comments)
			}
		})
	}
}

func mustAddAgentComment(t *testing.T, store *AnnotationsStore, eventID, comment string, provenance AnnotationProvenance) {
	t.Helper()
	if created, err := store.AddCommentWithProvenanceIfMissing(eventID, comment, provenance); err != nil || !created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(%q, %q) = %v, %v; want true, nil", eventID, comment, created, err)
	}
}

// The check before every agent comment must search the event's records, which
// are few. Searched through the run's index, it visited every record of the
// run, so each comment of a large run cost more than the one before (about
// 2 ms at 20,000 comments, see BenchmarkAddAgentCommentToLargeRun). SQLite has
// no statistics here, so the plan is pinned.
func TestAgentCommentCheckSearchesTheEventIndex(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	rows, err := store.db.Query(
		"EXPLAIN QUERY PLAN "+activeAgentCommentForRunQuery,
		"digest", "event-1", "run-1", AnnotationCategoryAgent,
	)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN error = %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	// The outer loop comes first: the event's comment records, then each
	// record's comment row by its ID.
	if len(details) != 2 ||
		!strings.HasPrefix(details[0], "SEARCH p USING INDEX idx_annotation_provenance_event (event_id=? AND annotation_type=?)") ||
		!strings.HasPrefix(details[1], "SEARCH c USING INTEGER PRIMARY KEY") {
		t.Fatalf("plan = %q, want a search of idx_annotation_provenance_event, then comments by ID", details)
	}
}
