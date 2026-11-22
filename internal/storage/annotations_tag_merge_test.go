package storage

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// An analyst merges tag variants into one name, or renames a tag, in the web
// UI. Every tag of the chosen names, an analyst's or an agent's, gets the
// target; an event that already carries the target keeps one. Agent tags stay
// with their runs, and one Undo puts everything back as it was.

func openTagMergeStore(t *testing.T, dir string) *AnnotationsStore {
	t.Helper()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// tagRows lists every tag as "event category:tag".
func tagRows(t *testing.T, store *AnnotationsStore) []string {
	t.Helper()
	rows, err := queryStrings(store.db, "SELECT event_id || ' ' || category || ':' || tag FROM tags ORDER BY 1")
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}
	return rows
}

// tagMergeDump is every column of the tags and their provenance, to compare
// a case before a merge with the case after its Undo.
func tagMergeDump(t *testing.T, store *AnnotationsStore) []string {
	t.Helper()
	tags, err := queryStrings(store.db, `
		SELECT event_id || '|' || tag || '|' || category || '|' || COALESCE(created_at, 'null') FROM tags ORDER BY 1`)
	if err != nil {
		t.Fatalf("dump tags: %v", err)
	}
	records, err := queryStrings(store.db, `
		SELECT id || '|' || annotation_type || '|' || COALESCE(annotation_row_id, 'null') || '|' || event_id || '|' ||
		       value || '|' || category || '|' || run_id || '|' || scenario_id || '|' || COALESCE(seed_event_id, 'null') || '|' ||
		       COALESCE(relationship, 'null') || '|' || COALESCE(reason, 'null') || '|' || COALESCE(metadata_json, 'null') || '|' ||
		       mutation_recorded || '|' || mutation_created || '|' || previous_exists || '|' || COALESCE(previous_value, 'null') || '|' ||
		       COALESCE(reverted_at, 'null') || '|' || COALESCE(payload_digest, 'null') || '|' || COALESCE(created_at, 'null')
		FROM annotation_provenance ORDER BY id`)
	if err != nil {
		t.Fatalf("dump provenance: %v", err)
	}
	return append(tags, records...)
}

func requireTagRows(t *testing.T, store *AnnotationsStore, what string, want ...string) {
	t.Helper()
	if got := tagRows(t, store); !slices.Equal(got, want) {
		t.Fatalf("%s: tags =\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// tagRunOf returns the run that the event's agent tag names as its latest
// attribution, or "" when it has none.
func tagRunOf(t *testing.T, store *AnnotationsStore, eventID, tag string) string {
	t.Helper()
	tags, err := store.GetTags(eventID)
	if err != nil {
		t.Fatalf("GetTags(%s) error = %v", eventID, err)
	}
	for _, candidate := range tags {
		if candidate.Name == tag && candidate.Category == AnnotationCategoryAgent && candidate.Provenance != nil {
			return candidate.Provenance.RunID
		}
	}
	return ""
}

func TestMergeTagsRenamesATagOfEveryOrigin(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "triage"}
	mustAnnotate(t, "AddTag(e1, human)", store.AddTag("e1", "Persistence", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTag(e2, human)", store.AddTag("e2", "Persistence", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTagWithProvenance(e2)", store.AddTagWithProvenance("e2", "Persistence", runA))
	mustAnnotate(t, "AddTag(e3, human)", store.AddTag("e3", "unrelated", AnnotationCategoryHuman))

	merge, err := store.MergeTags([]string{" Persistence "}, " persistence ")
	if err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	if merge.ID <= 0 || merge.Target != "persistence" || !slices.Equal(merge.Sources, []string{"Persistence"}) ||
		merge.Human != 2 || merge.Agent != 1 || merge.Collapsed != 0 {
		t.Fatalf("MergeTags() = %+v, want an ID, target persistence, source Persistence, 2 human and 1 agent tags, none collapsed", merge)
	}
	requireTagRows(t, store, "after the rename",
		"e1 human:persistence", "e2 agent:persistence", "e2 human:persistence", "e3 human:unrelated")
	if run := tagRunOf(t, store, "e2", "persistence"); run != "run-A" {
		t.Fatalf("run of the renamed agent tag = %q, want run-A", run)
	}
	counts, err := store.GetAllTagOriginCounts()
	if err != nil {
		t.Fatalf("GetAllTagOriginCounts() error = %v", err)
	}
	want := map[string]TagOriginCounts{"persistence": {Count: 2, Human: 2, Agent: 1}, "unrelated": {Count: 1, Human: 1}}
	if len(counts) != len(want) || counts["persistence"] != want["persistence"] || counts["unrelated"] != want["unrelated"] {
		t.Fatalf("tag counts = %+v, want %+v", counts, want)
	}
}

// seedCobaltStrikeVariants tags three events with spellings of one finding,
// by an analyst and by two runs. Run A created cobalt-strike on e1 before run
// B tagged the same event cobaltstrike.
func seedCobaltStrikeVariants(t *testing.T, store *AnnotationsStore) {
	t.Helper()
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "triage"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "triage"}
	mustAnnotate(t, "AddTagWithProvenance(e1, A)", store.AddTagWithProvenance("e1", "cobalt-strike", runA))
	mustAnnotate(t, "AddTagWithProvenance(e1, B)", store.AddTagWithProvenance("e1", "cobaltstrike", runB))
	mustAnnotate(t, "AddTag(e1, human)", store.AddTag("e1", "CobaltStrike", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTagWithProvenance(e2, B)", store.AddTagWithProvenance("e2", "cobaltstrike-indicator", runB))
	mustAnnotate(t, "AddTag(e2, human)", store.AddTag("e2", "cobalt-strike", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTag(e3, human)", store.AddTag("e3", "CobaltStrike", AnnotationCategoryHuman))
}

func TestMergeTagsIntoAnExistingTagKeepsOneOnEachEvent(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	seedCobaltStrikeVariants(t, store)

	merge, err := store.MergeTags([]string{"cobaltstrike", "cobaltstrike-indicator", "CobaltStrike", "cobalt-strike"}, "cobalt-strike")
	if err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	// The target itself is not a source; e1's agent cobaltstrike collapsed
	// into the cobalt-strike run A had put there.
	if !slices.Equal(merge.Sources, []string{"cobaltstrike", "cobaltstrike-indicator", "CobaltStrike"}) ||
		merge.Human != 2 || merge.Agent != 2 || merge.Collapsed != 1 {
		t.Fatalf("MergeTags() = %+v, want three sources, 2 human and 2 agent tags, one collapsed", merge)
	}
	requireTagRows(t, store, "after the merge",
		"e1 agent:cobalt-strike", "e1 human:cobalt-strike",
		"e2 agent:cobalt-strike", "e2 human:cobalt-strike",
		"e3 human:cobalt-strike")
	counts, err := store.GetAllTagOriginCounts()
	if err != nil {
		t.Fatalf("GetAllTagOriginCounts() error = %v", err)
	}
	if want := (TagOriginCounts{Count: 3, Human: 3, Agent: 2}); len(counts) != 1 || counts["cobalt-strike"] != want {
		t.Fatalf("tag counts = %+v, want only cobalt-strike %+v", counts, want)
	}
}

// Undoing a run after a merge removes the agent tags it created under their
// new name and keeps the ones another run claims, as before the merge; the
// next opening of the store keeps every run's claim.
func TestMergedAgentTagsStayRevertibleWithTheirRuns(t *testing.T) {
	dir := t.TempDir()
	store := openTagMergeStore(t, dir)
	seedCobaltStrikeVariants(t, store)
	if _, err := store.MergeTags([]string{"cobaltstrike", "cobaltstrike-indicator"}, "cobalt-strike"); err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	if run := tagRunOf(t, store, "e2", "cobalt-strike"); run != "run-B" {
		t.Fatalf("run of e2's merged agent tag = %q, want run-B", run)
	}
	_ = store.Close()
	store = openTagMergeStore(t, dir)

	result, err := store.RevertAgentAnnotations("run-A")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
	}
	if result.TagsRemoved != 0 || result.TagsPreserved != 1 {
		t.Fatalf("undoing run A = %+v, want e1's tag preserved: run B claims it since the merge", result)
	}
	result, err = store.RevertAgentAnnotations("run-B")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
	}
	if result.TagsRemoved != 2 || result.TagsPreserved != 0 || result.Skipped != 0 {
		t.Fatalf("undoing run B = %+v, want both agent tags removed", result)
	}
	requireTagRows(t, store, "after undoing both runs",
		"e1 human:CobaltStrike", "e2 human:cobalt-strike", "e3 human:CobaltStrike")
}

// A run that only claimed a tag another run created removes it once it is
// the last claim, also after the tag was renamed.
func TestRenamedAgentTagRemembersThatARunCreatedIt(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("e1", "webshell", AnnotationProvenance{RunID: "run-A", ScenarioID: "triage"}))
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("e1", "webshell", AnnotationProvenance{RunID: "run-B", ScenarioID: "triage"}))
	if _, err := store.RevertAgentAnnotations("run-A"); err != nil {
		t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
	}
	if _, err := store.MergeTags([]string{"webshell"}, "web-shell"); err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	result, err := store.RevertAgentAnnotations("run-B")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
	}
	if result.TagsRemoved != 1 {
		t.Fatalf("undoing run B = %+v, want the renamed tag removed", result)
	}
	requireTagRows(t, store, "after undoing run B")
}

// Two runs that tagged an event alike both keep their claim on the renamed
// tag, also after the store opens again.
func TestRenamedAgentTagKeepsTheClaimOfEveryRun(t *testing.T) {
	dir := t.TempDir()
	store := openTagMergeStore(t, dir)
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("e1", "webshell", AnnotationProvenance{RunID: "run-A", ScenarioID: "triage"}))
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("e1", "webshell", AnnotationProvenance{RunID: "run-B", ScenarioID: "triage"}))
	if _, err := store.MergeTags([]string{"webshell"}, "web-shell"); err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	_ = store.Close()
	store = openTagMergeStore(t, dir)

	result, err := store.RevertAgentAnnotations("run-B")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
	}
	if result.TagsRemoved != 0 || result.TagsPreserved != 1 {
		t.Fatalf("undoing run B = %+v, want the tag preserved: run A claims it", result)
	}
	if result, err = store.RevertAgentAnnotations("run-A"); err != nil || result.TagsRemoved != 1 {
		t.Fatalf("undoing run A = %+v, %v; want the tag removed", result, err)
	}
	requireTagRows(t, store, "after undoing both runs")
}

func TestUndoTagMergeRestoresTheTagsAndTheirProvenanceExactly(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	seedCobaltStrikeVariants(t, store)
	// A blank-padded spelling an older version stored counts as its trimmed
	// name and comes back as it was.
	if _, err := store.db.Exec("INSERT INTO tags (event_id, tag, category, created_at) VALUES ('e4', ' CobaltStrike ', 'human', '2025-01-02 03:04:05')"); err != nil {
		t.Fatalf("seed a padded tag: %v", err)
	}
	before := tagMergeDump(t, store)

	merge, err := store.MergeTags([]string{"cobaltstrike", "cobaltstrike-indicator", "CobaltStrike"}, "cobalt-strike")
	if err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	if merge.Human != 3 {
		t.Fatalf("MergeTags() = %+v, want 3 human tags, the padded one among them", merge)
	}
	if err := store.UndoTagMerge(merge.ID); err != nil {
		t.Fatalf("UndoTagMerge() error = %v", err)
	}
	if after := tagMergeDump(t, store); !slices.Equal(after, before) {
		t.Fatalf("after Undo:\n  %s\nwant\n  %s", strings.Join(after, "\n  "), strings.Join(before, "\n  "))
	}
	if err := store.UndoTagMerge(merge.ID); !errors.Is(err, ErrTagMergeNotFound) {
		t.Fatalf("second UndoTagMerge() error = %v, want ErrTagMergeNotFound", err)
	}
}

// Undo reverts exactly what the merge did, so it refuses once a tag the merge
// wrote or a run's claim it moved changed.
func TestUndoTagMergeRefusesAfterTheMergedTagsChanged(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(store *AnnotationsStore) error
	}{
		{"an analyst removed a merged tag", func(store *AnnotationsStore) error {
			return store.DeleteTag("e3", "cobalt-strike")
		}},
		{"a run was undone", func(store *AnnotationsStore) error {
			_, err := store.RevertAgentAnnotations("run-B")
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := openTagMergeStore(t, t.TempDir())
			seedCobaltStrikeVariants(t, store)
			merge, err := store.MergeTags([]string{"cobaltstrike", "cobaltstrike-indicator", "CobaltStrike"}, "cobalt-strike")
			if err != nil {
				t.Fatalf("MergeTags() error = %v", err)
			}
			mustAnnotate(t, "change", test.change(store))
			before := tagMergeDump(t, store)
			if err := store.UndoTagMerge(merge.ID); !errors.Is(err, ErrTagMergeChanged) {
				t.Fatalf("UndoTagMerge() error = %v, want ErrTagMergeChanged", err)
			}
			if after := tagMergeDump(t, store); !slices.Equal(after, before) {
				t.Fatalf("a refused Undo changed the case:\n  %s\nwant\n  %s", strings.Join(after, "\n  "), strings.Join(before, "\n  "))
			}
		})
	}
}

// Migration 4 gives a case from an earlier version the table that records
// merges, and leaves its tags as they are.
func TestAnnotationsMigration4AddsTheTagMergeTable(t *testing.T) {
	dir := t.TempDir()
	createAnnotationDatabaseAtVersion(t, dir, 3, `INSERT INTO tags (event_id, tag, category) VALUES ('e1', 'Persistence', 'human')`)
	store := openTagMergeStore(t, dir)
	var version int
	// The opening runs the later migrations too.
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version < 4 {
		t.Fatalf("schema version = %d, err = %v; want 4 or later", version, err)
	}
	requireTagRows(t, store, "after the upgrade", "e1 human:Persistence")
	merge, err := store.MergeTags([]string{"Persistence"}, "persistence")
	if err != nil {
		t.Fatalf("MergeTags() error = %v", err)
	}
	if err := store.UndoTagMerge(merge.ID); err != nil {
		t.Fatalf("UndoTagMerge() error = %v", err)
	}
	requireTagRows(t, store, "after the merge and its Undo", "e1 human:Persistence")
}

func TestMergeTagsRefusesWhatItCannotMerge(t *testing.T) {
	store := openTagMergeStore(t, t.TempDir())
	mustAnnotate(t, "AddTag", store.AddTag("e1", "alpha", AnnotationCategoryHuman))
	for _, test := range []struct {
		name    string
		sources []string
		target  string
		want    error
	}{
		{"an empty target", []string{"alpha"}, "  ", &InputLimitError{}},
		{"a dot-only target", []string{"alpha"}, "..", ErrDotOnlyTag},
		{"the dismissal tag as target", []string{"alpha"}, "Case:Not-Relevant", ErrReservedCaseDispositionTag},
		{"the dismissal tag as source", []string{"case:not-relevant"}, "beta", ErrReservedCaseDispositionTag},
		{"no source", []string{" ", ""}, "beta", ErrNoTagsToMerge},
		{"only the target", []string{"alpha"}, "alpha", ErrNoTagsToMerge},
		{"an unknown source", []string{"alpha", "missing"}, "beta", &TagNotFoundError{Tag: "missing"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := store.MergeTags(test.sources, test.target)
			var limit *InputLimitError
			var notFound *TagNotFoundError
			switch want := test.want.(type) {
			case *InputLimitError:
				if !errors.As(err, &limit) {
					t.Fatalf("MergeTags() error = %v, want an input limit error", err)
				}
			case *TagNotFoundError:
				if !errors.As(err, &notFound) || notFound.Tag != want.Tag {
					t.Fatalf("MergeTags() error = %v, want tag %q not found", err, want.Tag)
				}
			default:
				if !errors.Is(err, test.want) {
					t.Fatalf("MergeTags() error = %v, want %v", err, test.want)
				}
			}
			requireTagRows(t, store, "after a refused merge", "e1 human:alpha")
		})
	}
}
