package storage

import "testing"

// Every connection of the annotations store syncs the write-ahead log at each
// commit (synchronous=FULL), so that an annotation the analyst saw saved
// survives a crash of the operating system or a power loss. go-sqlite3 builds
// SQLite with NORMAL for WAL databases, which syncs only at checkpoints.
func TestAnnotationsStoreSyncsEveryCommit(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	defer store.Close()
	// Hold two connections at once, so that the pool opens a second one.
	first, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	var inTransaction, outside int
	if err := first.QueryRow("PRAGMA synchronous").Scan(&inTransaction); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow("PRAGMA synchronous").Scan(&outside); err != nil {
		t.Fatal(err)
	}
	if inTransaction != 2 || outside != 2 {
		t.Fatalf("PRAGMA synchronous = %d and %d on two connections, want 2 (FULL) on both", inTransaction, outside)
	}
}
