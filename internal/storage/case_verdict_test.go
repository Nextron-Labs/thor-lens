package storage

import (
	"errors"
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
