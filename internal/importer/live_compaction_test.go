package importer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// openTrickledLiveCase projects three records as three batches, the way a
// slow sender leaves a live case, and returns the case and its checkpoint.
func openTrickledLiveCase(t *testing.T) (LiveConfig, *LiveCase, LiveCheckpoint) {
	t.Helper()
	root := t.TempDir()
	spool := filepath.Join(root, "host.jsonl")
	config := LiveConfig{
		CaseName: "live-compaction", CaseDir: filepath.Join(root, "live-compaction"),
		SessionID: "session-compaction", LogTimezone: "UTC",
	}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint LiveCheckpoint
	for index, line := range []string{liveUntimedAssessment, liveTimedAssessment, liveMessage} {
		if index == 0 {
			writeLiveLines(t, spool, line)
		} else {
			appendLiveLines(t, spool, line)
		}
		checkpoint = liveRebuildCheckpoint(t, config.SessionID, "open", liveRebuildSource(t, spool, int64(index+1)))
		if _, err := live.Apply(context.Background(), checkpoint); err != nil {
			t.Fatal(err)
		}
	}
	if snapshot := live.Snapshot(); snapshot.Revision != 3 {
		t.Fatalf("trickled case revision = %d, want 3 batches", snapshot.Revision)
	}
	return config, live, checkpoint
}

// A compaction whose swap a stopped process interrupted is finished by the
// next open: the case holds the compacted batch, with the same accounting.
func TestLiveCompactionInterruptedSwapIsRecovered(t *testing.T) {
	for _, point := range []string{"old-moved", "replacement-moved"} {
		t.Run(point, func(t *testing.T) {
			config, live, checkpoint := openTrickledLiveCase(t)
			before := live.Snapshot()
			compaction, err := live.StageCompaction(context.Background(), checkpoint)
			if err != nil || compaction == nil {
				t.Fatalf("StageCompaction() = %v, %v", compaction, err)
			}
			// The swap of Commit, stopped after its first or second rename.
			stageRoot, backupDir, journalPath := liveRebuildPaths(config.CaseDir)
			if err := writeAtomicJSON(journalPath, compaction.journal, 0o600); err != nil {
				t.Fatal(err)
			}
			currentBatches := filepath.Join(config.CaseDir, "events", "batches")
			if err := os.Rename(currentBatches, backupDir); err != nil {
				t.Fatal(err)
			}
			if point == "replacement-moved" {
				if err := os.Rename(filepath.Join(stageRoot, "events", "batches"), currentBatches); err != nil {
					t.Fatal(err)
				}
			}

			recovered, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(recovery) error = %v", err)
			}
			after := recovered.Snapshot()
			if after.Revision != 1 || after.Lifecycle != "open" || !reflect.DeepEqual(after.Result, before.Result) ||
				!reflect.DeepEqual(after.Sources, before.Sources) {
				t.Fatalf("recovered compaction = %#v, want one batch with %#v", after, before)
			}
			for _, path := range []string{stageRoot, backupDir, journalPath} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("compaction recovery left %s: %v", path, err)
				}
			}
		})
	}
}

// A compaction is staged only for a case that has caught up with the
// checkpoint and has more batches than a compaction writes; Commit then
// leaves one batch, and Discard after it changes nothing.
func TestLiveCompactionCommitsOneBatch(t *testing.T) {
	config, live, checkpoint := openTrickledLiveCase(t)
	before := live.Snapshot()
	behind := cloneLiveCheckpoint(checkpoint)
	behind.Sources[0].CommittedBytes++
	if _, err := live.StageCompaction(context.Background(), behind); err == nil {
		t.Fatal("StageCompaction() accepted a checkpoint the case has not caught up with")
	}
	compaction, err := live.StageCompaction(context.Background(), checkpoint)
	if err != nil || compaction == nil {
		t.Fatalf("StageCompaction() = %v, %v", compaction, err)
	}
	if err := compaction.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := compaction.Discard(); err != nil {
		t.Fatal(err)
	}
	after := live.Snapshot()
	if after.Revision != 1 || !reflect.DeepEqual(after.Result, before.Result) {
		t.Fatalf("compacted case = %#v, want one batch with %#v", after, before)
	}
	if again, err := live.StageCompaction(context.Background(), checkpoint); err != nil || again != nil {
		t.Fatalf("StageCompaction() of a compacted case = %v, %v; want nothing to do", again, err)
	}
	reopened, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := reopened.Snapshot(); snapshot.Revision != 1 || !reflect.DeepEqual(snapshot.Result, before.Result) {
		t.Fatalf("reopened compacted case = %#v", snapshot)
	}
}
