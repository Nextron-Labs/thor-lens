package importer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	liveUntimedAssessment = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","level":"Notice","module":"NamedPipe","scan_id":"scan-1"},"message":"Named pipe assessment","score":25,"subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\example"},"reasons":[]}`
	liveTimedAssessment   = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:34Z","hostname":"HOST1","level":"Info","module":"Files","scan_id":"scan-1"},"message":"File assessment","score":0,"subject":{"type":"file","path":"C:\\Temp\\timed.exe","file_times":{"modified":"2026-08-21T09:00:00Z"}},"reasons":[]}`
	liveMessage           = `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:35Z","hostname":"HOST1","level":"Info","module":"Startup","scan_id":"scan-1"},"message":"THOR started","fields":{}}`
)

func TestLiveCaseIsIncrementallyVisibleRecoversAndFinalizesWithoutReopen(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-case")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	sessionID := "session-live-1"
	live, err := OpenLive(LiveConfig{
		CaseName: "live-case", CaseDir: caseDir, SessionID: sessionID,
		LogTimezone: "UTC", MaxBatchBytes: 1 << 20,
	})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	if _, err := os.Lstat(caseDir); !os.IsNotExist(err) {
		t.Fatalf("empty live case was published before its first batch: %v", err)
	}
	if lifecycle := live.Lifecycle(); lifecycle != "open" {
		t.Fatalf("new live case lifecycle = %q, want open", lifecycle)
	}

	checkpoint := liveTestCheckpoint(t, sessionID, spool, 1, false, "open")
	first, err := live.Apply(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Apply(first) error = %v", err)
	}
	if !first.Materialized || !first.CaughtUp || first.Revision != 1 || first.Result.InputLines != 1 {
		t.Fatalf("first live snapshot = %#v", first)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	counts, err := engine.GetFilteredCounts("", "", "", "")
	if err != nil || counts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("first live query counts = %#v, error = %v", counts, err)
	}

	appendLiveLines(t, spool, liveTimedAssessment)
	checkpoint = liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	second, err := live.Apply(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Apply(second) error = %v", err)
	}
	if second.Revision != 2 || second.Result.InputLines != 2 || second.Result.TimelineRows != 2 {
		t.Fatalf("second live snapshot = %#v", second)
	}
	counts, err = engine.GetFilteredCounts("", "", "", "")
	if err != nil || counts.ObjectTypes["named pipe"] != 1 || counts.ObjectTypes["file"] != 1 {
		t.Fatalf("long-lived engine counts after append = %#v, error = %v", counts, err)
	}

	recovered, err := OpenLive(LiveConfig{
		CaseName: "live-case", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("OpenLive(recovery) error = %v", err)
	}
	duplicate, err := recovered.Apply(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Apply(duplicate checkpoint) error = %v", err)
	}
	if duplicate.Revision != 2 || !duplicate.CaughtUp || duplicate.Result.InputLines != 2 {
		t.Fatalf("duplicate checkpoint changed projection = %#v", duplicate)
	}

	checkpoint.Ingestion.Lifecycle = "finalizing"
	result, err := recovered.Finalize(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if result.InputLines != 2 || result.TimelineRows != 2 {
		t.Fatalf("Finalize() result = %#v", result)
	}
	if lifecycle := recovered.Lifecycle(); lifecycle != "published" || recovered.Snapshot().Lifecycle != lifecycle {
		t.Fatalf("finalized live case lifecycle = %q, snapshot %q; want published", lifecycle, recovered.Snapshot().Lifecycle)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.Ingestion == nil || meta.Ingestion.Lifecycle != "published" || meta.Ingestion.Finalization.Status != "published" {
		t.Fatalf("final live metadata ingestion = %#v", meta.Ingestion)
	}
	counts, err = engine.GetFilteredCounts("", "", "", "")
	if err != nil || counts.ObjectTypes["file"] != 1 || counts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("query changed during metadata-only finalization = %#v, error = %v", counts, err)
	}

	published, err := OpenLive(LiveConfig{
		CaseName: "live-case", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("OpenLive(published) error = %v", err)
	}
	if lifecycle := published.Lifecycle(); lifecycle != "published" {
		t.Fatalf("reopened published live case lifecycle = %q, want published", lifecycle)
	}
	retried, err := published.Finalize(context.Background(), checkpoint)
	if err != nil || retried.InputLines != 2 {
		t.Fatalf("idempotent Finalize() result = %#v, error = %v", retried, err)
	}
}

func TestLiveCaseRecoversBatchPublishedBeforeStateCheckpoint(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "crash-case")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment)
	sessionID := "session-crash"
	live, err := OpenLive(LiveConfig{CaseName: "crash-case", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	firstCheckpoint := liveTestCheckpoint(t, sessionID, spool, 1, false, "open")
	if _, err := live.Apply(context.Background(), firstCheckpoint); err != nil {
		t.Fatal(err)
	}

	appendLiveLines(t, spool, liveTimedAssessment)
	secondCheckpoint := liveTestCheckpoint(t, sessionID, spool, 2, false, "open")
	live.mu.Lock()
	planned, _, err := live.planRanges(secondCheckpoint)
	if err != nil {
		live.mu.Unlock()
		t.Fatal(err)
	}
	events, delta, diagnostics, ranges, err := live.normalizeRanges(context.Background(), planned)
	if err != nil {
		live.mu.Unlock()
		t.Fatal(err)
	}
	metadata := liveBatchMetadata{
		Version: liveProjectionVersion, SchemaVersion: liveSchemaVersion,
		SessionID: sessionID, CaseName: "crash-case", PreviousRevision: 1, Revision: 2,
		ImportTime: live.state.ImportTime, LogTimezone: live.state.LogTimezone,
		Ranges: ranges, Delta: delta, Ingestion: timeline.CloneIngestionMeta(secondCheckpoint.Ingestion),
	}
	metadata.BatchID, err = liveBatchID(metadata)
	if err != nil {
		live.mu.Unlock()
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(metadata)
	artifacts := map[string][]byte(nil)
	if len(diagnostics) > 0 {
		artifacts = map[string][]byte{"diagnostics.jsonl": diagnostics}
	}
	_, err = storage.WriteLiveBatch(
		filepath.Join(caseDir, "events"), filepath.Join(caseDir, ".live", "staging"),
		metadata.BatchID, encoded, events, artifacts,
	)
	live.mu.Unlock()
	if err != nil {
		t.Fatalf("publish simulated crash-window batch: %v", err)
	}

	recovered, err := OpenLive(LiveConfig{CaseName: "crash-case", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatalf("OpenLive(after crash window) error = %v", err)
	}
	snapshot := recovered.Snapshot()
	if snapshot.Revision != 2 || snapshot.Result.InputLines != 2 || snapshot.ProjectedBytes != fileSize(t, spool) {
		t.Fatalf("recovered snapshot = %#v", snapshot)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || meta.InputLines != 2 {
		t.Fatalf("repaired meta = %#v, error = %v", meta, err)
	}
}

func TestLiveCaseAggregateAccountingMatchesWholeFileImporter(t *testing.T) {
	root := t.TempDir()
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveMessage, liveUntimedAssessment, liveTimedAssessment)
	immutableDir := filepath.Join(root, "immutable")
	whole, err := Run(Config{
		LogPaths: []string{spool}, CaseName: "immutable", CaseDir: immutableDir,
		EventsDir: filepath.Join(immutableDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	liveDir := filepath.Join(root, "live")
	live, err := OpenLive(LiveConfig{CaseName: "live", CaseDir: liveDir, SessionID: "session-parity", LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveTestCheckpoint(t, "session-parity", spool, 3, false, "finalizing")
	liveResult, err := live.Finalize(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Live Finalize() error = %v", err)
	}
	assertLiveResultParity(t, whole, liveResult)

	immutableMeta, err := timeline.LoadCaseMeta(immutableDir)
	if err != nil {
		t.Fatal(err)
	}
	liveMeta, err := timeline.LoadCaseMeta(liveDir)
	if err != nil {
		t.Fatal(err)
	}
	if immutableMeta.TimelineRows != liveMeta.TimelineRows || immutableMeta.UntimedRows != liveMeta.UntimedRows ||
		immutableMeta.SourceRecords != liveMeta.SourceRecords || !reflect.DeepEqual(immutableMeta.ObjectTypeCounts, liveMeta.ObjectTypeCounts) ||
		!reflect.DeepEqual(immutableMeta.TimeBasisCounts, liveMeta.TimeBasisCounts) {
		t.Fatalf("metadata mismatch: immutable=%#v live=%#v", immutableMeta, liveMeta)
	}
}

func liveTestCheckpoint(t *testing.T, sessionID, path string, records int64, fallback bool, lifecycle string) LiveCheckpoint {
	t.Helper()
	bytes := fileSize(t, path)
	now := time.Now().UTC()
	return LiveCheckpoint{
		SessionID: sessionID,
		Sources: []LiveSource{{
			Name: filepath.Base(path), Path: path, CommittedBytes: bytes,
			CommittedRecords: records, Fallback: fallback,
		}},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: lifecycle,
			Records: records, Bytes: bytes, LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: lifecycle},
		},
	}
}

func writeLiveLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if _, err := file.WriteString(line + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func appendLiveLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if _, err := file.WriteString(line + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func assertLiveResultParity(t *testing.T, whole, live *Result) {
	t.Helper()
	if whole.InputLines != live.InputLines || whole.InputBytes != live.InputBytes ||
		whole.NormalizedLines != live.NormalizedLines || whole.FallbackLines != live.FallbackLines ||
		whole.TimelineRows != live.TimelineRows || whole.UntimedRows != live.UntimedRows ||
		whole.SourceRecords != live.SourceRecords || whole.TimelineTimedRows != live.TimelineTimedRows ||
		whole.ObservationOnlyRows != live.ObservationOnlyRows || whole.FullyUntimedRows != live.FullyUntimedRows ||
		whole.AssessmentSourceRecords != live.AssessmentSourceRecords || whole.TimedAssessmentRecords != live.TimedAssessmentRecords ||
		whole.DetectionBearingSourceRecords != live.DetectionBearingSourceRecords || whole.Diagnostics != live.Diagnostics ||
		!reflect.DeepEqual(whole.SourceObjectTypeCounts, live.SourceObjectTypeCounts) ||
		!reflect.DeepEqual(whole.TimeBasisCounts, live.TimeBasisCounts) || !reflect.DeepEqual(whole.RecordKindCounts, live.RecordKindCounts) {
		t.Fatalf("whole/live result mismatch:\nwhole=%#v\nlive=%#v", whole, live)
	}
}
