package storage

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// insertConfirmedDisposition writes an analyst's confirmation the way the
// store records it: the current decision and its history row.
func insertConfirmedDisposition(store *AnnotationsStore, eventID string) error {
	if _, err := store.db.Exec(`
		INSERT INTO case_dispositions (event_id, status, reason) VALUES (?, 'confirmed', 'malicious')`,
		eventID,
	); err != nil {
		return err
	}
	_, err := store.db.Exec(`
		INSERT INTO case_disposition_history (event_id, status, reason) VALUES (?, 'confirmed', 'malicious')`,
		eventID,
	)
	return err
}

// A confirmed verdict is a disposition status of its own, in a new database and
// in one an earlier release wrote.
func TestCaseDispositionTablesAcceptAConfirmedVerdict(t *testing.T) {
	schemas := historicAnnotationSchemas()
	for name, dir := range map[string]string{"new database": t.TempDir(), "earlier release": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			if name == "earlier release" {
				createHistoricAnnotationDatabase(t, dir, schemas[len(schemas)-1])
			}
			store, err := NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if err := insertConfirmedDisposition(store, "event-confirmed"); err != nil {
				t.Fatalf("record a confirmed disposition: %v", err)
			}
			disposition, err := store.GetCaseDisposition("event-confirmed")
			if err != nil || disposition == nil || disposition.Status != "confirmed" || disposition.Reason != "malicious" {
				t.Fatalf("GetCaseDisposition() = %#v, %v", disposition, err)
			}
		})
	}
}

// A confirmation asks for more analysis, not less: unlike a dismissal it does
// not block agent annotations.
func TestConfirmedCaseDispositionAllowsAgentAnnotations(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const eventID = "event-confirmed"
	if err := insertConfirmedDisposition(store, eventID); err != nil {
		t.Fatalf("record a confirmed disposition: %v", err)
	}
	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	if err := store.AddTagWithProvenance(eventID, "c2-beacon", provenance); err != nil {
		t.Fatalf("agent tag on a confirmed event: %v", err)
	}
	if err := store.AddCommentWithProvenance(eventID, "[AI agent] Same beacon interval as the seed.", provenance); err != nil {
		t.Fatalf("agent comment on a confirmed event: %v", err)
	}

	if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	if err := store.AddTagWithProvenance(eventID, "other", provenance); !errors.Is(err, ErrHumanDispositionBlocksAgent) {
		t.Fatalf("agent tag on a dismissed event error = %v, want the human-disposition guard", err)
	}
}

func TestConfirmCaseEventRecordsAndReplacesDecisions(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const eventID = "event-1"
	commentTexts := func() []string {
		t.Helper()
		comments, err := store.GetComments(eventID)
		if err != nil {
			t.Fatal(err)
		}
		texts := make([]string, len(comments))
		for i, comment := range comments {
			texts[i] = comment.Comment
		}
		return texts
	}

	confirmed, err := store.ConfirmCaseEvent(eventID, " Malicious ", " Beacon to known C2 ")
	if err != nil {
		t.Fatalf("ConfirmCaseEvent() error = %v", err)
	}
	if confirmed.Status != CaseDispositionConfirmed || confirmed.Reason != CaseConfirmationMalicious ||
		confirmed.Note != "Beacon to known C2" || confirmed.Category != AnnotationCategoryHuman {
		t.Fatalf("confirmed = %#v", confirmed)
	}
	// An identical retry adds no audit records.
	if _, err := store.ConfirmCaseEvent(eventID, CaseConfirmationMalicious, "Beacon to known C2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonFalsePositive, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConfirmCaseEvent(eventID, CaseConfirmationSuspicious, ""); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 0 {
		t.Fatalf("tags after confirming a dismissal = %#v, %v; want the reserved tag removed", tags, err)
	}
	if _, err := store.RestoreCaseEvent(eventID); err != nil {
		t.Fatal(err)
	}

	history, err := store.GetCaseDispositionHistory(eventID)
	if err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, entry := range history {
		statuses = append(statuses, entry.Status+" "+entry.Reason)
	}
	if want := []string{"confirmed malicious", "dismissed false_positive", "confirmed suspicious", "active "}; !slices.Equal(statuses, want) {
		t.Fatalf("history = %q, want %q", statuses, want)
	}
	if want := []string{
		"Human decision: Confirmed as malicious for this case. Note: Beacon to known C2",
		`Human decision: Marked as "False positive" for this case.`,
		"Human decision: Confirmed as suspicious for this case.",
		"Human decision: Withdrew the confirmation for this case.",
	}; !slices.Equal(commentTexts(), want) {
		t.Fatalf("comments = %q, want %q", commentTexts(), want)
	}
}

func TestConfirmCaseEventValidatesTheVerdict(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, verdict := range []string{"", "benign", "unknown", CaseDispositionReasonFalsePositive} {
		if _, err := store.ConfirmCaseEvent("event-1", verdict, ""); !errors.Is(err, ErrInvalidCaseDispositionReason) {
			t.Fatalf("ConfirmCaseEvent(%q) error = %v, want %v", verdict, err, ErrInvalidCaseDispositionReason)
		}
	}
	if _, err := store.ConfirmCaseEvent("event-1", CaseConfirmationSuspicious, strings.Repeat("x", maxCaseDispositionNoteCharacters+1)); !errors.Is(err, ErrInvalidCaseDispositionNote) {
		t.Fatalf("ConfirmCaseEvent(long note) error = %v, want %v", err, ErrInvalidCaseDispositionNote)
	}
	if disposition, err := store.GetCaseDisposition("event-1"); err != nil || disposition != nil {
		t.Fatalf("GetCaseDisposition() = %#v, %v; want no decision", disposition, err)
	}
}

// An analyst's own case:not-relevant tag, applied before the dismissal, stays
// when a confirmation replaces the dismissal.
func TestConfirmCaseEventKeepsALegacyReservedTag(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const eventID = "legacy-event"
	if _, err := store.db.Exec(
		"INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)",
		eventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonNotRelevant, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConfirmCaseEvent(eventID, CaseConfirmationMalicious, ""); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 1 {
		t.Fatalf("tags = %#v, %v; want the analyst's tag kept", tags, err)
	}
}

// The comments that record case decisions are not analyst notes; an analyst
// comment that starts with the same words is one on an event without a
// decision.
func TestGetNotedEventIDsLeavesOutDecisionComments(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.ConfirmCaseEvent("decided", CaseConfirmationMalicious, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DismissCaseEvent("decided-and-noted", CaseDispositionReasonDuplicate, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.AddComment("decided-and-noted", "Same file as on host 2."); err != nil {
		t.Fatal(err)
	}
	if err := store.AddComment("look-alike", "Human decision: escalate."); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCommentWithCategory("agent-noted", "Human decision: (quoted)", AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		categories []string
		want       []string
	}{
		{[]string{AnnotationCategoryHuman}, []string{"decided-and-noted", "look-alike"}},
		{[]string{AnnotationCategoryHuman, AnnotationCategoryAgent}, []string{"agent-noted", "decided-and-noted", "look-alike"}},
	} {
		got, err := store.GetNotedEventIDsByCategories(test.categories)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		if !slices.Equal(got, test.want) {
			t.Fatalf("GetNotedEventIDsByCategories(%v) = %q, want %q", test.categories, got, test.want)
		}
	}
}
