package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// openWithRemovedScan opens a receiver that holds scan-b and has just removed
// scan-a, as a removal does before it rebuilds the live case. It returns the
// preview that the removal checked and the removal itself.
func openWithRemovedScan(t *testing.T, cfg Config) (*Receiver, ScanRemoval, ScanRemoval) {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR assessment", "Warning", "Files", "HOST-A", "scan-a", "finding", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
	preview, err := receiver.PreviewScanRemoval(scanRefByID(t, receiver.Snapshot(), "scan-a"))
	if err != nil {
		t.Fatalf("PreviewScanRemoval: %v", err)
	}
	removed, err := receiver.RemoveScansIfUnchanged([]ScanRemoval{preview})
	if err != nil {
		t.Fatalf("RemoveScansIfUnchanged: %v", err)
	}
	return receiver, preview, removed[0]
}

// requireScanARemoved checks that scan-a is gone from the receiver and its
// committed checkpoint and that scan-b remains.
func requireScanARemoved(t *testing.T, stage string, receiver *Receiver) {
	t.Helper()
	snapshot := receiver.Snapshot()
	if snapshot.Records != 1 || scanByID(snapshot, "scan-a") != nil || scanByID(snapshot, "scan-b") == nil {
		t.Fatalf("%s: records=%d scans=%#v, want scan-b alone", stage, snapshot.Records, snapshot.Scans)
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil || len(checkpoint.Sources) != 1 || checkpoint.Sources[0].ScanID != "scan-b" {
		t.Fatalf("%s: committed checkpoint = %#v, %v; want the source of scan-b alone", stage, checkpoint.Sources, err)
	}
}

// RestoreScans rolls a removal back when the live case could not be rebuilt
// without the removed scan. It puts back exactly what RemoveScansIfUnchanged
// took out or nothing: when the retained spool no longer matches the removal,
// or what it is given is not a removal it can undo, it refuses with
// ErrScanRemovalConflict. The scan then stays removed, also after a restart.
func TestRestoreScansRefusesARollbackItCannotMakeExact(t *testing.T) {
	for _, test := range []struct {
		name string
		// change alters what the removal left behind and returns what to
		// restore.
		change func(t *testing.T, receiver *Receiver, preview, removed ScanRemoval) []ScanRemoval
	}{
		{
			name: "spool grew",
			change: func(t *testing.T, _ *Receiver, _, removed ScanRemoval) []ScanRemoval {
				appendToSpool(t, removed.Source.Path, v3Record("THOR message", "Info", "Files", "HOST-A", "scan-a", "late", `{}`)+"\n")
				return []ScanRemoval{removed}
			},
		},
		{
			name: "spool truncated",
			change: func(t *testing.T, _ *Receiver, _, removed ScanRemoval) []ScanRemoval {
				if err := os.Truncate(removed.Source.Path, removed.Source.Bytes-1); err != nil {
					t.Fatal(err)
				}
				return []ScanRemoval{removed}
			},
		},
		{
			name: "spool missing",
			change: func(t *testing.T, _ *Receiver, _, removed ScanRemoval) []ScanRemoval {
				if err := os.Remove(removed.Source.Path); err != nil {
					t.Fatal(err)
				}
				return []ScanRemoval{removed}
			},
		},
		{
			name: "spool replaced by a link",
			change: func(t *testing.T, _ *Receiver, _, removed ScanRemoval) []ScanRemoval {
				if runtime.GOOS == "windows" {
					t.Skip("symlinks need a privilege on Windows")
				}
				// The link's target has the spool's contents and size.
				target := filepath.Join(t.TempDir(), "spool")
				if err := os.Rename(removed.Source.Path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, removed.Source.Path); err != nil {
					t.Fatal(err)
				}
				return []ScanRemoval{removed}
			},
		},
		{
			name: "spool discarded",
			change: func(t *testing.T, receiver *Receiver, _, removed ScanRemoval) []ScanRemoval {
				if err := receiver.DiscardRemovedScanSources([]string{removed.ScanRef}); err != nil {
					t.Fatal(err)
				}
				return []ScanRemoval{removed}
			},
		},
		{
			name: "named twice",
			change: func(_ *testing.T, _ *Receiver, _, removed ScanRemoval) []ScanRemoval {
				return []ScanRemoval{removed, removed}
			},
		},
		{
			// A preview carries no record of what the removal took out.
			name: "only previewed",
			change: func(_ *testing.T, _ *Receiver, preview, _ ScanRemoval) []ScanRemoval {
				return []ScanRemoval{preview}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "restore-refused", ListenAddress: "127.0.0.1:0"}
			receiver, preview, removed := openWithRemovedScan(t, cfg)
			defer receiver.Close()
			restore := test.change(t, receiver, preview, removed)
			if err := receiver.RestoreScans(restore); !errors.Is(err, ErrScanRemovalConflict) {
				t.Fatalf("RestoreScans = %v, want ErrScanRemovalConflict", err)
			}
			requireScanARemoved(t, "after the refused rollback", receiver)
			if err := receiver.Close(); err != nil {
				t.Fatal(err)
			}

			reopened, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer reopened.Close()
			requireScanARemoved(t, "after a restart", reopened)
			if snapshot := reopened.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthHealthy {
				t.Fatalf("after a restart: lifecycle=%s health=%s, want %s and %s",
					snapshot.Lifecycle, snapshot.Health, LifecycleOpen, HealthHealthy)
			}
		})
	}
}

// A rollback that the receiver can no longer write changes nothing: once the
// receiver is closed, and when the checkpoint before the rollback fails. The
// failed checkpoint stops receipt, as any failed checkpoint does. Either way
// the removal stays durable, and the next Open finds the scan removed and
// discards its retained spool.
func TestRestoreScansThatCannotBeWrittenLeavesTheScanRemoved(t *testing.T) {
	for _, test := range []struct {
		name string
		// fail makes the rollback fail and returns what clears the fault.
		fail  func(t *testing.T, receiver *Receiver) (clear func())
		check func(t *testing.T, err error, receiver *Receiver)
	}{
		{
			name: "receiver closed",
			fail: func(t *testing.T, receiver *Receiver) func() {
				if err := receiver.Close(); err != nil {
					t.Fatal(err)
				}
				return func() {}
			},
			check: func(t *testing.T, err error, _ *Receiver) {
				if !errors.Is(err, ErrClosed) {
					t.Fatalf("RestoreScans after Close = %v, want ErrClosed", err)
				}
			},
		},
		{
			name: "checkpoint fails",
			fail: func(t *testing.T, receiver *Receiver) func() {
				return makeReadOnly(t, receiver.sessionDir)
			},
			check: func(t *testing.T, err error, receiver *Receiver) {
				if err == nil || !strings.Contains(err.Error(), "checkpoint receiver before restoring scan cleanup") {
					t.Fatalf("RestoreScans with a failing checkpoint = %v", err)
				}
				if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecycleReceiveFailed ||
					scanByID(snapshot, "scan-a") != nil {
					t.Fatalf("after the failed rollback: lifecycle=%s scans=%#v, want %s without scan-a",
						snapshot.Lifecycle, snapshot.Scans, LifecycleReceiveFailed)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "restore-unwritable", ListenAddress: "127.0.0.1:0"}
			receiver, _, removed := openWithRemovedScan(t, cfg)
			defer receiver.Close()
			clear := test.fail(t, receiver)
			test.check(t, receiver.RestoreScans([]ScanRemoval{removed}), receiver)
			clear()
			if err := receiver.Close(); err != nil {
				t.Fatal(err)
			}

			reopened, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer reopened.Close()
			requireScanARemoved(t, "after a restart", reopened)
			if _, err := os.Stat(removed.Source.Path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("retained spool of the removed scan after a restart: stat error = %v, want it discarded", err)
			}
		})
	}
}
