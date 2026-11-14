package storage

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// markCommentsDeleted soft-deletes the comments with these texts as a
// deletion leaves them: the row stays, with its deletion time.
func markCommentsDeleted(t *testing.T, store *AnnotationsStore, texts ...string) {
	t.Helper()
	for _, text := range texts {
		result, err := store.db.Exec("UPDATE comments SET deleted_at = '2026-11-14T10:00:00Z' WHERE comment = ?", text)
		if err != nil {
			t.Fatalf("delete comment %q: %v", text, err)
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			t.Fatalf("delete comment %q changed %d rows, want 1", text, changed)
		}
	}
}

func commentTexts(comments []Comment) []string {
	texts := make([]string, 0, len(comments))
	for _, comment := range comments {
		texts = append(texts, comment.Comment)
	}
	return texts
}

// A deleted comment leaves every read: the event's comments and their count,
// the event list, the Case view and exports, the commented-by filters, and
// the current attribution of a run.
func TestDeletedCommentsAreLeftOutOfEveryRead(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runA := AnnotationProvenance{RunID: "run-a", ScenarioID: "scenario-a"}
	runB := AnnotationProvenance{RunID: "run-b", ScenarioID: "scenario-b"}
	// event-kept keeps a live comment of each origin; every comment of
	// event-gone is deleted.
	for _, write := range []func() error{
		func() error { return store.AddComment("event-kept", "kept note") },
		func() error { return store.AddComment("event-kept", "deleted note") },
		func() error { return store.AddCommentWithProvenance("event-kept", "[AI agent] kept", runA) },
		func() error { return store.AddComment("event-gone", "only note") },
		func() error { return store.AddCommentWithProvenance("event-gone", "[AI agent] deleted", runB) },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	markCommentsDeleted(t, store, "deleted note", "only note", "[AI agent] deleted")
	kept := []string{"kept note", "[AI agent] kept"}

	for _, eventID := range []string{"event-kept", "event-gone"} {
		comments, err := store.GetComments(eventID)
		if err != nil {
			t.Fatalf("GetComments(%s) error = %v", eventID, err)
		}
		want := []string{}
		if eventID == "event-kept" {
			want = kept
		}
		if got := commentTexts(comments); !slices.Equal(got, want) {
			t.Fatalf("GetComments(%s) = %q, want %q", eventID, got, want)
		}
	}
	single, err := store.GetEventAnnotations("event-kept")
	if err != nil || single.CommentCount != 2 {
		t.Fatalf("GetEventAnnotations() comment count = %+v, %v; want 2", single, err)
	}
	summary, err := store.GetEventAnnotationsBatch([]string{"event-kept", "event-gone"})
	if err != nil {
		t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
	}
	if summary["event-kept"].CommentCount != 2 || summary["event-gone"].CommentCount != 0 {
		t.Fatalf("event list comment counts = %d, %d; want 2, 0", summary["event-kept"].CommentCount, summary["event-gone"].CommentCount)
	}
	full, err := store.GetEventAnnotationsFullBatch([]string{"event-kept", "event-gone"})
	if err != nil {
		t.Fatalf("GetEventAnnotationsFullBatch() error = %v", err)
	}
	if got := commentTexts(full["event-kept"].Comments); !slices.Equal(got, kept) || full["event-kept"].CommentCount != 2 {
		t.Fatalf("Case view comments of event-kept = %q (count %d), want %q", got, full["event-kept"].CommentCount, kept)
	}
	if len(full["event-gone"].Comments) != 0 || full["event-gone"].CommentCount != 0 {
		t.Fatalf("Case view comments of event-gone = %+v, want none", full["event-gone"])
	}

	for name, read := range map[string]func() ([]string, error){
		"GetCommentedEventIDs":                       store.GetCommentedEventIDs,
		"GetCommentedEventIDsByCategories(human)":    func() ([]string, error) { return store.GetCommentedEventIDsByCategories([]string{"human"}) },
		"GetCommentedEventIDsByCategories(agent)":    func() ([]string, error) { return store.GetCommentedEventIDsByCategories([]string{"agent"}) },
		"GetNotedEventIDsByCategories(human, agent)": func() ([]string, error) { return store.GetNotedEventIDsByCategories([]string{"human", "agent"}) },
	} {
		got, err := read()
		if err != nil {
			t.Fatalf("%s error = %v", name, err)
		}
		if !slices.Equal(got, []string{"event-kept"}) {
			t.Fatalf("%s = %q, want only event-kept", name, got)
		}
	}

	current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{AnnotationType: "comment", CurrentOnly: true})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance() error = %v", err)
	}
	if len(current) != 1 || current[0].Provenance.RunID != "run-a" {
		t.Fatalf("current comment attribution = %+v, want run-a's only", current)
	}
	runEvents, err := store.GetAgentRunEvents("run-b")
	if err != nil || len(runEvents.AnnotatedEventIDs) != 0 {
		t.Fatalf("GetAgentRunEvents(run-b) = %+v, %v; want no annotated events", runEvents, err)
	}
}

// The scan-removal guard counts only what still stands and the analyst can
// remove: a deleted comment, a reverted assessment and its evidence, the
// closed attribution of a reverted run, a dry run's assessment, and a verdict
// the analyst withdrew, with the comments that record it, keep nothing.
func TestReferencedEventIDsCountOnlyLiveReferences(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	reverted := validAIAssessment("reverted-assessment", "run-reverted", "scenario", time.Time{})
	reverted.EvidenceEventIDs = []string{"reverted-assessment", "reverted-evidence"}
	live := validAIAssessment("live-assessment", "run-live", "scenario", time.Time{})
	live.EvidenceEventIDs = []string{"live-assessment", "live-evidence"}
	dryRun := validAIAssessment("dry-run-assessment", "run-dry", "scenario", time.Time{})
	dryRun.DryRun = true
	for _, write := range []func() error{
		func() error { return store.AddComment("deleted-comment", "deleted note") },
		func() error { return store.AddComment("live-comment", "live note") },
		func() error { _, err := store.UpsertAIAssessment(reverted); return err },
		func() error { _, err := store.UpsertAIAssessment(live); return err },
		func() error { _, err := store.UpsertAIAssessment(dryRun); return err },
		func() error {
			return store.AddTagWithProvenance("reverted-tag", "beacon", AnnotationProvenance{
				RunID: "run-reverted", ScenarioID: "scenario", SeedEventID: "reverted-seed",
			})
		},
		func() error { _, err := store.RevertAgentAnnotations("run-reverted"); return err },
		func() error { _, err := store.DismissCaseEvent("restored", "false_positive", ""); return err },
		func() error { _, err := store.RestoreCaseEvent("restored"); return err },
		func() error { _, err := store.DismissCaseEvent("dismissed", "false_positive", ""); return err },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	markCommentsDeleted(t, store, "deleted note")

	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatalf("ReferencedEventIDs() error = %v", err)
	}
	want := []string{"dismissed", "live-assessment", "live-comment", "live-evidence"}
	if !slices.Equal(got, want) {
		t.Fatalf("ReferencedEventIDs() = %q, want %q", got, want)
	}
}

// DeleteComment hides a comment and RestoreComment brings it back with its ID,
// text and time. Repeating either changes nothing, a comment of another event
// is not found, and an agent comment that a run claims stays.
func TestDeleteAndRestoreComment(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, write := range []func() error{
		func() error { return store.AddComment("event-1", "analyst note") },
		func() error {
			return store.AddCommentWithCategory("event-1", "external client note", AnnotationCategoryAgent)
		},
		func() error {
			return store.AddCommentWithProvenance("event-1", "[AI agent] run note", AnnotationProvenance{RunID: "run-7", ScenarioID: "triage"})
		},
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	before, err := store.GetComments("event-1")
	if err != nil || len(before) != 3 {
		t.Fatalf("GetComments() = %#v, %v", before, err)
	}
	analyst, external, ofRun := before[0], before[1], before[2]

	for _, step := range []struct {
		name   string
		change func(string, int64) (bool, error)
		id     int64
		want   bool
	}{
		{"delete the analyst comment", store.DeleteComment, analyst.ID, true},
		{"delete it again", store.DeleteComment, analyst.ID, false},
		{"delete the agent comment without a run", store.DeleteComment, external.ID, true},
		{"restore the analyst comment", store.RestoreComment, analyst.ID, true},
		{"restore it again", store.RestoreComment, analyst.ID, false},
	} {
		if changed, err := step.change("event-1", step.id); err != nil || changed != step.want {
			t.Fatalf("%s = %v, %v; want %v", step.name, changed, err, step.want)
		}
	}
	after, err := store.GetComments("event-1")
	if err != nil || len(after) != 2 || after[0] != analyst || after[1].ID != ofRun.ID {
		t.Fatalf("comments after the restore = %#v, %v; want the analyst's as before and the run's", after, err)
	}

	var runComment *AgentCommentRunError
	if _, err := store.DeleteComment("event-1", ofRun.ID); !errors.As(err, &runComment) ||
		runComment.RunID != "run-7" || runComment.ScenarioID != "triage" {
		t.Fatalf("DeleteComment(run comment) error = %v, want an AgentCommentRunError naming run-7", err)
	}
	for name, change := range map[string]func(string, int64) (bool, error){
		"DeleteComment": store.DeleteComment, "RestoreComment": store.RestoreComment,
	} {
		if _, err := change("event-2", analyst.ID); !errors.Is(err, ErrCommentNotFound) {
			t.Fatalf("%s of another event's comment error = %v, want ErrCommentNotFound", name, err)
		}
	}
}

// Each kind of live reference is released its own way, so each event counts
// under the kind the analyst acts on: an agent comment that a run claims under
// the run's results and one that no run claims under comments; the tag that
// mirrors a dismissal under the verdict.
func TestReferencedEventIDsByKind(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	selection, err := store.CreateSelection("triage")
	if err != nil {
		t.Fatal(err)
	}
	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "triage", SeedEventID: "seed"}
	for _, write := range []func() error{
		func() error { return store.AddComment("analyst-comment", "note") },
		func() error {
			return store.AddCommentWithCategory("external-comment", "client note", AnnotationCategoryAgent)
		},
		func() error { return store.AddCommentWithProvenance("run-comment", "[AI agent] note", run) },
		func() error { return store.AddTag("analyst-tag", "review", AnnotationCategoryHuman) },
		func() error { return store.AddTagWithProvenance("agent-tag", "beacon", run) },
		func() error { return store.SetBookmark("analyst-bookmark", "") },
		func() error { return store.AddToSelection(selection, "selected") },
		func() error { _, err := store.DismissCaseEvent("dismissed", "false_positive", ""); return err },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}

	got, err := store.ReferencedEventIDsByKind()
	if err != nil {
		t.Fatalf("ReferencedEventIDsByKind() error = %v", err)
	}
	want := EventReferences{
		ReferenceComments:     {"analyst-comment", "external-comment"},
		ReferenceAnalystMarks: {"analyst-bookmark", "analyst-tag"},
		ReferenceSelections:   {"selected"},
		ReferenceVerdicts:     {"dismissed"},
		ReferenceAgentResults: {"agent-tag", "run-comment", "seed"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ReferencedEventIDsByKind() = %v, want %v", got, want)
	}
}
