package ingest

import (
	"errors"
	"os"
	"testing"
)

// A removal whose process stopped before it discarded the removed scans'
// spools leaves tombstones that are not marked discarded and their spools on
// disk. The next start discards them: nothing can bring a removed scan back,
// so its raw records must not stay behind.
func TestOpenDiscardsTheSpoolsOfRemovedScans(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "discard-at-start", ListenAddress: "127.0.0.1:0"}
	receiver, removed := removeAttempts(t, cfg, 2)
	crash(t, receiver)
	for _, removal := range removed {
		if _, err := os.Lstat(removal.Source.Path); err != nil {
			t.Fatalf("spool of %s before the restart: %v, want it kept until the removal finishes", removal.ScanID, err)
		}
	}

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer recovered.Close()
	for _, removal := range removed {
		if _, err := os.Lstat(removal.Source.Path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("spool of %s after the restart: stat error = %v, want it discarded", removal.ScanID, err)
		}
	}
	if tombstones, discarded := discardedTombstones(t, recovered); tombstones != 2 || discarded != 2 {
		t.Errorf("manifest after the restart: %d tombstones, %d discarded; want 2 of each", tombstones, discarded)
	}
	if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecycleOpen || len(snapshot.Scans) != 1 {
		t.Errorf("after the restart: lifecycle=%s scans=%d, want open with the kept scan", snapshot.Lifecycle, len(snapshot.Scans))
	}
}
