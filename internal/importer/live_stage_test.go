package importer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// liveBatchStages lists the batch stages in the case's .live directory.
func liveBatchStages(t *testing.T, caseDir string) []string {
	t.Helper()
	stages, err := filepath.Glob(filepath.Join(caseDir, ".live", liveBatchStagePrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return stages
}

func liveBatchIDs(t *testing.T, caseDir string) []string {
	t.Helper()
	batches, err := storage.ListLiveBatches(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(batches))
	for _, batch := range batches {
		ids = append(ids, batch.ID)
	}
	return ids
}

// A batch staged before a scan removal is not published after it: Commit
// refuses the stage, discards it and leaves the rebuilt case as it is.
func TestLiveStageIsRefusedAfterTheCaseMovedOn(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-stage")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedPath, liveUntimedAssessment)
	sessionID := "session-stage"
	live, err := OpenLive(LiveConfig{CaseName: "live-stage", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))); err != nil {
		t.Fatal(err)
	}

	appendLiveLines(t, keptPath, liveMessage)
	stage, err := live.Stage(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 2), liveRebuildSource(t, removedPath, 1)))
	if err != nil || !stage.Publishes() || len(liveBatchStages(t, caseDir)) != 1 {
		t.Fatalf("Stage() = %v, publishes %v, stages %v", err, stage.Publishes(), liveBatchStages(t, caseDir))
	}
	if _, err := live.Rebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1))); err != nil {
		t.Fatal(err)
	}
	rebuilt := liveBatchIDs(t, caseDir)

	if _, err := stage.Commit(); !errors.Is(err, ErrLiveStageStale) {
		t.Fatalf("Commit() after the rebuild = %v, want ErrLiveStageStale", err)
	}
	if stages := liveBatchStages(t, caseDir); len(stages) != 0 {
		t.Fatalf("the refused stage left %v", stages)
	}
	if ids := liveBatchIDs(t, caseDir); len(ids) != len(rebuilt) || ids[0] != rebuilt[0] {
		t.Fatalf("batches after the refused commit = %v, want the rebuilt %v", ids, rebuilt)
	}
	if snapshot := live.Snapshot(); live.Failed() || len(snapshot.Sources) != 1 || snapshot.Sources[0].Name != filepath.Base(keptPath) {
		t.Fatalf("live case after the refused commit: failed %v, snapshot %#v", live.Failed(), snapshot)
	}
	if _, err := OpenLive(LiveConfig{CaseName: "live-stage", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}); err != nil {
		t.Fatalf("reopen after the refused commit: %v", err)
	}
}

// A discarded stage leaves nothing, and a stage that a stopped process left
// is removed when the case is opened again; neither is ever published.
func TestLiveStageDiscardAndInterruptedStageLeaveNoBatch(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-stage")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	sessionID := "session-stage"
	config := LiveConfig{CaseName: "live-stage", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveTestCheckpoint(t, sessionID, spool, 1, false, "open")); err != nil {
		t.Fatal(err)
	}
	published := liveBatchIDs(t, caseDir)

	appendLiveLines(t, spool, liveTimedAssessment)
	next := liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	stage, err := live.Stage(context.Background(), next)
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Discard(); err != nil {
		t.Fatal(err)
	}
	if stages := liveBatchStages(t, caseDir); len(stages) != 0 {
		t.Fatalf("Discard() left %v", stages)
	}
	if ids := liveBatchIDs(t, caseDir); len(ids) != len(published) {
		t.Fatalf("a discarded stage changed the batches to %v", ids)
	}

	// A process that stops between Stage and Commit leaves its stage.
	if _, err := live.Stage(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if stages := liveBatchStages(t, caseDir); len(stages) != 1 {
		t.Fatalf("stages before the restart = %v, want one", stages)
	}
	reopened, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	if stages := liveBatchStages(t, caseDir); len(stages) != 0 {
		t.Fatalf("reopening the case left the interrupted stage %v", stages)
	}
	if snapshot := reopened.Snapshot(); snapshot.Revision != 1 || snapshot.Result.SourceRecords != 1 {
		t.Fatalf("reopened case = %#v, want the one published batch", snapshot)
	}
	if snapshot, err := reopened.Apply(context.Background(), next); err != nil || snapshot.Revision != 2 || snapshot.Result.SourceRecords != 2 {
		t.Fatalf("Apply() after the restart = %#v, %v", snapshot, err)
	}
	if _, err := os.Stat(filepath.Join(caseDir, ".live", "state.json")); err != nil {
		t.Fatal(err)
	}
}
