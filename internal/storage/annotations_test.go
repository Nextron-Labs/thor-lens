package storage

import "testing"

func TestGetEventAnnotationsBatch(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddTag("event-1", "suspicious", "agent"); err != nil {
		t.Fatalf("AddTag() error = %v", err)
	}
	if err := store.AddComment("event-1", "comment"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := store.SetBookmark("event-2", "review"); err != nil {
		t.Fatalf("SetBookmark() error = %v", err)
	}

	annotations, err := store.GetEventAnnotationsBatch([]string{"event-1", "event-2", "event-1"})
	if err != nil {
		t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
	}
	if len(annotations) != 2 {
		t.Fatalf("annotation count = %d, want 2", len(annotations))
	}
	if len(annotations["event-1"].Tags) != 1 || annotations["event-1"].CommentCount != 1 {
		t.Fatalf("event-1 annotations = %#v", annotations["event-1"])
	}
	if !annotations["event-2"].Bookmarked {
		t.Fatalf("event-2 annotations = %#v, want bookmarked", annotations["event-2"])
	}
}

func TestSelectionForeignKeysAreEnforced(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddToSelection(999, "event-1"); err == nil {
		t.Fatal("AddToSelection() accepted a missing selection")
	}
}
