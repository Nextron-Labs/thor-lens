package importer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// A live case takes its own copy of the receiver's ingestion metadata, with
// the inventory of every scan and source, and replaces that copy on every
// update instead of changing it. Neither the checkpoint it was taken from nor
// a snapshot shares anything with it: changing either leaves the case as it
// is, and a later Apply leaves an earlier snapshot as it is.
func TestLiveIngestionIsNeverSharedWithCheckpointOrSnapshot(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "inventory")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	const sessionID = "session-inventory"
	live, err := OpenLive(LiveConfig{CaseName: "inventory", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	first := liveTestCheckpoint(t, sessionID, spool, 1, false, "open")
	first.Ingestion = liveScanInventory(sessionID, 3, 1)
	earlier, err := live.Apply(context.Background(), first)
	if err != nil {
		t.Fatalf("Apply(first) error = %v", err)
	}
	earlierJSON := liveIngestionJSON(t, earlier)

	changeLiveIngestion(first.Ingestion)
	if got := liveIngestionJSON(t, live.Snapshot()); got != earlierJSON {
		t.Fatalf("changing the applied checkpoint changed the case's ingestion:\n got: %s\nwant: %s", got, earlierJSON)
	}

	appendLiveLines(t, spool, liveTimedAssessment)
	second := liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	second.Ingestion = liveScanInventory(sessionID, 3, 2)
	second.Ingestion.Scans[0].Assessments["Alert"] = 5
	later, err := live.Apply(context.Background(), second)
	if err != nil || later.Revision != 2 {
		t.Fatalf("Apply(second) revision = %d, error = %v", later.Revision, err)
	}
	if got := liveIngestionJSON(t, earlier); got != earlierJSON {
		t.Fatalf("a later Apply changed an earlier snapshot's ingestion:\n got: %s\nwant: %s", got, earlierJSON)
	}

	laterJSON := liveIngestionJSON(t, later)
	changeLiveIngestion(later.Meta.Ingestion)
	if got := liveIngestionJSON(t, live.Snapshot()); got != laterJSON {
		t.Fatalf("changing a snapshot changed the case's ingestion:\n got: %s\nwant: %s", got, laterJSON)
	}
}

// Finalize marks a copy of the receiver's ingestion metadata published. When
// it cannot publish the case, the case's own copy and the caller's checkpoint
// still say open.
func TestLiveFinalizeThatFailsLeavesTheIngestionOpen(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "unsealed")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	const sessionID = "session-unsealed"
	live, err := OpenLive(LiveConfig{CaseName: "unsealed", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveTestCheckpoint(t, sessionID, spool, 1, false, "open")
	checkpoint.Ingestion = liveScanInventory(sessionID, 3, 1)
	before, err := live.Apply(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	beforeJSON := liveIngestionJSON(t, before)
	checkpointJSON, err := json.Marshal(checkpoint.Ingestion)
	if err != nil {
		t.Fatal(err)
	}

	// meta.json cannot be replaced while a directory stands in its place.
	metaPath := filepath.Join(caseDir, "meta.json")
	if err := os.Remove(metaPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(metaPath, "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := live.Finalize(context.Background(), checkpoint); err == nil {
		t.Fatal("Finalize() with meta.json blocked succeeded")
	}

	snapshot := live.Snapshot()
	if snapshot.Lifecycle != "open" || live.Lifecycle() != "open" {
		t.Fatalf("lifecycle after a failed Finalize = %q, %q; want open", snapshot.Lifecycle, live.Lifecycle())
	}
	if got := liveIngestionJSON(t, snapshot); got != beforeJSON {
		t.Fatalf("a failed Finalize changed the case's ingestion:\n got: %s\nwant: %s", got, beforeJSON)
	}
	if got, err := json.Marshal(checkpoint.Ingestion); err != nil || string(got) != string(checkpointJSON) {
		t.Fatalf("Finalize changed the caller's checkpoint:\n got: %s\nwant: %s", got, checkpointJSON)
	}
}

// liveIngestionJSON is the JSON encoding of a snapshot's ingestion metadata.
func liveIngestionJSON(t *testing.T, snapshot LiveSnapshot) string {
	t.Helper()
	if snapshot.Meta == nil || snapshot.Meta.Ingestion == nil {
		t.Fatalf("snapshot of revision %d has no ingestion metadata", snapshot.Revision)
	}
	data, err := json.Marshal(snapshot.Meta.Ingestion)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// changeLiveIngestion changes ingestion metadata in place: a field, an
// element of each inventory, a count map and a time a pointer refers to.
func changeLiveIngestion(meta *timeline.IngestionMeta) {
	meta.Lifecycle = "changed"
	meta.Records += 100
	meta.Sources[0].Records += 100
	meta.Scans[0].Records += 100
	meta.Scans[0].Coverage = "changed"
	meta.Scans[0].Assessments["Alert"] += 100
	meta.Scans[0].Messages["Changed"] = 1
	*meta.Scans[0].LastReceivedAt = meta.Scans[0].LastReceivedAt.Add(time.Hour)
	*meta.LastReceivedAt = meta.LastReceivedAt.Add(time.Hour)
}
