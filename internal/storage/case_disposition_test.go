package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCaseDispositionDismissAndRestoreAreAtomicAndAuditable(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const eventID = "event-1"
	if err := store.AddCommentWithCategory(eventID, "AI finding", AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	disposition, err := store.DismissCaseEvent(
		eventID,
		CaseDispositionReasonIncorrectAIInterpretation,
		"THOR audit log, not attacker activity",
	)
	if err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	if disposition.Status != CaseDispositionDismissed || disposition.Reason != CaseDispositionReasonIncorrectAIInterpretation || disposition.Category != AnnotationCategoryHuman {
		t.Fatalf("disposition = %#v", disposition)
	}

	tags, err := store.GetTags(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Name != ReservedCaseDispositionTag || tags[0].Category != AnnotationCategoryHuman {
		t.Fatalf("tags = %#v, want reserved human tag", tags)
	}
	comments, err := store.GetComments(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 || comments[1].Category != AnnotationCategoryHuman {
		t.Fatalf("comments = %#v, want AI source and human audit comment", comments)
	}

	// An identical retry must not add duplicate audit records.
	if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonIncorrectAIInterpretation, "THOR audit log, not attacker activity"); err != nil {
		t.Fatal(err)
	}
	history, err := store.GetCaseDispositionHistory(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Status != CaseDispositionDismissed {
		t.Fatalf("history = %#v, want one dismissal", history)
	}

	// Further agent annotations are rejected while the authoritative human
	// dismissal is current.
	if err := store.AddCommentWithCategory(eventID, "Another AI finding", AnnotationCategoryAgent); !errors.Is(err, ErrHumanDispositionBlocksAgent) {
		t.Fatalf("AddCommentWithCategory() error = %v, want human-disposition guard", err)
	}
	current, err := store.GetCaseDisposition(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if current == nil || current.Status != CaseDispositionDismissed {
		t.Fatalf("current disposition = %#v, want dismissed", current)
	}

	restored, err := store.RestoreCaseEvent(eventID)
	if err != nil {
		t.Fatalf("RestoreCaseEvent() error = %v", err)
	}
	if restored.Status != CaseDispositionActive || restored.Reason != "" || restored.Note != "" {
		t.Fatalf("restored disposition = %#v", restored)
	}
	tags, err = store.GetTags(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 0 {
		t.Fatalf("tags after restore = %#v, want reserved tag removed", tags)
	}
	history, err = store.GetCaseDispositionHistory(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[1].Status != CaseDispositionActive {
		t.Fatalf("history = %#v, want dismissal then restore", history)
	}
}

func TestReservedCaseDispositionTagCannotBeMutatedGenerically(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddTag("event-1", ReservedCaseDispositionTag, AnnotationCategoryHuman); !errors.Is(err, ErrReservedCaseDispositionTag) {
		t.Fatalf("AddTag() error = %v, want reserved-tag error", err)
	}
	if err := store.AddTagWithProvenance("event-1", ReservedCaseDispositionTag, AnnotationProvenance{}); !errors.Is(err, ErrReservedCaseDispositionTag) {
		t.Fatalf("AddTagWithProvenance() error = %v, want reserved-tag error", err)
	}
	// A reserved tag is deletable while no current dismissal owns it. This is
	// required for legacy analyst-created tags that predate case dispositions.
	if err := store.DeleteTag("event-1", ReservedCaseDispositionTag); err != nil {
		t.Fatalf("DeleteTag(active) error = %v", err)
	}

	if _, err := store.DismissCaseEvent("event-1", CaseDispositionReasonNotRelevant, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTag("event-1", ReservedCaseDispositionTag); !errors.Is(err, ErrReservedCaseDispositionTag) {
		t.Fatalf("DeleteTag(dismissed) error = %v, want reserved-tag error", err)
	}
	if err := store.AddTag("event-1", "analyst-tag", AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAllTagsWithCategory(AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	tags, err := store.GetTags("event-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Name != ReservedCaseDispositionTag {
		t.Fatalf("tags after clear = %#v, want only reserved tag", tags)
	}
}

func TestDismissedCaseDispositionBlocksEveryAgentMutationPath(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const eventID = "dismissed-event"
	if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonFalsePositive, "Reviewed by analyst"); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}

	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	checks := []struct {
		name string
		call func() error
	}{
		{name: "legacy tag", call: func() error { return store.AddTag(eventID, "suspicious", AnnotationCategoryAgent) }},
		{name: "attributed tag", call: func() error { return store.AddTagWithProvenance(eventID, "suspicious", provenance) }},
		{name: "legacy comment", call: func() error { return store.AddCommentWithCategory(eventID, "AI note", AnnotationCategoryAgent) }},
		{name: "attributed comment", call: func() error { return store.AddCommentWithProvenance(eventID, "AI note", provenance) }},
		{name: "legacy bookmark", call: func() error { return store.SetBookmarkWithCategory(eventID, "AI bookmark", AnnotationCategoryAgent) }},
		{name: "attributed bookmark", call: func() error { return store.SetBookmarkWithProvenance(eventID, "AI bookmark", provenance) }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.call(); !errors.Is(err, ErrHumanDispositionBlocksAgent) {
				t.Fatalf("mutation error = %v, want human-disposition guard", err)
			}
		})
	}
	bundleProvenance := validScoreShadowBundleProvenance(eventID, "seed-event", "parent-event")
	if err := store.ApplyAgentAnnotationBundle(
		eventID,
		[]string{"correlated"},
		"Verified relationship",
		false,
		"",
		bundleProvenance,
	); !errors.Is(err, ErrHumanDispositionBlocksAgent) {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v, want human-disposition guard", err)
	}

	// Human notes remain possible after dismissal.
	if err := store.AddComment(eventID, "Additional analyst context"); err != nil {
		t.Fatalf("human comment was blocked: %v", err)
	}
}

func TestLegacyReservedTagSurvivesDismissRestoreAndIsThenDeletable(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		eventID   = "legacy-event"
		legacyTag = "CASE:Not-Relevant"
	)
	// Simulate a human tag created before this value became reserved.
	if _, err := store.db.Exec(
		"INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)",
		eventID, legacyTag, AnnotationCategoryHuman,
	); err != nil {
		t.Fatal(err)
	}
	disposition, err := store.DismissCaseEvent(eventID, CaseDispositionReasonNotRelevant, "")
	if err != nil {
		t.Fatal(err)
	}
	if !disposition.PreserveTagOnRestore {
		t.Fatalf("disposition = %#v, want preserve-on-restore marker", disposition)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 1 || tags[0].Name != legacyTag {
		t.Fatalf("tags after dismiss = %#v err=%v, want exactly original mixed-case tag", tags, err)
	}
	if err := store.DeleteAllTagsWithCategory(AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 1 {
		t.Fatalf("tags while dismissed = %#v err=%v, want protected legacy tag", tags, err)
	}
	if _, err := store.RestoreCaseEvent(eventID); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 1 || tags[0].Name != legacyTag {
		t.Fatalf("tags after restore = %#v err=%v, want exact legacy tag preserved", tags, err)
	}
	// Reserved logical identity is case-insensitive, so the canonical spelling
	// can remove the legacy mixed-case row once the event is active again.
	if err := store.DeleteTag(eventID, ReservedCaseDispositionTag); err != nil {
		t.Fatal(err)
	}
	if tags, err := store.GetTags(eventID); err != nil || len(tags) != 0 {
		t.Fatalf("tags after active clear = %#v err=%v, want legacy tag deleted", tags, err)
	}
}

func TestConcurrentReservedTagDeleteAndDismissRemainConsistent(t *testing.T) {
	dir := t.TempDir()
	first, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })

	for i := 0; i < 20; i++ {
		eventID := fmt.Sprintf("race-event-%d", i)
		legacyTag := "CASE:NOT-RELEVANT"
		if _, err := first.db.Exec(
			"INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)",
			eventID, legacyTag, AnnotationCategoryHuman,
		); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var deleteErr, dismissErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			deleteErr = first.DeleteTag(eventID, ReservedCaseDispositionTag)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, dismissErr = second.DismissCaseEvent(eventID, CaseDispositionReasonNotRelevant, "")
		}()
		close(start)
		wg.Wait()
		if deleteErr != nil && !errors.Is(deleteErr, ErrReservedCaseDispositionTag) {
			t.Fatalf("iteration %d DeleteTag() error = %v", i, deleteErr)
		}
		if dismissErr != nil {
			t.Fatalf("iteration %d DismissCaseEvent() error = %v", i, dismissErr)
		}
		disposition, err := first.GetCaseDisposition(eventID)
		if err != nil {
			t.Fatal(err)
		}
		if disposition == nil || disposition.Status != CaseDispositionDismissed {
			t.Fatalf("iteration %d disposition = %#v", i, disposition)
		}
		tags, err := first.GetTags(eventID)
		if err != nil {
			t.Fatal(err)
		}
		if len(tags) != 1 || !isReservedCaseDispositionTag(tags[0].Name) {
			t.Fatalf("iteration %d tags = %#v, want exactly one reserved tag", i, tags)
		}
	}
}

func TestCaseDispositionSchemaUpgradesPreserveMarker(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "annotations.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE case_dispositions (
			event_id TEXT PRIMARY KEY,
			status TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO case_dispositions (event_id, status, reason)
		VALUES ('legacy-event', 'dismissed', 'not_relevant');
	`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore(upgrade) error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	disposition, err := store.GetCaseDisposition("legacy-event")
	if err != nil {
		t.Fatal(err)
	}
	if disposition == nil || disposition.Status != CaseDispositionDismissed || disposition.PreserveTagOnRestore {
		t.Fatalf("upgraded disposition = %#v", disposition)
	}
}

func TestImmediateTransactionsSerializeConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	first, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })

	tx, err := first.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM case_dispositions").Scan(&count); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}

	started := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		close(started)
		finished <- second.AddComment("event-2", "concurrent writer")
	}()
	<-started
	select {
	case err := <-finished:
		_ = tx.Rollback()
		t.Fatalf("concurrent writer was not serialized by an IMMEDIATE transaction: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("concurrent writer failed after lock release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent writer did not resume after lock release")
	}
}

func TestDismissCaseEventValidatesReasons(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.DismissCaseEvent("event-1", "maybe", ""); !errors.Is(err, ErrInvalidCaseDispositionReason) {
		t.Fatalf("DismissCaseEvent() error = %v, want invalid reason", err)
	}
	for _, reason := range []string{
		CaseDispositionReasonNotRelevant,
		CaseDispositionReasonIncorrectAIInterpretation,
		CaseDispositionReasonFalsePositive,
		CaseDispositionReasonBenignExpected,
		CaseDispositionReasonDuplicate,
		CaseDispositionReasonOutOfScope,
		CaseDispositionReasonOther,
	} {
		if _, err := store.DismissCaseEvent("event-"+reason, reason, ""); err != nil {
			t.Fatalf("DismissCaseEvent(%q) error = %v", reason, err)
		}
	}
}

// The note of a dismissal may have 2,000 characters after trimming blanks,
// however many bytes they take in UTF-8. The Case View's note field allows
// 2,000 UTF-16 code units, never more characters than that.
func TestDismissCaseEventNoteLimitCountsCharacters(t *testing.T) {
	store := openAnnotationsStore(t)
	for i, note := range []string{
		strings.Repeat("a", 2000),
		strings.Repeat("調", 2000),
		strings.Repeat("😀", 2000),
		" \n" + strings.Repeat("調", 2000) + "\t ",
	} {
		eventID := fmt.Sprintf("accepted-%d", i)
		dismissed, err := store.DismissCaseEvent(eventID, CaseDispositionReasonOther, note)
		if err != nil {
			t.Fatalf("DismissCaseEvent(%s, %d bytes) error = %v", eventID, len(note), err)
		}
		if dismissed.Note != strings.TrimSpace(note) {
			t.Fatalf("DismissCaseEvent(%s) stored a note of %d bytes, want %d", eventID, len(dismissed.Note), len(strings.TrimSpace(note)))
		}
	}
	for i, note := range []string{
		strings.Repeat("a", 2001),
		strings.Repeat("調", 2001),
	} {
		eventID := fmt.Sprintf("refused-%d", i)
		if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonOther, note); !errors.Is(err, ErrInvalidCaseDispositionNote) {
			t.Fatalf("DismissCaseEvent(%s, %d characters) error = %v, want the note limit", eventID, utf8.RuneCountInString(note), err)
		}
		if disposition, err := store.GetCaseDisposition(eventID); err != nil || disposition != nil {
			t.Fatalf("GetCaseDisposition(%s) = %+v, %v; want nothing stored", eventID, disposition, err)
		}
	}
}

// Restoring an event without a current decision writes nothing: no history
// row, no comment. An event that never had one answers as active, and one
// whose decision was withdrawn answers its withdrawn row unchanged.
func TestRestoreCaseEventWithoutADecisionChangesNothing(t *testing.T) {
	store := openAnnotationsStore(t)
	for _, eventID := range []string{"", "  "} {
		if _, err := store.RestoreCaseEvent(eventID); err == nil {
			t.Fatalf("RestoreCaseEvent(%q) error = nil, want the missing event ID", eventID)
		}
		if _, err := store.DismissCaseEvent(eventID, CaseDispositionReasonDuplicate, ""); err == nil {
			t.Fatalf("DismissCaseEvent(%q) error = nil, want the missing event ID", eventID)
		}
		if _, err := store.ConfirmCaseEvent(eventID, CaseConfirmationMalicious, ""); err == nil {
			t.Fatalf("ConfirmCaseEvent(%q) error = nil, want the missing event ID", eventID)
		}
	}

	never, err := store.RestoreCaseEvent("never-decided")
	if err != nil {
		t.Fatal(err)
	}
	if never.EventID != "never-decided" || never.Status != CaseDispositionActive || never.Category != AnnotationCategoryHuman {
		t.Fatalf("RestoreCaseEvent(never decided) = %+v, want an active human disposition", never)
	}
	if stored, err := store.GetCaseDisposition("never-decided"); err != nil || stored != nil {
		t.Fatalf("GetCaseDisposition(never decided) = %+v, %v; want nothing stored", stored, err)
	}

	if _, err := store.ConfirmCaseEvent("withdrawn", CaseConfirmationSuspicious, ""); err != nil {
		t.Fatal(err)
	}
	withdrawn, err := store.RestoreCaseEvent("withdrawn")
	if err != nil {
		t.Fatal(err)
	}
	again, err := store.RestoreCaseEvent("withdrawn")
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != CaseDispositionActive || !again.UpdatedAt.Equal(withdrawn.UpdatedAt) {
		t.Fatalf("second restore = %+v, want the withdrawn row %+v unchanged", again, withdrawn)
	}
	for eventID, want := range map[string]int{"never-decided": 0, "withdrawn": 2} {
		history, err := store.GetCaseDispositionHistory(eventID)
		if err != nil || len(history) != want {
			t.Fatalf("history of %s = %+v, %v; want %d rows", eventID, history, err, want)
		}
		comments, err := store.GetComments(eventID)
		if err != nil || len(comments) != want {
			t.Fatalf("comments of %s = %+v, %v; want %d", eventID, comments, err, want)
		}
	}
}
