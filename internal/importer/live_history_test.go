package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// liveBrokenRecord is a truncated THOR log record. It is preserved as an
// unparsed record and adds one line to the batch's diagnostics artifact.
const liveBrokenRecord = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":`

// A receiver keeps applying batches every 250 ms for as long as its case is
// open, so the cost of Apply must not grow with the number of batches the case
// already holds. Every committed batch is verified when the case is opened;
// Apply reads only the batch it publishes. The test makes the earlier batches
// fail verification, so any listing or hashing of history fails the Apply:
// first after the first publication, then after a reopen.
func TestLiveApplyDoesNotRereadEarlierBatches(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "history")
	spool := filepath.Join(root, "host.jsonl")
	const sessionID = "session-history"
	config := LiveConfig{CaseName: "history", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	writeLiveLines(t, spool)
	records := int64(0)
	var checkpoint LiveCheckpoint
	apply := func(line string) LiveSnapshot {
		t.Helper()
		appendLiveLines(t, spool, line, liveBrokenRecord)
		records += 2
		checkpoint = liveTestCheckpoint(t, sessionID, spool, records, false, "open")
		snapshot, err := live.Apply(context.Background(), checkpoint)
		if err != nil {
			t.Fatalf("Apply(revision %d) error = %v", records/2, err)
		}
		return snapshot
	}
	reportPath := filepath.Join(caseDir, importDiagnosticReportName)

	apply(liveUntimedAssessment)
	earlier := damageCommittedLiveBatches(t, caseDir)
	apply(liveTimedAssessment)
	damageLiveBatches(t, earlier) // repair
	if got, want := readLiveFile(t, reportPath), concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(got, want) {
		t.Fatalf("diagnostics report after the second batch:\n got: %q\nwant: %q", got, want)
	}

	if live, err = OpenLive(config); err != nil {
		t.Fatalf("OpenLive(intact case) error = %v", err)
	}
	reportBefore := readLiveFile(t, reportPath)
	earlier = damageCommittedLiveBatches(t, caseDir)
	apply(liveMessage)
	snapshot := apply(liveTimedAssessment)
	if snapshot.Revision != 4 || snapshot.Result.InputLines != records || snapshot.Result.Diagnostics != 4 {
		t.Fatalf("Apply(revision 4) snapshot = %#v", snapshot)
	}
	if _, err := live.Apply(context.Background(), checkpoint); err != nil {
		t.Fatalf("Apply(same checkpoint) error = %v", err)
	}
	changed := liveTestCheckpoint(t, sessionID, spool, records, false, "open")
	changed.Ingestion.ConnectionsAccepted = 7
	if _, err := live.Apply(context.Background(), changed); err != nil {
		t.Fatalf("Apply(ingestion metadata only) error = %v", err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.InputLines != records || meta.Ingestion == nil || meta.Ingestion.ConnectionsAccepted != 7 {
		t.Fatalf("meta.json after Apply = %#v, error = %v", meta, err)
	}

	if _, err := OpenLive(config); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("OpenLive() of a case whose earlier batches fail verification error = %v, want an integrity error", err)
	}
	damageLiveBatches(t, earlier) // repair
	appended := readLiveFile(t, reportPath)
	if !bytes.HasPrefix(appended, reportBefore) || !bytes.Equal(appended, concatenatedLiveDiagnostics(t, caseDir)) {
		t.Fatalf("appended diagnostics report:\n got: %q\nwant: %q", appended, concatenatedLiveDiagnostics(t, caseDir))
	}
	if _, err := OpenLive(config); err != nil {
		t.Fatalf("OpenLive(repaired case) error = %v", err)
	}
	if regenerated := readLiveFile(t, reportPath); !bytes.Equal(regenerated, appended) {
		t.Fatalf("regenerated diagnostics report differs from the appended one:\n got: %q\nwant: %q", regenerated, appended)
	}
}

// An Apply without new evidence rewrites state.json and meta.json only when
// the receiver's ingestion metadata changed, and never touches the
// diagnostics report.
func TestLiveApplyWithoutNewDataPersistsOnlyChangedIngestion(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "unchanged")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment, liveBrokenRecord)
	const sessionID = "session-unchanged"
	live, err := OpenLive(LiveConfig{CaseName: "unchanged", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	if _, err := live.Apply(context.Background(), checkpoint); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(caseDir, ".live", liveStateFileName)
	metaPath := filepath.Join(caseDir, "meta.json")
	reportPath := filepath.Join(caseDir, importDiagnosticReportName)
	before := liveFileIdentities(t, statePath, metaPath, reportPath)

	snapshot, err := live.Apply(context.Background(), checkpoint)
	if err != nil || snapshot.Revision != 1 || !snapshot.CaughtUp {
		t.Fatalf("Apply(same checkpoint) snapshot = %#v, error = %v", snapshot, err)
	}
	after := liveFileIdentities(t, statePath, metaPath, reportPath)
	for index, path := range []string{statePath, metaPath, reportPath} {
		if !os.SameFile(before[index], after[index]) {
			t.Errorf("Apply(same checkpoint) rewrote %s", filepath.Base(path))
		}
	}

	changed := liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	changed.Ingestion.ConnectionsAccepted = 3
	if _, err := live.Apply(context.Background(), changed); err != nil {
		t.Fatalf("Apply(ingestion metadata only) error = %v", err)
	}
	after = liveFileIdentities(t, statePath, metaPath, reportPath)
	if os.SameFile(before[0], after[0]) || os.SameFile(before[1], after[1]) {
		t.Errorf("Apply(ingestion metadata only) did not persist state.json and meta.json")
	}
	if !os.SameFile(before[2], after[2]) {
		t.Errorf("Apply(ingestion metadata only) rewrote the diagnostics report")
	}
	state, exists, err := loadLiveState(caseDir)
	if err != nil || !exists || state.Ingestion == nil || state.Ingestion.ConnectionsAccepted != 3 || state.Revision != 1 {
		t.Fatalf("state.json after ingestion-only Apply = %#v, exists = %t, error = %v", state, exists, err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.Ingestion == nil || meta.Ingestion.ConnectionsAccepted != 3 || meta.Ingestion.DataRevision != 1 {
		t.Fatalf("meta.json after ingestion-only Apply = %#v, error = %v", meta, err)
	}
}

// The diagnostics report always holds the diagnostics artifacts of every
// committed batch in revision order, also when it was removed while the case
// was open and after a rebuild replaced every batch.
func TestLiveDiagnosticsReportHoldsEveryCommittedBatch(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "report")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment, liveBrokenRecord)
	writeLiveLines(t, removedPath, liveBrokenRecord, liveUntimedAssessment)
	const sessionID = "session-report"
	live, err := OpenLive(LiveConfig{
		CaseName: "report", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(caseDir, importDiagnosticReportName)
	keptRecords := int64(2)
	apply := func(step string, checkpoint LiveCheckpoint) {
		t.Helper()
		for {
			snapshot, err := live.Apply(context.Background(), checkpoint)
			if err != nil {
				t.Fatalf("%s: Apply() error = %v", step, err)
			}
			if got, want := readLiveFile(t, reportPath), concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(got, want) {
				t.Fatalf("%s: diagnostics report at revision %d:\n got: %q\nwant: %q", step, snapshot.Revision, got, want)
			}
			if snapshot.CaughtUp {
				return
			}
		}
	}
	grow := func() LiveCheckpoint {
		appendLiveLines(t, keptPath, liveBrokenRecord, liveMessage)
		keptRecords += 2
		return liveRebuildCheckpoint(t, sessionID, "open",
			liveRebuildSource(t, keptPath, keptRecords), liveRebuildSource(t, removedPath, 2))
	}

	apply("initial", liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, keptRecords), liveRebuildSource(t, removedPath, 2)))
	apply("appended", grow())
	apply("appended again", grow())

	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}
	apply("after the report was removed", grow())

	filtered := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, keptRecords))
	if _, err := live.Rebuild(context.Background(), filtered); err != nil {
		t.Fatalf("Rebuild() error = %v", err)
	}
	if got, want := readLiveFile(t, reportPath), concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(got, want) {
		t.Fatalf("diagnostics report after Rebuild:\n got: %q\nwant: %q", got, want)
	}
	appendLiveLines(t, keptPath, liveBrokenRecord)
	keptRecords++
	apply("after a rebuild", liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, keptRecords)))
}

// A process that stops between publishing a batch and checkpointing its state
// leaves a batch that state.json does not know yet, and possibly a partly
// appended diagnostics report. The next process holds no knowledge of earlier
// Applies: it verifies every batch, including the unrecorded one, regenerates
// the report, and continues from the recovered revision.
func TestLiveCaseRecoveryAfterACrashVerifiesEveryBatch(t *testing.T) {
	for _, damaged := range []string{"", "earlier batch", "unrecorded batch"} {
		name := damaged
		if name == "" {
			name = "intact"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "crash")
			spool := filepath.Join(root, "host.jsonl")
			writeLiveLines(t, spool, liveUntimedAssessment, liveBrokenRecord)
			const sessionID = "session-crash-recovery"
			config := LiveConfig{CaseName: "crash", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
			live, err := OpenLive(config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := live.Apply(context.Background(), liveTestCheckpoint(t, sessionID, spool, 2, false, "open")); err != nil {
				t.Fatal(err)
			}
			first := newestLiveBatchDir(t, caseDir)
			appendLiveLines(t, spool, liveTimedAssessment, liveBrokenRecord)
			unrecorded := publishLiveBatchWithoutCheckpoint(t, live, liveTestCheckpoint(t, sessionID, spool, 4, false, "open"))
			reportPath := filepath.Join(caseDir, importDiagnosticReportName)
			report, err := os.OpenFile(reportPath, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := report.WriteString(`{"source_file":"host.jsonl","li`); err != nil {
				t.Fatal(err)
			}
			if err := report.Close(); err != nil {
				t.Fatal(err)
			}
			switch damaged {
			case "earlier batch":
				damageLiveBatch(t, first)
			case "unrecorded batch":
				damageLiveBatch(t, unrecorded)
			}

			recovered, err := OpenLive(config)
			if damaged != "" {
				if err == nil || !strings.Contains(err.Error(), "integrity") {
					t.Fatalf("OpenLive() with a damaged %s error = %v, want an integrity error", damaged, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenLive(after crash) error = %v", err)
			}
			if snapshot := recovered.Snapshot(); snapshot.Revision != 2 || snapshot.Result.InputLines != 4 || snapshot.Result.Diagnostics != 2 {
				t.Fatalf("recovered snapshot = %#v", snapshot)
			}
			if got, want := readLiveFile(t, reportPath), concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(got, want) {
				t.Fatalf("recovered diagnostics report:\n got: %q\nwant: %q", got, want)
			}

			appendLiveLines(t, spool, liveMessage, liveBrokenRecord)
			snapshot, err := recovered.Apply(context.Background(), liveTestCheckpoint(t, sessionID, spool, 6, false, "open"))
			if err != nil || snapshot.Revision != 3 || snapshot.Result.InputLines != 6 || snapshot.Result.Diagnostics != 3 {
				t.Fatalf("Apply(after recovery) snapshot = %#v, error = %v", snapshot, err)
			}
			if got, want := readLiveFile(t, reportPath), concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(got, want) {
				t.Fatalf("diagnostics report after recovery and Apply:\n got: %q\nwant: %q", got, want)
			}
			state, _, err := loadLiveState(caseDir)
			if err != nil || state.Revision != 3 || len(state.Batches) != 3 {
				t.Fatalf("state.json after recovery and Apply = %#v, error = %v", state, err)
			}
		})
	}
}

// A batch records its own source ranges and counts but not the receiver's
// inventory of every scan and source, so the metadata of a case does not grow
// with its batches times its scans: a fleet case of 10,000 scans would add
// megabytes per batch. A recovery after a crash before state.json was written
// still finds the inventory of the newest batch.
func TestLiveBatchesDoNotRepeatTheScanInventory(t *testing.T) {
	const scans = 2000
	const maxBatchMetadata = 16 << 10
	root := t.TempDir()
	caseDir := filepath.Join(root, "inventory")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	const sessionID = "session-inventory"
	config := LiveConfig{CaseName: "inventory", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	checkpointAt := func(records int64) LiveCheckpoint {
		checkpoint := liveTestCheckpoint(t, sessionID, spool, records, false, "open")
		checkpoint.Ingestion = liveScanInventory(sessionID, scans, records)
		return checkpoint
	}
	var metadataBytes []int64
	for records := int64(1); records <= 4; records++ {
		if records > 1 {
			appendLiveLines(t, spool, liveTimedAssessment)
		}
		if _, err := live.Apply(context.Background(), checkpointAt(records)); err != nil {
			t.Fatalf("Apply(revision %d) error = %v", records, err)
		}
		metadataBytes = append(metadataBytes, liveJSONBytes(t, caseDir))
	}
	inventory, err := json.Marshal(checkpointAt(4).Ingestion)
	if err != nil {
		t.Fatal(err)
	}
	manifests, err := filepath.Glob(filepath.Join(caseDir, "events", "batches", "*", "batch.json"))
	if err != nil || len(manifests) != 4 {
		t.Fatalf("batch manifests = %v, error = %v", manifests, err)
	}
	for _, manifest := range manifests {
		if size := fileSize(t, manifest); size > maxBatchMetadata {
			t.Errorf("%s is %d bytes with an inventory of %d scans (%d bytes); want at most %d",
				filepath.Base(filepath.Dir(manifest)), size, scans, len(inventory), maxBatchMetadata)
		}
	}
	if growth := (metadataBytes[3] - metadataBytes[1]) / 2; growth > maxBatchMetadata {
		t.Errorf("the JSON metadata of the case grows by %d bytes per batch; want at most %d", growth, maxBatchMetadata)
	}

	appendLiveLines(t, spool, liveMessage)
	crashed := checkpointAt(5)
	publishLiveBatchWithoutCheckpoint(t, live, crashed)
	recovered, err := OpenLive(config)
	if err != nil {
		t.Fatalf("OpenLive(after a crash before state.json) error = %v", err)
	}
	if snapshot := recovered.Snapshot(); snapshot.Revision != 5 || snapshot.Result.InputLines != 5 {
		t.Fatalf("recovered snapshot = %#v", snapshot)
	}
	assertLiveIngestion(t, caseDir, crashed.Ingestion)
}

// Recovery reads .live/ingestion.json only when state.json does not hold the
// newest batch, and accepts only the copy that batch names by SHA-256; how
// its JSON is laid out does not matter.
func TestLiveRecoveryReadsOnlyTheIngestionTheNewestBatchNames(t *testing.T) {
	tests := []struct {
		name    string
		crash   bool // the newest batch is committed without state.json
		damage  func(t *testing.T, path string, earlier []byte)
		corrupt bool
	}{
		{name: "state current, copy removed", damage: func(t *testing.T, path string, _ []byte) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "crash, copy intact", crash: true},
		{name: "crash, copy compacted", crash: true, damage: func(t *testing.T, path string, _ []byte) {
			var compact bytes.Buffer
			if err := json.Compact(&compact, readLiveFile(t, path)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, compact.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "crash, copy removed", crash: true, corrupt: true, damage: func(t *testing.T, path string, _ []byte) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "crash, copy of the batch before", crash: true, corrupt: true, damage: func(t *testing.T, path string, earlier []byte) {
			if err := os.WriteFile(path, earlier, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "crash, copy is a symlink", crash: true, corrupt: true, damage: func(t *testing.T, path string, _ []byte) {
			target := path + ".target"
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "named-ingestion")
			spool := filepath.Join(root, "host.jsonl")
			writeLiveLines(t, spool, liveUntimedAssessment)
			const sessionID = "session-named-ingestion"
			config := LiveConfig{CaseName: "named-ingestion", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
			live, err := OpenLive(config)
			if err != nil {
				t.Fatal(err)
			}
			for records := int64(1); records <= 2; records++ {
				if records > 1 {
					appendLiveLines(t, spool, liveTimedAssessment)
				}
				if _, err := live.Apply(context.Background(), liveTestCheckpoint(t, sessionID, spool, records, false, "open")); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(caseDir, ".live", liveIngestionFileName)
			earlier := readLiveFile(t, path)
			appendLiveLines(t, spool, liveMessage)
			newest := liveTestCheckpoint(t, sessionID, spool, 3, false, "open")
			if tt.crash {
				publishLiveBatchWithoutCheckpoint(t, live, newest)
			} else if _, err := live.Apply(context.Background(), newest); err != nil {
				t.Fatal(err)
			}
			if tt.damage != nil {
				tt.damage(t, path, earlier)
			}

			recovered, err := OpenLive(config)
			if tt.corrupt {
				if !errors.Is(err, ErrLiveStateCorrupt) {
					t.Fatalf("OpenLive() error = %v, want %v", err, ErrLiveStateCorrupt)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenLive() error = %v", err)
			}
			if snapshot := recovered.Snapshot(); snapshot.Revision != 3 || snapshot.Result.InputLines != 3 {
				t.Fatalf("recovered snapshot = %#v", snapshot)
			}
			assertLiveIngestion(t, caseDir, newest.Ingestion)
		})
	}
}

// liveScanInventory is receiver ingestion metadata with an inventory of
// scans scans and their sources, shaped as the receiver reports a fleet.
func liveScanInventory(sessionID string, scans int, records int64) *timeline.IngestionMeta {
	received := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	meta := &timeline.IngestionMeta{
		NetworkReceived: true, Transport: "tcp", SessionID: sessionID, Sessions: scans,
		ConnectionsAccepted: int64(scans), Lifecycle: "open", Health: "healthy", Completeness: "partial",
		Coverage: "partial", Records: records, IdentifiedScans: scans, FirstReceivedAt: &received,
		LastReceivedAt: &received, Finalization: timeline.IngestionFinalizationMeta{Status: "open"},
	}
	for index := 0; index < scans; index++ {
		host, scanID := fmt.Sprintf("HOST-%05d", index), fmt.Sprintf("scan-%05d", index)
		last := received.Add(time.Duration(index) * time.Second)
		meta.Sources = append(meta.Sources, timeline.IngestionSourceMeta{SourceEvidence: timeline.SourceEvidence{
			Name: host + "_" + scanID + ".jsonl", Hostname: host, ScanID: scanID, Records: 10, Bytes: 4000,
		}})
		meta.Scans = append(meta.Scans, timeline.IngestionScanMeta{
			ScanRef: fmt.Sprintf("scan-%032x", index),
			ScanEvidence: timeline.ScanEvidence{
				Hostname: host, ScanID: scanID, Records: 10,
				FirstReceivedAt: &received, LastReceivedAt: &last, StartupObservedAt: &received, StartupTimeBasis: "log_time",
				Assessments: map[string]int64{"Alert": 1, "Notice": 3}, Messages: map[string]int64{"Info": 6},
				FinishObserved: true, CompletionMarkerCount: 1, FinishObservedAt: &last,
			},
			Coverage: "complete", PopulationEligible: true,
		})
	}
	return meta
}

// liveJSONBytes is the size of every JSON file of the case.
func liveJSONBytes(t *testing.T, caseDir string) int64 {
	t.Helper()
	var total int64
	err := filepath.WalkDir(caseDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".json" {
			return err
		}
		info, err := entry.Info()
		total += info.Size()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// publishLiveBatchWithoutCheckpoint publishes the next batch exactly as Apply
// does, then stops as a crash would before state.json and meta.json are
// written. It returns the published batch directory.
func publishLiveBatchWithoutCheckpoint(t *testing.T, live *LiveCase, checkpoint LiveCheckpoint) string {
	t.Helper()
	live.mu.Lock()
	defer live.mu.Unlock()
	planned, _, err := live.planRanges(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	events, delta, diagnostics, ranges, err := live.normalizeRanges(context.Background(), planned)
	if err != nil {
		t.Fatal(err)
	}
	ingestion, err := encodeLiveIngestion(checkpoint.Ingestion)
	if err != nil {
		t.Fatal(err)
	}
	metadata := liveBatchMetadata{
		Version: liveBatchMetadataVersion, SchemaVersion: liveSchemaVersion,
		SessionID: live.state.SessionID, CaseName: live.state.CaseName,
		PreviousRevision: live.state.Revision, Revision: live.state.Revision + 1,
		ImportTime: live.state.ImportTime, LogTimezone: live.state.LogTimezone,
		Ranges: ranges, Delta: delta, IngestionSHA256: ingestion.sha256,
	}
	if metadata.BatchID, err = liveBatchID(metadata); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	var artifacts map[string][]byte
	if len(diagnostics) > 0 {
		artifacts = map[string][]byte{"diagnostics.jsonl": diagnostics}
	}
	if err := ingestion.write(live.cfg.CaseDir); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.WriteLiveBatch(
		filepath.Join(live.cfg.CaseDir, "events"), filepath.Join(live.cfg.CaseDir, ".live", "staging"),
		metadata.BatchID, encoded, events, artifacts,
	); err != nil {
		t.Fatalf("publish crash-window batch: %v", err)
	}
	return filepath.Join(live.cfg.CaseDir, "events", "batches", metadata.BatchID)
}

// concatenatedLiveDiagnostics reads the diagnostics artifact of every
// committed batch in batch ID order, which is revision order.
func concatenatedLiveDiagnostics(t *testing.T, caseDir string) []byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(caseDir, "events", "batches", "*", "diagnostics.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	var result []byte
	for _, path := range paths {
		result = append(result, readLiveFile(t, path)...)
	}
	return result
}

func newestLiveBatchDir(t *testing.T, caseDir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(caseDir, "events", "batches"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("list live batches: %d entries, error = %v", len(entries), err)
	}
	return filepath.Join(caseDir, "events", "batches", entries[len(entries)-1].Name())
}

// damageCommittedLiveBatches damages every committed batch and returns their
// directories, so that damageLiveBatches can repair them again.
func damageCommittedLiveBatches(t *testing.T, caseDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(caseDir, "events", "batches"))
	if err != nil {
		t.Fatal(err)
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		dirs = append(dirs, filepath.Join(caseDir, "events", "batches", entry.Name()))
	}
	damageLiveBatches(t, dirs)
	return dirs
}

func damageLiveBatches(t *testing.T, batchDirs []string) {
	t.Helper()
	for _, dir := range batchDirs {
		damageLiveBatch(t, dir)
	}
}

// damageLiveBatch flips the last byte of every Parquet segment and artifact of
// one batch, keeping each file's size. Flipping it again repairs the batch.
func damageLiveBatch(t *testing.T, batchDir string) {
	t.Helper()
	damaged := 0
	err := filepath.WalkDir(batchDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() == "batch.json" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		data[len(data)-1] ^= 0xff
		damaged++
		return os.WriteFile(path, data, 0o600)
	})
	if err != nil || damaged == 0 {
		t.Fatalf("damage live batch %s: %d files, error = %v", batchDir, damaged, err)
	}
}

func liveFileIdentities(t *testing.T, paths ...string) []os.FileInfo {
	t.Helper()
	identities := make([]os.FileInfo, 0, len(paths))
	for _, path := range paths {
		info, err := statIdentity(t, path)
		if err != nil {
			t.Fatal(err)
		}
		identities = append(identities, info)
	}
	return identities
}

func readLiveFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
