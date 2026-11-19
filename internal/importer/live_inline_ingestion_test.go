package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// testdata/live-inline-ingestion holds a live case as the live importer
// wrote it when every batch carried the receiver's whole ingestion metadata
// inline, and the two receive spools it was projected from. alpha.jsonl holds
// three records of scan-a on ALPHA, beta.jsonl one record of scan-b on BETA
// and a truncated record, which is a diagnostic. Revision 1 holds alpha's
// first two records, revision 2 beta's two records and revision 3 alpha's
// third record; the case is open. Its batch IDs are SHA-256 digests of the
// encoded batch metadata, so the case recovers only while that encoding
// still verifies byte for byte.
const (
	inlineIngestionCase    = "inline-ingestion"
	inlineIngestionSession = "session-inline-ingestion"
)

// inlineIngestionScans names the host and scan of each spool.
var inlineIngestionScans = map[string][2]string{
	"alpha.jsonl": {"ALPHA", "scan-a"},
	"beta.jsonl":  {"BETA", "scan-b"},
}

func copyInlineIngestionCase(t *testing.T) (string, LiveConfig) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", "live-inline-ingestion"))); err != nil {
		t.Fatal(err)
	}
	return root, LiveConfig{
		CaseName: inlineIngestionCase, CaseDir: filepath.Join(root, inlineIngestionCase),
		SessionID: inlineIngestionSession, LogTimezone: "UTC",
	}
}

// inlineIngestionCheckpoint is the receiver checkpoint that holds the first
// records[name] records of each named spool in root, with the inventory of
// their scans and sources.
func inlineIngestionCheckpoint(t *testing.T, root, lifecycle string, records map[string]int64) LiveCheckpoint {
	t.Helper()
	names := make([]string, 0, len(records))
	for name := range records {
		names = append(names, name)
	}
	sort.Strings(names)
	received := time.Date(2026, 8, 22, 10, 41, 0, 0, time.UTC)
	ingestion := &timeline.IngestionMeta{
		NetworkReceived: true, Transport: "tcp", SessionID: inlineIngestionSession, Sessions: len(names),
		ConnectionsAccepted: int64(len(names)), Lifecycle: lifecycle, Health: "healthy",
		Completeness: "partial", Coverage: "partial", IdentifiedScans: len(names),
		FirstReceivedAt: &received, LastReceivedAt: &received,
		Finalization: timeline.IngestionFinalizationMeta{Status: lifecycle},
	}
	checkpoint := LiveCheckpoint{SessionID: inlineIngestionSession, Ingestion: ingestion}
	for _, name := range names {
		path := filepath.Join(root, name)
		size := liveSpoolPrefix(t, path, records[name])
		host, scanID := inlineIngestionScans[name][0], inlineIngestionScans[name][1]
		last := received.Add(time.Duration(records[name]) * time.Minute)
		if last.After(*ingestion.LastReceivedAt) {
			ingestion.LastReceivedAt = &last
		}
		checkpoint.Sources = append(checkpoint.Sources, LiveSource{
			Name: name, Path: path, CommittedBytes: size, CommittedRecords: records[name],
		})
		ingestion.Records += records[name]
		ingestion.Bytes += size
		ingestion.Sources = append(ingestion.Sources, timeline.IngestionSourceMeta{SourceEvidence: timeline.SourceEvidence{
			Name: name, Hostname: host, ScanID: scanID, Records: records[name], Bytes: size,
		}})
		ingestion.Scans = append(ingestion.Scans, timeline.IngestionScanMeta{
			ScanRef: "scan-ref-" + scanID,
			ScanEvidence: timeline.ScanEvidence{
				Hostname: host, ScanID: scanID, Records: records[name],
				FirstReceivedAt: &received, LastReceivedAt: &last,
				Messages: map[string]int64{"Info": records[name]},
			},
			Coverage: "partial",
		})
	}
	return checkpoint
}

// liveSpoolPrefix is the size of the first records lines of the spool.
func liveSpoolPrefix(t *testing.T, path string, records int64) int64 {
	t.Helper()
	data := readLiveFile(t, path)
	size := 0
	for line := int64(0); line < records; line++ {
		end := bytes.IndexByte(data[size:], '\n')
		if end < 0 {
			t.Fatalf("%s holds fewer than %d records", path, records)
		}
		size += end + 1
	}
	return int64(size)
}

// inlineIngestionRecord is a THOR record of the scan of the named spool.
func inlineIngestionRecord(name, record string) string {
	host, scanID := inlineIngestionScans[name][0], inlineIngestionScans[name][1]
	return strings.NewReplacer(`"hostname":"HOST1"`, `"hostname":"`+host+`"`, `"scan_id":"scan-1"`, `"scan_id":"`+scanID+`"`).Replace(record)
}

// assertLiveIngestion checks that state.json and meta.json hold the
// ingestion metadata of want.
func assertLiveIngestion(t *testing.T, caseDir string, want *timeline.IngestionMeta) {
	t.Helper()
	state, exists, err := loadLiveState(caseDir)
	if err != nil || !exists {
		t.Fatalf("loadLiveState() exists = %t, error = %v", exists, err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := json.Marshal(state.Ingestion); err != nil || !bytes.Equal(got, wantJSON) {
		t.Fatalf("state.json ingestion:\n got: %s\nwant: %s", got, wantJSON)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.Ingestion == nil {
		t.Fatalf("meta.json ingestion = %#v, error = %v", meta, err)
	}
	if meta.Ingestion.DataRevision != state.Revision || meta.Ingestion.MaterializedRecords != state.Result.SourceRecords {
		t.Fatalf("meta.json ingestion revision %d with %d records, want %d with %d", meta.Ingestion.DataRevision,
			meta.Ingestion.MaterializedRecords, state.Revision, state.Result.SourceRecords)
	}
	meta.Ingestion.DataRevision, meta.Ingestion.MaterializedRecords = 0, 0
	if got, err := json.Marshal(meta.Ingestion); err != nil || !bytes.Equal(got, wantJSON) {
		t.Fatalf("meta.json ingestion:\n got: %s\nwant: %s", got, wantJSON)
	}
}

// metaWithoutToolVersion is meta.json by key, without the build dependent
// tool version.
func metaWithoutToolVersion(t *testing.T, caseDir string) map[string]string {
	t.Helper()
	keys := readMetaKeys(t, caseDir)
	delete(keys, "tool_version")
	// The build that rewrites meta.json writes its format version, which
	// the copied case predates.
	delete(keys, "format_version")
	return keys
}

// A case whose batches carry the ingestion metadata inline recovers exactly
// as written: from its state, and from its batches alone once state.json is
// lost, the way a crash before the first state of a batch was written leaves
// it.
func TestLiveCaseOfInlineIngestionBatchesRecovers(t *testing.T) {
	for _, stateLost := range []bool{false, true} {
		name := "state kept"
		if stateLost {
			name = "state lost"
		}
		t.Run(name, func(t *testing.T) {
			_, config := copyInlineIngestionCase(t)
			batches, err := storage.ListLiveBatches(filepath.Join(config.CaseDir, "events"))
			if err != nil || len(batches) != 3 {
				t.Fatalf("ListLiveBatches() = %d batches, error = %v", len(batches), err)
			}
			for _, batch := range batches {
				var metadata liveBatchMetadata
				if err := json.Unmarshal(batch.Metadata, &metadata); err != nil || metadata.Version != 1 ||
					metadata.Ingestion == nil || len(metadata.Ingestion.Scans) == 0 {
					t.Fatalf("batch %s is not of version 1 with inline ingestion: %s", batch.ID, batch.Metadata)
				}
			}
			statePath := filepath.Join(config.CaseDir, ".live", liveStateFileName)
			writtenState := readLiveFile(t, statePath)
			writtenMeta := metaWithoutToolVersion(t, config.CaseDir)
			if stateLost {
				if err := os.Remove(statePath); err != nil {
					t.Fatal(err)
				}
			}

			live, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive() error = %v", err)
			}
			snapshot := live.Snapshot()
			if snapshot.Revision != 3 || snapshot.Lifecycle != "open" || !snapshot.Materialized ||
				snapshot.Result.InputLines != 5 || snapshot.Result.Diagnostics != 1 || len(snapshot.Sources) != 2 ||
				snapshot.Sources[0].Lines != 3 || snapshot.Sources[1].Lines != 2 {
				t.Fatalf("recovered snapshot = %#v", snapshot)
			}
			if got := readLiveFile(t, statePath); !bytes.Equal(got, writtenState) {
				t.Fatalf("recovered state.json:\n got: %s\nwant: %s", got, writtenState)
			}
			if got := metaWithoutToolVersion(t, config.CaseDir); !reflect.DeepEqual(got, writtenMeta) {
				t.Fatalf("recovered meta.json:\n got: %v\nwant: %v", got, writtenMeta)
			}
			report := readLiveFile(t, filepath.Join(config.CaseDir, importDiagnosticReportName))
			if want := concatenatedLiveDiagnostics(t, config.CaseDir); len(want) == 0 || !bytes.Equal(report, want) {
				t.Fatalf("diagnostics report:\n got: %q\nwant: %q", report, want)
			}
			want := []string{"alpha.jsonl:1", "alpha.jsonl:2", "alpha.jsonl:3", "beta.jsonl:1", "beta.jsonl:2"}
			if got := liveRecordNames(liveQueryableRecords(t, config.CaseDir)); !reflect.DeepEqual(got, want) {
				t.Fatalf("queryable records = %v, want %v", got, want)
			}
		})
	}
}

// The current release continues a case of inline ingestion batches with
// batches of its own and recovers the mixed case, also after a crash before
// the state of its newest batch was written. It then rebuilds the case
// without beta's scan, completely or interrupted after the batch swap, and
// seals it. The ingestion metadata of the case is always that of the newest
// checkpoint, and alpha's events keep their IDs.
func TestLiveCaseOfInlineIngestionBatchesContinuesRebuildsAndSeals(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		name := "rebuild completes"
		if interrupted {
			name = "rebuild interrupted after the swap"
		}
		t.Run(name, func(t *testing.T) {
			root, config := copyInlineIngestionCase(t)
			live, err := OpenLive(config)
			if err != nil {
				t.Fatal(err)
			}
			appendLiveLines(t, filepath.Join(root, "alpha.jsonl"), inlineIngestionRecord("alpha.jsonl", liveMessage))
			continued := inlineIngestionCheckpoint(t, root, "open", map[string]int64{"alpha.jsonl": 4, "beta.jsonl": 2})
			if snapshot, err := live.Apply(context.Background(), continued); err != nil || snapshot.Revision != 4 ||
				snapshot.Result.InputLines != 6 {
				t.Fatalf("Apply(continued) snapshot = %#v, error = %v", snapshot, err)
			}
			assertLiveIngestion(t, config.CaseDir, continued.Ingestion)
			reopened, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(mixed case) error = %v", err)
			}
			if snapshot := reopened.Snapshot(); snapshot.Revision != 4 || snapshot.Result.InputLines != 6 {
				t.Fatalf("recovered mixed snapshot = %#v", snapshot)
			}
			assertLiveIngestion(t, config.CaseDir, continued.Ingestion)

			appendLiveLines(t, filepath.Join(root, "beta.jsonl"), inlineIngestionRecord("beta.jsonl", liveTimedAssessment))
			crashed := inlineIngestionCheckpoint(t, root, "open", map[string]int64{"alpha.jsonl": 4, "beta.jsonl": 3})
			publishLiveBatchWithoutCheckpoint(t, reopened, crashed)
			recovered, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(after a crash before state.json) error = %v", err)
			}
			if snapshot := recovered.Snapshot(); snapshot.Revision != 5 || snapshot.Result.InputLines != 7 {
				t.Fatalf("snapshot recovered after a crash = %#v", snapshot)
			}
			assertLiveIngestion(t, config.CaseDir, crashed.Ingestion)
			records := liveQueryableRecords(t, config.CaseDir)

			alphaOnly := inlineIngestionCheckpoint(t, root, "open", map[string]int64{"alpha.jsonl": 4})
			rebuilt := recovered
			if interrupted {
				recovered.mu.Lock()
				_, journal, err := recovered.stageLiveRebuild(context.Background(), alphaOnly)
				recovered.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				stageRoot, backupDir, journalPath := liveRebuildPaths(config.CaseDir)
				if err := writeAtomicJSON(journalPath, journal, 0o600); err != nil {
					t.Fatal(err)
				}
				currentBatches := filepath.Join(config.CaseDir, "events", "batches")
				if err := os.Rename(currentBatches, backupDir); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(stageRoot, "events", "batches"), currentBatches); err != nil {
					t.Fatal(err)
				}
				if rebuilt, err = OpenLive(config); err != nil {
					t.Fatalf("OpenLive(interrupted rebuild) error = %v", err)
				}
			} else if _, err := recovered.Rebuild(context.Background(), alphaOnly); err != nil {
				t.Fatalf("Rebuild() error = %v", err)
			}
			if snapshot := rebuilt.Snapshot(); len(snapshot.Sources) != 1 || snapshot.Sources[0].Name != "alpha.jsonl" ||
				snapshot.Result.InputLines != 4 || snapshot.Result.Diagnostics != 0 {
				t.Fatalf("rebuilt snapshot = %#v", snapshot)
			}
			assertLiveIngestion(t, config.CaseDir, alphaOnly.Ingestion)
			for name, id := range liveQueryableRecords(t, config.CaseDir) {
				if !strings.HasPrefix(name, "alpha.jsonl:") || records[name] != id {
					t.Fatalf("rebuilt record %s has event ID %q, want alpha's %q", name, id, records[name])
				}
			}
			again, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(rebuilt case) error = %v", err)
			}
			if first, second := rebuilt.Snapshot(), again.Snapshot(); second.Revision != first.Revision ||
				!reflect.DeepEqual(second.Sources, first.Sources) || !reflect.DeepEqual(second.Result, first.Result) {
				t.Fatalf("recovery changed the rebuilt case:\nfirst: %#v\nagain: %#v", first, second)
			}
			assertLiveIngestion(t, config.CaseDir, alphaOnly.Ingestion)

			sealed := inlineIngestionCheckpoint(t, root, "finalizing", map[string]int64{"alpha.jsonl": 4})
			if result, err := again.Finalize(context.Background(), sealed); err != nil || result.InputLines != 4 {
				t.Fatalf("Finalize() result = %#v, error = %v", result, err)
			}
			published, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(sealed case) error = %v", err)
			}
			meta, err := timeline.LoadCaseMeta(config.CaseDir)
			if err != nil || meta.Ingestion == nil || meta.Ingestion.Lifecycle != "published" ||
				len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].ScanID != "scan-a" {
				t.Fatalf("sealed meta.json ingestion = %#v, error = %v", meta.Ingestion, err)
			}
			if snapshot := published.Snapshot(); snapshot.Lifecycle != "published" || snapshot.Result.InputLines != 4 {
				t.Fatalf("sealed snapshot = %#v", snapshot)
			}
		})
	}
}
