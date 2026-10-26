package storage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// openAnnotationsStore opens a store on a fresh case folder.
func openAnnotationsStore(t *testing.T) *AnnotationsStore {
	t.Helper()
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// annotationRows lists every tag, comment, bookmark and provenance record of
// the store in a stable order, with the mutation fields a revert decides by.
// quote() shows the blanks around a value and NULL.
func annotationRows(t *testing.T, store *AnnotationsStore) []string {
	t.Helper()
	var lines []string
	for _, query := range []string{
		`SELECT printf('tag %s %s %s', event_id, category, quote(tag))
		 FROM tags ORDER BY event_id, tag, category`,
		`SELECT printf('comment %d %s %s %s', id, event_id, category, quote(comment))
		 FROM comments ORDER BY id`,
		`SELECT printf('bookmark %s %s %s', event_id, category, quote(label))
		 FROM bookmarks ORDER BY event_id, category`,
		`SELECT printf('provenance %d %s %s row=%s value=%s run=%s/%s recorded=%d created=%d previous=%d:%s digest=%d reverted=%d',
		        id, annotation_type, event_id, quote(annotation_row_id), quote(value), run_id, scenario_id,
		        mutation_recorded, mutation_created, previous_exists, quote(previous_value),
		        payload_digest IS NOT NULL, reverted_at IS NOT NULL)
		 FROM annotation_provenance ORDER BY id`,
	} {
		rows, err := store.db.Query(query)
		if err != nil {
			t.Fatalf("list annotation rows: %v", err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				t.Fatalf("scan annotation row: %v", err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("list annotation rows: %v", err)
		}
		rows.Close()
	}
	return lines
}

// reports adapts a write that reports whether it added the annotation: it
// fails unless the write reports want.
func reports(want bool, write func() (bool, error)) func() error {
	return func() error {
		got, err := write()
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("reported %v, want %v", got, want)
		}
		return nil
	}
}

// requireRowsUnchanged fails when the annotation rows differ from want.
func requireRowsUnchanged(t *testing.T, store *AnnotationsStore, want []string) {
	t.Helper()
	if got := annotationRows(t, store); !slices.Equal(got, want) {
		t.Fatalf("annotation rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every add path of every annotation kind, the single methods and the bundle,
// leaves these rows and provenance records and reports whether it added the
// annotation. Repeated calls add nothing, except a comment without
// provenance, which is always added (docs/MCP.md).
func TestAnnotationAddPathsRecordRowsAndProvenance(t *testing.T) {
	store := openAnnotationsStore(t)
	runA := AnnotationProvenance{RunID: "run-a", ScenarioID: "scenario-a"}
	runB := AnnotationProvenance{RunID: "run-b", ScenarioID: "scenario-b"}
	bundle := validScoreShadowBundleProvenance("child", "seed", "parent")
	secondBundle := validScoreShadowBundleProvenance("child-2", "seed", "parent")

	for _, step := range []struct {
		name  string
		write func() error
	}{
		{"human tag", reports(true, func() (bool, error) { return store.AddTagIfMissing("event-tag", "reviewed", AnnotationCategoryHuman) })},
		{"human tag again", reports(false, func() (bool, error) { return store.AddTagIfMissing("event-tag", "reviewed", "") })},
		{"agent tag with the same text", reports(true, func() (bool, error) { return store.AddTagIfMissing("event-tag", "reviewed", "agent:triage") })},
		{"agent tag again", reports(false, func() (bool, error) { return store.AddTagIfMissing("event-tag", "reviewed", AnnotationCategoryAgent) })},
		{"human tag through AddTag", func() error { return store.AddTag("event-tag", "zeta", AnnotationCategoryHuman) }},
		{"run claims the agent tag", func() error { return store.AddTagWithProvenance("event-tag", "reviewed", runA) }},
		{"run adds a tag", func() error { return store.AddTagWithProvenance("event-tag", "beacon", runA) }},
		{"run adds the tag again", func() error { return store.AddTagWithProvenance("event-tag", "beacon", runA) }},

		{"human comment", func() error { return store.AddComment("event-comment", "analyst note") }},
		{"agent comment without provenance", func() error {
			return store.AddCommentWithCategory("event-comment", "agent note", AnnotationCategoryAgent)
		}},
		{"the same agent comment without provenance", func() error {
			return store.AddCommentWithCategory("event-comment", "agent note", AnnotationCategoryAgent)
		}},
		{"run comments", reports(true, func() (bool, error) {
			return store.AddCommentWithProvenanceIfMissing("event-comment", "run note", runA)
		})},
		{"run sends the comment again", reports(false, func() (bool, error) {
			return store.AddCommentWithProvenanceIfMissing("event-comment", "run note", runA)
		})},
		{"run sends another comment", func() error {
			created, err := store.AddCommentWithProvenanceIfMissing("event-comment", "other note", runA)
			if created || !errors.Is(err, ErrAgentAnnotationConflict) {
				return fmt.Errorf("= %v, %v; want false, ErrAgentAnnotationConflict", created, err)
			}
			return nil
		}},
		{"second run comments", func() error { return store.AddCommentWithProvenance("event-comment", "run note", runB) }},

		{"human bookmark", func() error { return store.SetBookmark("event-bookmark", "analyst pick") }},
		{"agent bookmark without provenance", func() error {
			return store.SetBookmarkWithCategory("event-bookmark", "first", AnnotationCategoryAgent)
		}},
		{"run relabels the agent bookmark", func() error { return store.SetBookmarkWithProvenance("event-bookmark", "second", runA) }},
		{"second run keeps the label", func() error { return store.SetBookmarkWithProvenance("event-bookmark", "second", runB) }},
		{"run adds a bookmark without label", func() error { return store.SetBookmarkWithProvenance("event-new-bookmark", "", runA) }},
		{"analyst relabels the human bookmark", func() error {
			return store.SetBookmarkWithCategory("event-bookmark", "analyst relabel", AnnotationCategoryHuman)
		}},

		{"agent tag before the bundle", func() error { return store.AddTag("child", "webshell", AnnotationCategoryAgent) }},
		{"agent bookmark before the bundle", func() error { return store.SetBookmarkWithCategory("child", "old", AnnotationCategoryAgent) }},
		{"bundle", reports(true, func() (bool, error) {
			return store.ApplyAgentAnnotationBundleIfMissing(
				"child", []string{" webshell ", "anydesk", "webshell"}, " bundle comment ", true, " AI bookmark ", bundle)
		})},
		{"bundle again", reports(false, func() (bool, error) {
			return store.ApplyAgentAnnotationBundleIfMissing(
				"child", []string{"anydesk", "webshell"}, "bundle comment", true, "AI bookmark", bundle)
		})},
		{"bundle without bookmark", func() error {
			return store.ApplyAgentAnnotationBundle("child-2", []string{"persistence"}, "second comment", false, "ignored", secondBundle)
		}},
	} {
		if err := step.write(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}

	requireRowsUnchanged(t, store, []string{
		"tag child agent 'anydesk'",
		"tag child agent 'webshell'",
		"tag child-2 agent 'persistence'",
		"tag event-tag agent 'beacon'",
		"tag event-tag agent 'reviewed'",
		"tag event-tag human 'reviewed'",
		"tag event-tag human 'zeta'",
		"comment 1 event-comment human 'analyst note'",
		"comment 2 event-comment agent 'agent note'",
		"comment 3 event-comment agent 'agent note'",
		"comment 4 event-comment agent 'run note'",
		"comment 5 event-comment agent 'run note'",
		"comment 6 child agent 'bundle comment'",
		"comment 7 child-2 agent 'second comment'",
		"bookmark child agent 'AI bookmark'",
		"bookmark event-bookmark agent 'second'",
		"bookmark event-bookmark human 'analyst relabel'",
		"bookmark event-new-bookmark agent ''",
		"provenance 1 tag event-tag row=NULL value='reviewed' run=run-a/scenario-a recorded=1 created=0 previous=0:NULL digest=0 reverted=0",
		"provenance 2 tag event-tag row=NULL value='beacon' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 3 tag event-tag row=NULL value='beacon' run=run-a/scenario-a recorded=1 created=0 previous=0:NULL digest=0 reverted=0",
		"provenance 4 comment event-comment row=4 value='run note' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
		"provenance 5 comment event-comment row=5 value='run note' run=run-b/scenario-b recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
		"provenance 6 bookmark event-bookmark row=NULL value='second' run=run-a/scenario-a recorded=1 created=0 previous=1:'first' digest=0 reverted=0",
		"provenance 7 bookmark event-bookmark row=NULL value='second' run=run-b/scenario-b recorded=1 created=0 previous=1:'second' digest=0 reverted=0",
		"provenance 8 bookmark event-new-bookmark row=NULL value='' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 9 tag child row=NULL value='webshell' run=run-score-shadow/score-shadow-correlation recorded=1 created=0 previous=0:NULL digest=0 reverted=0",
		"provenance 10 tag child row=NULL value='anydesk' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 11 comment child row=6 value='bundle comment' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
		"provenance 12 bookmark child row=NULL value='AI bookmark' run=run-score-shadow/score-shadow-correlation recorded=1 created=0 previous=1:'old' digest=0 reverted=0",
		"provenance 13 tag child-2 row=NULL value='persistence' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 14 comment child-2 row=7 value='second comment' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
	})
}

// An agent write that is refused writes nothing, neither the annotation nor
// its provenance: on a dismissed event, with incomplete or score-shadow
// provenance outside the bundle, with the reserved disposition tag, or with an
// unknown category.
func TestRefusedAnnotationWritesWriteNothing(t *testing.T) {
	store := openAnnotationsStore(t)
	const dismissed = "dismissed-event"
	if _, err := store.DismissCaseEvent(dismissed, CaseDispositionReasonFalsePositive, "Reviewed by analyst"); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	if err := store.AddTagWithProvenance("event-1", "kept", AnnotationProvenance{RunID: "run-0", ScenarioID: "scenario-0"}); err != nil {
		t.Fatalf("AddTagWithProvenance() error = %v", err)
	}
	before := annotationRows(t, store)

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	noRun := AnnotationProvenance{ScenarioID: "scenario-1"}
	gated := validScoreShadowBundleProvenance("child", "seed", "parent")
	dismissedBundle := validScoreShadowBundleProvenance(dismissed, "seed", "parent")
	ungated := validScoreShadowBundleProvenance("child", "seed", "parent")
	ungated.GateVersion = ""
	reserved := " " + strings.ToUpper(ReservedCaseDispositionTag) + " "
	blocked := func(err error) error {
		if !errors.Is(err, ErrHumanDispositionBlocksAgent) {
			return fmt.Errorf("error = %v, want ErrHumanDispositionBlocksAgent", err)
		}
		return nil
	}
	refusedReserved := func(err error) error {
		if !errors.Is(err, ErrReservedCaseDispositionTag) {
			return fmt.Errorf("error = %v, want ErrReservedCaseDispositionTag", err)
		}
		return nil
	}
	mentions := func(text string) func(error) error {
		return func(err error) error {
			if err == nil || !strings.Contains(err.Error(), text) {
				return fmt.Errorf("error = %v, want one that mentions %q", err, text)
			}
			return nil
		}
	}
	dropCreated := func(_ bool, err error) error { return err }

	for _, refused := range []struct {
		name  string
		write func() error
		check func(error) error
	}{
		{"agent tag on a dismissed event", func() error { return store.AddTag(dismissed, "beacon", AnnotationCategoryAgent) }, blocked},
		{"attributed tag on a dismissed event", func() error { return store.AddTagWithProvenance(dismissed, "beacon", run) }, blocked},
		{"agent comment on a dismissed event", func() error {
			return store.AddCommentWithCategory(dismissed, "note", AnnotationCategoryAgent)
		}, blocked},
		{"attributed comment on a dismissed event", func() error {
			return dropCreated(store.AddCommentWithProvenanceIfMissing(dismissed, "note", run))
		}, blocked},
		{"agent bookmark on a dismissed event", func() error {
			return store.SetBookmarkWithCategory(dismissed, "pick", AnnotationCategoryAgent)
		}, blocked},
		{"attributed bookmark on a dismissed event", func() error { return store.SetBookmarkWithProvenance(dismissed, "pick", run) }, blocked},
		{"bundle on a dismissed event", func() error {
			return dropCreated(store.ApplyAgentAnnotationBundleIfMissing(dismissed, []string{"beacon"}, "note", true, "pick", dismissedBundle))
		}, blocked},

		{"attributed tag without run", func() error { return store.AddTagWithProvenance("event-1", "beacon", noRun) }, mentions("run_id")},
		{"attributed comment without run", func() error {
			return dropCreated(store.AddCommentWithProvenanceIfMissing("event-1", "note", noRun))
		}, mentions("run_id")},
		{"attributed bookmark without run", func() error { return store.SetBookmarkWithProvenance("event-1", "pick", noRun) }, mentions("run_id")},
		{"score-shadow tag outside the bundle", func() error { return store.AddTagWithProvenance("child", "beacon", gated) }, mentions("atomic")},
		{"score-shadow comment outside the bundle", func() error {
			return dropCreated(store.AddCommentWithProvenanceIfMissing("child", "note", gated))
		}, mentions("atomic")},
		{"score-shadow bookmark outside the bundle", func() error { return store.SetBookmarkWithProvenance("child", "pick", gated) }, mentions("atomic")},
		{"bundle without score-shadow provenance", func() error {
			return dropCreated(store.ApplyAgentAnnotationBundleIfMissing("child", []string{"beacon"}, "note", false, "", ungated))
		}, mentions("gate_version")},
		{"bundle with an empty comment", func() error {
			return dropCreated(store.ApplyAgentAnnotationBundleIfMissing("child", []string{"beacon"}, " ", false, "", gated))
		}, mentions("non-empty comment")},

		{"reserved human tag", func() error { return dropCreated(store.AddTagIfMissing("event-1", reserved, AnnotationCategoryHuman)) }, refusedReserved},
		{"reserved agent tag", func() error { return store.AddTag("event-1", reserved, AnnotationCategoryAgent) }, refusedReserved},
		{"reserved attributed tag", func() error { return store.AddTagWithProvenance("event-1", reserved, run) }, refusedReserved},
		{"reserved tag in a bundle", func() error {
			return dropCreated(store.ApplyAgentAnnotationBundleIfMissing("child", []string{"beacon", reserved}, "note", false, "", gated))
		}, refusedReserved},

		{"tag with an unknown category", func() error { return store.AddTag("event-1", "beacon", "robot") }, mentions("human or agent")},
		{"comment with an unknown category", func() error { return store.AddCommentWithCategory("event-1", "note", "robot") }, mentions("human or agent")},
		{"bookmark with an unknown category", func() error { return store.SetBookmarkWithCategory("event-1", "pick", "robot") }, mentions("human or agent")},
	} {
		t.Run(refused.name, func(t *testing.T) {
			if err := refused.check(refused.write()); err != nil {
				t.Fatal(err)
			}
			requireRowsUnchanged(t, store, before)
		})
	}

	// Analysts can still annotate the dismissed event.
	if err := store.AddComment(dismissed, "Additional analyst context"); err != nil {
		t.Fatalf("human comment on the dismissed event: %v", err)
	}
}

// Every add path stores a tag without the blanks around it, as the bundle
// does, and its provenance records the stored tag. The HTTP API and the MCP
// tools trim a tag before they store it; the store must not depend on that,
// or a second spelling of a tag appears next to the first.
func TestTagAddPathsStoreTheTagTrimmed(t *testing.T) {
	store := openAnnotationsStore(t)
	run := AnnotationProvenance{RunID: "run-a", ScenarioID: "scenario-a"}
	for _, step := range []struct {
		name  string
		write func() error
	}{
		{"human tag", func() error { return store.AddTag("event-1", " beacon\t", AnnotationCategoryHuman) }},
		{"agent tag", reports(true, func() (bool, error) {
			return store.AddTagIfMissing("event-1", " beacon ", AnnotationCategoryAgent)
		})},
		{"the agent tag in another spelling", reports(false, func() (bool, error) {
			return store.AddTagIfMissing("event-1", "beacon", AnnotationCategoryAgent)
		})},
		{"attributed tag", func() error { return store.AddTagWithProvenance("event-2", " beacon ", run) }},
		{"bundle", func() error {
			return store.ApplyAgentAnnotationBundle("child", []string{" beacon "}, "note", false, "",
				validScoreShadowBundleProvenance("child", "seed", "parent"))
		}},
	} {
		if err := step.write(); err != nil {
			t.Errorf("%s: %v", step.name, err)
		}
	}

	requireRowsUnchanged(t, store, []string{
		"tag child agent 'beacon'",
		"tag event-1 agent 'beacon'",
		"tag event-1 human 'beacon'",
		"tag event-2 agent 'beacon'",
		"comment 1 child agent 'note'",
		"provenance 1 tag event-2 row=NULL value='beacon' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 2 tag child row=NULL value='beacon' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 3 comment child row=1 value='note' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
	})
}

// Every add path stores a comment and a bookmark label without the blanks
// around them, as the bundle does, and their provenance records the stored
// value. The HTTP API and the MCP tools trim both before they store them; the
// store must not depend on that.
func TestCommentAndLabelAddPathsStoreThemTrimmed(t *testing.T) {
	store := openAnnotationsStore(t)
	run := AnnotationProvenance{RunID: "run-a", ScenarioID: "scenario-a"}
	for _, step := range []struct {
		name  string
		write func() error
	}{
		{"human comment", func() error { return store.AddComment("event-1", " analyst note\n") }},
		{"agent comment", func() error {
			return store.AddCommentWithCategory("event-1", "\tagent note ", AnnotationCategoryAgent)
		}},
		{"attributed comment", reports(true, func() (bool, error) {
			return store.AddCommentWithProvenanceIfMissing("event-2", " run note ", run)
		})},
		{"human bookmark", func() error { return store.SetBookmark("event-1", " analyst pick ") }},
		{"agent bookmark", func() error {
			return store.SetBookmarkWithCategory("event-1", " agent pick", AnnotationCategoryAgent)
		}},
		{"attributed bookmark", func() error { return store.SetBookmarkWithProvenance("event-2", " run pick ", run) }},
		{"bundle", func() error {
			return store.ApplyAgentAnnotationBundle("child", []string{"beacon"}, " bundle note ", true, " bundle pick ",
				validScoreShadowBundleProvenance("child", "seed", "parent"))
		}},
	} {
		if err := step.write(); err != nil {
			t.Errorf("%s: %v", step.name, err)
		}
	}

	requireRowsUnchanged(t, store, []string{
		"tag child agent 'beacon'",
		"comment 1 event-1 human 'analyst note'",
		"comment 2 event-1 agent 'agent note'",
		"comment 3 event-2 agent 'run note'",
		"comment 4 child agent 'bundle note'",
		"bookmark child agent 'bundle pick'",
		"bookmark event-1 agent 'agent pick'",
		"bookmark event-1 human 'analyst pick'",
		"bookmark event-2 agent 'run pick'",
		"provenance 1 comment event-2 row=3 value='run note' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
		"provenance 2 bookmark event-2 row=NULL value='run pick' run=run-a/scenario-a recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 3 tag child row=NULL value='beacon' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
		"provenance 4 comment child row=4 value='bundle note' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=1 reverted=0",
		"provenance 5 bookmark child row=NULL value='bundle pick' run=run-score-shadow/score-shadow-correlation recorded=1 created=1 previous=0:NULL digest=0 reverted=0",
	})
}
