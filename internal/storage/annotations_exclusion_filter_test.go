package storage

import "testing"

func TestAddExclusionFilterReturnsExistingIDForDuplicatePattern(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	alpha, err := store.AddExclusionFilter("alpha", "entity")
	if err != nil {
		t.Fatalf("AddExclusionFilter(alpha) error = %v", err)
	}
	beta, err := store.AddExclusionFilter("beta", "path")
	if err != nil {
		t.Fatalf("AddExclusionFilter(beta) error = %v", err)
	}
	if alpha == beta {
		t.Fatalf("alpha and beta share ID %d", alpha)
	}

	// The web UI undoes an add by removing the returned ID, so a duplicate must
	// report the saved filter's ID. The ignored insert reports nothing of its own;
	// the connection's last insert rowid is another filter's ID here and an
	// unrelated table's row ID after the comments below.
	duplicate, err := store.AddExclusionFilter("alpha", "entity")
	if err != nil {
		t.Fatalf("AddExclusionFilter(alpha again) error = %v", err)
	}
	if duplicate != alpha {
		t.Fatalf("duplicate alpha returned ID %d, want the existing ID %d (beta is %d)", duplicate, alpha, beta)
	}
	for _, comment := range []string{"one", "two", "three"} {
		if err := store.AddComment("event-1", comment); err != nil {
			t.Fatalf("AddComment(%s) error = %v", comment, err)
		}
	}
	duplicate, err = store.AddExclusionFilter("beta", "path")
	if err != nil {
		t.Fatalf("AddExclusionFilter(beta again) error = %v", err)
	}
	if duplicate != beta {
		t.Fatalf("duplicate beta returned ID %d, want the existing ID %d", duplicate, beta)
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
