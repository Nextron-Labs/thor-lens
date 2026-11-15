package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestLiveParquetSegmentsAreIdempotentAndVisibleWithoutDuckDBReopen(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	stagingDir := filepath.Join(caseDir, ".live", "staging")
	metadata := json.RawMessage(`{"revision":1}`)
	first := testLiveEvent("event-one", time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC))
	batch, err := WriteLiveBatch(eventsDir, stagingDir, "batch-0001", metadata, []timeline.Event{first}, nil)
	if err != nil {
		t.Fatalf("WriteLiveBatch(first) error = %v", err)
	}
	if len(batch.Segments) != 1 || batch.Segments[0].Rows != 1 || batch.Segments[0].Bytes <= 0 || batch.Segments[0].SHA256 == "" {
		t.Fatalf("first batch = %#v", batch)
	}
	if err := VerifyLiveSegments(eventsDir, batch.Segments); err != nil {
		t.Fatalf("VerifyLiveSegments(first) error = %v", err)
	}

	retried, err := WriteLiveBatch(eventsDir, stagingDir, "batch-0001", metadata, []timeline.Event{first}, nil)
	if err != nil {
		t.Fatalf("WriteLiveBatch(idempotent retry) error = %v", err)
	}
	if retried.ID != batch.ID || len(retried.Segments) != 1 || retried.Segments[0] != batch.Segments[0] {
		t.Fatalf("retried batch = %#v, want %#v", retried, batch)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	counts, err := engine.GetFilteredCounts("", "", "", "")
	if err != nil || counts.ObjectTypes["file"] != 1 {
		t.Fatalf("initial live counts = %#v, error = %v", counts, err)
	}

	second := testLiveEvent("event-two", first.Ts.Add(time.Second))
	if _, err := WriteLiveBatch(eventsDir, stagingDir, "batch-0002", json.RawMessage(`{"revision":2}`), []timeline.Event{second}, nil); err != nil {
		t.Fatalf("WriteLiveBatch(second) error = %v", err)
	}
	counts, err = engine.GetFilteredCounts("", "", "", "")
	if err != nil {
		t.Fatalf("live query after append error = %v", err)
	}
	if counts.ObjectTypes["file"] != 2 {
		t.Fatalf("long-lived DuckDB view file count = %d, want 2", counts.ObjectTypes["file"])
	}
}

func TestLiveParquetSegmentConflictIsNeverOverwritten(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	stagingDir := filepath.Join(caseDir, ".live", "staging")
	event := testLiveEvent("event-one", time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC))
	batch, err := WriteLiveBatch(eventsDir, stagingDir, "batch-conflict", json.RawMessage(`{"revision":1}`), []timeline.Event{event}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path, err := liveSegmentPath(eventsDir, batch.Segments[0].RelativePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteLiveBatch(eventsDir, stagingDir, "batch-conflict", json.RawMessage(`{"revision":1}`), []timeline.Event{event}, nil); !errors.Is(err, ErrLiveSegmentConflict) {
		t.Fatalf("conflicting retry error = %v, want ErrLiveSegmentConflict", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "changed" {
		t.Fatalf("conflicting segment was overwritten: data=%q error=%v", data, err)
	}
}

func TestWriteEmptyLiveBatchKeepsCaseQueryable(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	batch, err := WriteLiveBatch(
		eventsDir,
		filepath.Join(caseDir, ".live", "staging"),
		"batch-empty",
		json.RawMessage(`{"revision":1}`),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("WriteLiveBatch(empty) error = %v", err)
	}
	if len(batch.Segments) != 1 || batch.Segments[0].Rows != 0 {
		t.Fatalf("empty batch = %#v", batch)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine(empty) error = %v", err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(EventsFilter{Limit: 10, IncludeUntimed: true})
	if err != nil || result.Total != 0 || len(result.Events) != 0 {
		t.Fatalf("empty events = %#v, error = %v", result, err)
	}
}

// Finder, Explorer and editors leave hidden files such as .DS_Store next to
// the batch directories. ListLiveBatches skips every entry whose name starts
// with a dot, which no batch ID does, so such a file does not stop a live
// case from opening. Any other stray entry still does.
func TestListLiveBatchesSkipsHiddenEntries(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	event := testLiveEvent("event-one", time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC))
	if _, err := WriteLiveBatch(eventsDir, filepath.Join(caseDir, ".live", "staging"), "batch-0001", json.RawMessage(`{"revision":1}`), []timeline.Event{event}, nil); err != nil {
		t.Fatal(err)
	}
	batchesDir := filepath.Join(eventsDir, "batches")
	if err := os.WriteFile(filepath.Join(batchesDir, ".DS_Store"), []byte("finder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(batchesDir, ".hidden-directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	batches, err := ListLiveBatches(eventsDir)
	if err != nil || len(batches) != 1 || batches[0].ID != "batch-0001" {
		t.Fatalf("ListLiveBatches() = %+v, error = %v; want batch-0001 alone", batches, err)
	}
	if err := os.WriteFile(filepath.Join(batchesDir, "notes.txt"), []byte("stray"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListLiveBatches(eventsDir); err == nil {
		t.Fatal("ListLiveBatches() accepted a stray file that is not hidden")
	}
}

func testLiveEvent(id string, timestamp time.Time) timeline.Event {
	return timeline.Event{
		EventID: id, ObjectID: id, Ts: timestamp, TsPrecision: "second",
		TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
		ObjectType: "file", Title: id, Entity: id, RawObject: `{}`,
		RecordKind: "assessment",
	}
}
