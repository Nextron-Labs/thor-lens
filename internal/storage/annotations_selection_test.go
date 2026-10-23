package storage

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// selectionEvents returns the event IDs of a selection sorted, because
// GetSelectionEvents promises no order.
func selectionEvents(t *testing.T, store *AnnotationsStore, selectionID int64) []string {
	t.Helper()
	eventIDs, err := store.GetSelectionEvents(selectionID)
	if err != nil {
		t.Fatalf("GetSelectionEvents(%d) error = %v", selectionID, err)
	}
	slices.Sort(eventIDs)
	return eventIDs
}

func selectionNames(t *testing.T, store *AnnotationsStore) map[int64]string {
	t.Helper()
	selections, err := store.ListSelections()
	if err != nil {
		t.Fatalf("ListSelections() error = %v", err)
	}
	names := make(map[int64]string, len(selections))
	for _, selection := range selections {
		names[selection.ID] = selection.Name
	}
	return names
}

func TestSelectionLifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if selections, err := store.ListSelections(); err != nil || len(selections) != 0 {
		t.Fatalf("ListSelections() on a new case = %#v, err = %v; want none", selections, err)
	}
	if exists, err := store.SelectionExists(1); err != nil || exists {
		t.Fatalf("SelectionExists(1) on a new case = %v, err = %v; want false", exists, err)
	}

	before := time.Now().UTC().Add(-time.Minute)
	triage, err := store.CreateSelection("triage")
	if err != nil {
		t.Fatalf("CreateSelection(triage) error = %v", err)
	}
	lateral, err := store.CreateSelection("lateral movement")
	if err != nil {
		t.Fatalf("CreateSelection(lateral movement) error = %v", err)
	}
	if triage <= 0 || lateral <= triage {
		t.Fatalf("selection IDs = %d, %d; want positive and increasing", triage, lateral)
	}
	for _, id := range []int64{triage, lateral} {
		if exists, err := store.SelectionExists(id); err != nil || !exists {
			t.Fatalf("SelectionExists(%d) = %v, err = %v; want true", id, exists, err)
		}
	}
	for _, id := range []int64{0, -1, lateral + 1} {
		if exists, err := store.SelectionExists(id); err != nil || exists {
			t.Fatalf("SelectionExists(%d) = %v, err = %v; want false", id, exists, err)
		}
	}
	selections, err := store.ListSelections()
	if err != nil {
		t.Fatalf("ListSelections() error = %v", err)
	}
	if len(selections) != 2 {
		t.Fatalf("ListSelections() = %#v, want both selections", selections)
	}
	for _, selection := range selections {
		if selection.CreatedAt.Before(before) || selection.CreatedAt.Location() != time.UTC {
			t.Fatalf("selection %q created at %v, want a current UTC time", selection.Name, selection.CreatedAt)
		}
	}
	if got, want := selectionNames(t, store), map[int64]string{triage: "triage", lateral: "lateral movement"}; !maps.Equal(got, want) {
		t.Fatalf("selections = %v, want %v", got, want)
	}
	if got := selectionEvents(t, store, triage); len(got) != 0 {
		t.Fatalf("events of a new selection = %q, want none", got)
	}

	// Adding is idempotent, and selections share events independently.
	for _, add := range []struct {
		selectionID int64
		eventID     string
	}{
		{triage, "event-2"},
		{triage, "event-1"},
		{triage, "event-1"},
		{lateral, "event-1"},
	} {
		mustAnnotate(t, "AddToSelection", store.AddToSelection(add.selectionID, add.eventID))
	}
	if got, want := selectionEvents(t, store, triage), []string{"event-1", "event-2"}; !slices.Equal(got, want) {
		t.Fatalf("triage events = %q, want %q", got, want)
	}
	if got, want := selectionEvents(t, store, lateral), []string{"event-1"}; !slices.Equal(got, want) {
		t.Fatalf("lateral movement events = %q, want %q", got, want)
	}
	if got := selectionEvents(t, store, lateral+1); len(got) != 0 {
		t.Fatalf("events of a missing selection = %q, want none", got)
	}

	// Removing affects one selection only and ignores absent events and
	// selections.
	mustAnnotate(t, "RemoveFromSelection(triage, event-1)", store.RemoveFromSelection(triage, "event-1"))
	mustAnnotate(t, "RemoveFromSelection(triage, event-1) again", store.RemoveFromSelection(triage, "event-1"))
	mustAnnotate(t, "RemoveFromSelection(missing selection)", store.RemoveFromSelection(lateral+1, "event-2"))
	if got, want := selectionEvents(t, store, triage), []string{"event-2"}; !slices.Equal(got, want) {
		t.Fatalf("triage events after removal = %q, want %q", got, want)
	}
	if got, want := selectionEvents(t, store, lateral), []string{"event-1"}; !slices.Equal(got, want) {
		t.Fatalf("lateral movement events after removal from triage = %q, want %q", got, want)
	}

	// Emptying a selection keeps it.
	mustAnnotate(t, "RemoveFromSelection(lateral, event-1)", store.RemoveFromSelection(lateral, "event-1"))
	if got := selectionEvents(t, store, lateral); len(got) != 0 {
		t.Fatalf("lateral movement events after removing the last = %q, want none", got)
	}
	if exists, err := store.SelectionExists(lateral); err != nil || !exists {
		t.Fatalf("SelectionExists(emptied selection) = %v, err = %v; want true", exists, err)
	}

	store = reopenAnnotationsStore(t, store, dir)
	if got, want := selectionNames(t, store), map[int64]string{triage: "triage", lateral: "lateral movement"}; !maps.Equal(got, want) {
		t.Fatalf("selections after reopen = %v, want %v", got, want)
	}
	if got, want := selectionEvents(t, store, triage), []string{"event-2"}; !slices.Equal(got, want) {
		t.Fatalf("triage events after reopen = %q, want %q", got, want)
	}
}

func TestCreateSelectionRejectsDuplicateName(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	triage, err := store.CreateSelection("triage")
	if err != nil {
		t.Fatalf("CreateSelection(triage) error = %v", err)
	}
	mustAnnotate(t, "AddToSelection", store.AddToSelection(triage, "event-1"))

	id, err := store.CreateSelection("triage")
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintUnique {
		t.Fatalf("CreateSelection(triage) again = %d, error %v; want a unique constraint error", id, err)
	}
	if id != 0 {
		t.Fatalf("CreateSelection(triage) again returned ID %d with its error, want 0", id)
	}
	if got, want := selectionNames(t, store), map[int64]string{triage: "triage"}; !maps.Equal(got, want) {
		t.Fatalf("selections after the duplicate = %v, want %v", got, want)
	}
	if got, want := selectionEvents(t, store, triage), []string{"event-1"}; !slices.Equal(got, want) {
		t.Fatalf("events of the first selection = %q, want %q", got, want)
	}

	// Names are compared exactly. The HTTP route trims names before it creates
	// a selection; the storage layer does not.
	for _, name := range []string{"Triage", "triage "} {
		if _, err := store.CreateSelection(name); err != nil {
			t.Fatalf("CreateSelection(%q) error = %v, want a distinct selection", name, err)
		}
	}
	if got := selectionNames(t, store); len(got) != 3 {
		t.Fatalf("selections = %v, want triage, Triage and %q", got, "triage ")
	}
}

func TestListSelectionsNewestFirst(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Creation times have one-second resolution, so set distinct ones.
	createdAt := map[string]string{
		"middle": "2026-03-02 08:00:00",
		"newest": "2026-03-03 08:00:00",
		"oldest": "2026-03-01 08:00:00",
	}
	for _, name := range []string{"middle", "newest", "oldest"} {
		id, err := store.CreateSelection(name)
		if err != nil {
			t.Fatalf("CreateSelection(%s) error = %v", name, err)
		}
		if _, err := store.db.Exec("UPDATE selections SET created_at = ? WHERE id = ?", createdAt[name], id); err != nil {
			t.Fatalf("set creation time of %s: %v", name, err)
		}
	}

	selections, err := store.ListSelections()
	if err != nil {
		t.Fatalf("ListSelections() error = %v", err)
	}
	var names []string
	for _, selection := range selections {
		names = append(names, selection.Name)
		want, err := time.ParseInLocation("2006-01-02 15:04:05", createdAt[selection.Name], time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		if !selection.CreatedAt.Equal(want) {
			t.Fatalf("selection %s created at %v, want %v", selection.Name, selection.CreatedAt, want)
		}
	}
	if want := []string{"newest", "middle", "oldest"}; !slices.Equal(names, want) {
		t.Fatalf("ListSelections() order = %q, want %q", names, want)
	}
}
