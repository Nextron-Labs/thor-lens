package storage

import "testing"

func TestAddExclusionFilterReturnsExistingIDForDuplicatePattern(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	alpha, created, err := store.AddExclusionFilter("alpha", "entity")
	if err != nil || !created {
		t.Fatalf("AddExclusionFilter(alpha) created = %v, error = %v; want a new filter", created, err)
	}
	beta, created, err := store.AddExclusionFilter("beta", "path")
	if err != nil || !created {
		t.Fatalf("AddExclusionFilter(beta) created = %v, error = %v; want a new filter", created, err)
	}
	if alpha == beta {
		t.Fatalf("alpha and beta share ID %d", alpha)
	}

	// The web UI undoes an add by removing the returned ID, so a duplicate must
	// report the saved filter's ID and that it created nothing. The ignored
	// insert reports nothing of its own; the connection's last insert rowid is
	// another filter's ID here and an unrelated table's row ID after the
	// comments below.
	duplicate, created, err := store.AddExclusionFilter("alpha", "entity")
	if err != nil {
		t.Fatalf("AddExclusionFilter(alpha again) error = %v", err)
	}
	if duplicate != alpha || created {
		t.Fatalf("duplicate alpha returned ID %d, created %v; want the existing ID %d (beta is %d) and created false", duplicate, created, alpha, beta)
	}
	for _, comment := range []string{"one", "two", "three"} {
		if err := store.AddComment("event-1", comment); err != nil {
			t.Fatalf("AddComment(%s) error = %v", comment, err)
		}
	}
	duplicate, created, err = store.AddExclusionFilter("beta", "path")
	if err != nil {
		t.Fatalf("AddExclusionFilter(beta again) error = %v", err)
	}
	if duplicate != beta || created {
		t.Fatalf("duplicate beta returned ID %d, created %v; want the existing ID %d and created false", duplicate, created, beta)
	}

	filters, err := store.GetExclusionFilters()
	if err != nil {
		t.Fatalf("GetExclusionFilters() error = %v", err)
	}
	ids := make(map[string]int64, len(filters))
	for _, filter := range filters {
		ids[filter.Pattern] = filter.ID
	}
	if len(filters) != 2 || ids["alpha"] != alpha || ids["beta"] != beta {
		t.Fatalf("filters = %#v, want alpha=%d and beta=%d only", filters, alpha, beta)
	}
}
