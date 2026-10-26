package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// removeAttempts opens a receiver with one complete scan and failed attempts
// of the same host, and removes the attempts as one seal cleanup does.
func removeAttempts(t *testing.T, cfg Config, attempts int) (*Receiver, []ScanRemoval) {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, record := range completeScan("HOST-A", "kept") {
		receiver.processFrame([]byte(record))
	}
	previews := make([]ScanRemoval, 0, attempts)
	for attempt := range attempts {
		scanID := fmt.Sprintf("failed-%d", attempt)
		receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", scanID, "started", `{}`)))
		preview, err := receiver.PreviewScanRemoval(scanRefByID(t, receiver.Snapshot(), scanID))
		if err != nil {
			t.Fatalf("PreviewScanRemoval %s: %v", scanID, err)
		}
		previews = append(previews, preview)
	}
	removed, err := receiver.RemoveScansIfUnchanged(previews)
	if err != nil {
		t.Fatalf("RemoveScansIfUnchanged: %v", err)
	}
	return receiver, removed
}

func removedScanRefs(removed []ScanRemoval) []string {
	refs := make([]string, 0, len(removed))
	for _, removal := range removed {
		refs = append(refs, removal.ScanRef)
	}
	return refs
}

// discardedTombstones counts the tombstones of the manifest on disk, and those
// of them that record their spool discarded.
func discardedTombstones(t *testing.T, receiver *Receiver) (tombstones, discarded int) {
	t.Helper()
	for _, tombstone := range readManifest(t, receiver.sessionDir).RemovedScans {
		tombstones++
		if tombstone.SourceDiscarded {
			discarded++
		}
	}
	return tombstones, discarded
}

// A batch discard deletes the spools, syncs their directory and then writes
// the manifest. A crash at any of these steps leaves tombstones that are not
// marked discarded, with any number of their spools gone, or the finished
// discard. The restarted receiver opens, keeps every removed scan out, can
// discard the spools again, and seals.
func TestDiscardRemovedScanSourcesRecoversFromACrashAtEveryStep(t *testing.T) {
	const attempts = 3
	for gone := 0; gone <= attempts+1; gone++ {
		name := fmt.Sprintf("%d-spools-deleted", gone)
		if gone > attempts {
			name = "manifest-written"
		}
		t.Run(name, func(t *testing.T) {
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "discard-crash", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
			receiver, removed := removeAttempts(t, cfg, attempts)
			if gone > attempts {
				if err := receiver.DiscardRemovedScanSources(removedScanRefs(removed)); err != nil {
					t.Fatalf("DiscardRemovedScanSources: %v", err)
				}
			} else {
				for _, removal := range removed[:gone] {
					if err := os.Remove(removal.Source.Path); err != nil {
						t.Fatal(err)
					}
				}
			}
			crash(t, receiver)

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after the crash: %v", err)
			}
			defer recovered.Close()
			for _, removal := range removed {
				recovered.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", removal.ScanID, "reconnect", `{}`)))
			}
			snapshot := recovered.Snapshot()
			if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthHealthy || snapshot.Records != 5 ||
				len(snapshot.Scans) != 1 || snapshot.Scans[0].ScanID != "kept" {
				t.Fatalf("after the restart: lifecycle=%s health=%s records=%d scans=%d, want open, healthy and the kept scan's 5 records",
					snapshot.Lifecycle, snapshot.Health, snapshot.Records, len(snapshot.Scans))
			}
			if err := recovered.DiscardRemovedScanSources(removedScanRefs(removed)); err != nil {
				t.Fatalf("DiscardRemovedScanSources after the restart: %v", err)
			}
			for _, removal := range removed {
				if _, err := os.Lstat(removal.Source.Path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("spool of %s after the discard: stat error = %v, want it gone", removal.ScanID, err)
				}
			}
			if tombstones, discarded := discardedTombstones(t, recovered); tombstones != attempts || discarded != attempts {
				t.Fatalf("manifest after the discard: %d tombstones, %d discarded; want %d of each", tombstones, discarded, attempts)
			}
			if err := recovered.Finalize(context.Background(), false); err != nil {
				t.Fatalf("Finalize after the discard: %v", err)
			}
		})
	}
}

// A spool that does not match its tombstone is kept and named in the error;
// the other spools are discarded and marked in the one manifest write.
func TestDiscardRemovedScanSourcesKeepsASpoolThatDoesNotMatchItsTombstone(t *testing.T) {
	receiver, removed := removeAttempts(t, Config{CasesDir: t.TempDir(), CaseName: "discard-mismatch", ListenAddress: "127.0.0.1:0"}, 3)
	defer receiver.Close()
	changed := removed[1]
	spool, err := os.OpenFile(changed.Source.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spool.WriteString("{}\n"); err != nil {
		t.Fatal(err)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}

	err = receiver.DiscardRemovedScanSources(append(removedScanRefs(removed), "scan-unknown"))
	if err == nil || !strings.Contains(err.Error(), changed.ScanRef) || !strings.Contains(err.Error(), "does not match tombstone") ||
		!errors.Is(err, ErrScanNotFound) {
		t.Fatalf("DiscardRemovedScanSources = %v, want the changed spool and the unknown scan named", err)
	}
	for _, removal := range removed {
		_, statErr := os.Lstat(removal.Source.Path)
		if kept := removal.ScanRef == changed.ScanRef; kept != (statErr == nil) {
			t.Fatalf("spool of %s: stat error = %v, want it kept: %v", removal.ScanID, statErr, kept)
		}
	}
	if tombstones, discarded := discardedTombstones(t, receiver); tombstones != 3 || discarded != 2 {
		t.Fatalf("manifest after the discard: %d tombstones, %d discarded; want 3 and 2", tombstones, discarded)
	}
}
