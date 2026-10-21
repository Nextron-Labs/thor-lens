package importer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestLiveCaseRebuildRemovesOneSourcePreservesIDsAndAcceptsCatchUp(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-rebuild")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedPath, liveUntimedAssessment)
	sessionID := "session-rebuild"
	live, err := OpenLive(LiveConfig{
		CaseName: "live-rebuild", CaseDir: caseDir, SessionID: sessionID,
		LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))
	if snapshot, err := live.Apply(context.Background(), initial); err != nil || snapshot.Result.SourceRecords != 2 {
		t.Fatalf("Apply(initial) snapshot = %#v, error = %v", snapshot, err)
	}

	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	before, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(before.Events) != 2 {
		t.Fatalf("initial events = %#v, error = %v", before, err)
	}
	keptEventID := eventIDForSource(t, before, filepath.Base(keptPath))

	filtered := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))
	var rebuilt LiveSnapshot
	if _, err := engine.CommitQueryGeneration(func() error {
		var rebuildErr error
		rebuilt, rebuildErr = live.Rebuild(context.Background(), filtered)
		return rebuildErr
	}); err != nil {
		t.Fatalf("Rebuild() error = %v", err)
	}
	if !rebuilt.Materialized || !rebuilt.CaughtUp || rebuilt.Result.SourceRecords != 1 || len(rebuilt.Sources) != 1 ||
		rebuilt.Sources[0].Name != filepath.Base(keptPath) {
		t.Fatalf("rebuilt snapshot = %#v", rebuilt)
	}
	after, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(after.Events) != 1 || after.Events[0].SourceFile != filepath.Base(keptPath) ||
		after.Events[0].EventID != keptEventID {
		t.Fatalf("events after rebuild = %#v, error = %v", after, err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.SourceRecords != 1 || len(meta.SourceFiles) != 1 || meta.SourceFiles[0] != filepath.Base(keptPath) {
		t.Fatalf("metadata after rebuild = %#v, error = %v", meta, err)
	}

	appendLiveLines(t, keptPath, liveMessage)
	newer := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 2))
	if _, err := engine.CommitQueryGeneration(func() error {
		_, applyErr := live.Apply(context.Background(), newer)
		return applyErr
	}); err != nil {
		t.Fatalf("Apply(catch-up) error = %v", err)
	}
	catchUp, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(catchUp.Events) != 2 || eventIDForSource(t, catchUp, filepath.Base(keptPath)) == "" {
		t.Fatalf("events after catch-up = %#v, error = %v", catchUp, err)
	}
	recovered, err := OpenLive(LiveConfig{
		CaseName: "live-rebuild", CaseDir: caseDir, SessionID: sessionID,
		LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil || recovered.Snapshot().Result.SourceRecords != 2 {
		t.Fatalf("OpenLive(after rebuild) snapshot = %#v, error = %v", recovered.Snapshot(), err)
	}
}

func TestLiveCaseRebuildCanRemoveLastSourceAndProjectLaterScan(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "empty-live-rebuild")
	firstPath := filepath.Join(root, "first.jsonl")
	writeLiveLines(t, firstPath, liveUntimedAssessment)
	sessionID := "session-empty-rebuild"
	live, err := OpenLive(LiveConfig{
		CaseName: "empty-live-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveRebuildCheckpoint(
		t, sessionID, "open", liveRebuildSource(t, firstPath, 1),
	)); err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	emptyCheckpoint := liveRebuildCheckpoint(t, sessionID, "open")
	var empty LiveSnapshot
	if _, err := engine.CommitQueryGeneration(func() error {
		var rebuildErr error
		empty, rebuildErr = live.Rebuild(context.Background(), emptyCheckpoint)
		return rebuildErr
	}); err != nil {
		t.Fatalf("Rebuild(empty) error = %v", err)
	}
	if !empty.Materialized || !empty.CaughtUp || empty.Result.SourceRecords != 0 || len(empty.Sources) != 0 {
		t.Fatalf("empty rebuilt snapshot = %#v", empty)
	}
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(events.Events) != 0 || events.Total != 0 {
		t.Fatalf("empty rebuilt events = %#v, error = %v", events, err)
	}

	laterPath := filepath.Join(root, "later.jsonl")
	writeLiveLines(t, laterPath, liveTimedAssessment)
	if _, err := engine.CommitQueryGeneration(func() error {
		_, applyErr := live.Apply(context.Background(), liveRebuildCheckpoint(
			t, sessionID, "open", liveRebuildSource(t, laterPath, 1),
		))
		return applyErr
	}); err != nil {
		t.Fatalf("Apply(later scan) error = %v", err)
	}
	events, err = engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(events.Events) != 1 || events.Events[0].SourceFile != filepath.Base(laterPath) {
		t.Fatalf("later scan events = %#v, error = %v", events, err)
	}
}

func TestLiveCaseRebuildCanRemoveSeveralSourcesAtomically(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "multi-source-rebuild")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedAPath := filepath.Join(root, "removed-a.jsonl")
	removedBPath := filepath.Join(root, "removed-b.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedAPath, liveUntimedAssessment)
	writeLiveLines(t, removedBPath, liveMessage)
	sessionID := "session-multi-source-rebuild"
	live, err := OpenLive(LiveConfig{
		CaseName: "multi-source-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1),
		liveRebuildSource(t, removedAPath, 1),
		liveRebuildSource(t, removedBPath, 1),
	)
	if _, err := live.Apply(context.Background(), initial); err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	filtered := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))
	var rebuilt LiveSnapshot
	if _, err := engine.CommitQueryGeneration(func() error {
		var rebuildErr error
		rebuilt, rebuildErr = live.Rebuild(context.Background(), filtered)
		return rebuildErr
	}); err != nil {
		t.Fatalf("Rebuild(multiple removals): %v", err)
	}
	if rebuilt.Result.SourceRecords != 1 || len(rebuilt.Sources) != 1 || rebuilt.Sources[0].Name != filepath.Base(keptPath) {
		t.Fatalf("multi-source rebuilt snapshot = %#v", rebuilt)
	}
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(events.Events) != 1 || events.Events[0].SourceFile != filepath.Base(keptPath) {
		t.Fatalf("events after multi-source rebuild = %#v, error=%v", events, err)
	}
}

func TestLiveCaseRebuildFailureBeforeSwapLeavesProjectionUntouched(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "failed-live-rebuild")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedPath, liveUntimedAssessment)
	sessionID := "session-failed-rebuild"
	live, err := OpenLive(LiveConfig{
		CaseName: "failed-live-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))
	if _, err := live.Apply(context.Background(), initial); err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	file, err := os.OpenFile(keptPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"incomplete":true}`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	bad := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 2))
	if _, err := live.Rebuild(context.Background(), bad); err == nil || errors.Is(err, ErrLiveProjectionFail) {
		t.Fatalf("Rebuild(incomplete prefix) error = %v, want staging error", err)
	}
	if snapshot := live.Snapshot(); snapshot.Result.SourceRecords != 2 || len(snapshot.Sources) != 2 {
		t.Fatalf("snapshot changed after failed staging = %#v", snapshot)
	}
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || len(events.Events) != 2 {
		t.Fatalf("query changed after failed staging = %#v, error = %v", events, err)
	}
	stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
	for _, path := range []string{stageRoot, backupDir, journalPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("rebuild artifact remains after staging failure at %s: %v", path, err)
		}
	}
}

func TestLiveCaseRecoversInterruptedRebuildBatchSwap(t *testing.T) {
	for _, point := range []string{"old-moved", "replacement-moved"} {
		t.Run(point, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "recover-live-rebuild")
			keptPath := filepath.Join(root, "kept.jsonl")
			removedPath := filepath.Join(root, "removed.jsonl")
			writeLiveLines(t, keptPath, liveTimedAssessment)
			writeLiveLines(t, removedPath, liveUntimedAssessment)
			sessionID := "session-recover-rebuild"
			config := LiveConfig{
				CaseName: "recover-live-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
			}
			live, err := OpenLive(config)
			if err != nil {
				t.Fatal(err)
			}
			keptOnly := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))
			if _, err := live.Apply(context.Background(), keptOnly); err != nil {
				t.Fatal(err)
			}
			initial := liveRebuildCheckpoint(t, sessionID, "open",
				liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))
			if snapshot, err := live.Apply(context.Background(), initial); err != nil || snapshot.Revision != 2 {
				t.Fatalf("Apply(second source) snapshot = %#v, error = %v", snapshot, err)
			}
			filtered := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))

			live.mu.Lock()
			_, journal, err := live.stageLiveRebuild(context.Background(), filtered)
			live.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
			if err := writeAtomicJSON(journalPath, journal, 0o600); err != nil {
				t.Fatal(err)
			}
			currentBatches := filepath.Join(caseDir, "events", "batches")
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
			snapshot := recovered.Snapshot()
			if snapshot.Result.SourceRecords != 1 || len(snapshot.Sources) != 1 ||
				snapshot.Sources[0].Name != filepath.Base(keptPath) {
				t.Fatalf("recovered snapshot = %#v", snapshot)
			}
			engine, err := storage.NewDuckDBEngine(caseDir)
			if err != nil {
				t.Fatal(err)
			}
			events, queryErr := engine.GetEvents(storage.EventsFilter{Limit: 10, IncludeUntimed: true})
			_ = engine.Close()
			if queryErr != nil || len(events.Events) != 1 || events.Events[0].SourceFile != filepath.Base(keptPath) {
				t.Fatalf("recovered events = %#v, error = %v", events, queryErr)
			}
			for _, path := range []string{stageRoot, backupDir, journalPath} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("rebuild recovery artifact remains at %s: %v", path, err)
				}
			}
		})
	}
}

func liveRebuildSource(t *testing.T, path string, records int64) LiveSource {
	t.Helper()
	return LiveSource{
		Name: filepath.Base(path), Path: path, CommittedBytes: fileSize(t, path), CommittedRecords: records,
	}
}

func liveRebuildCheckpoint(t *testing.T, sessionID, lifecycle string, sources ...LiveSource) LiveCheckpoint {
	t.Helper()
	now := time.Now().UTC()
	var records, bytes int64
	for _, source := range sources {
		records += source.CommittedRecords
		bytes += source.CommittedBytes
	}
	return LiveCheckpoint{
		SessionID: sessionID, Sources: sources,
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: lifecycle,
			Records: records, Bytes: bytes, LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: lifecycle},
		},
	}
}

func eventIDForSource(t *testing.T, result *storage.EventsResult, source string) string {
	t.Helper()
	for _, event := range result.Events {
		if event.SourceFile == source {
			return event.EventID
		}
	}
	t.Fatalf("event for source %q not found in %#v", source, result.Events)
	return ""
}
