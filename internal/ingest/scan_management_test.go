package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanLifecycleMetadataAndOpaqueRefSurviveV1Recovery(t *testing.T) {
	casesDir := t.TempDir()
	cfg := Config{CasesDir: casesDir, CaseName: "lifecycle", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "HOST", "scan", "lock failed", `{}`)))
	snapshot := receiver.Snapshot()
	if len(snapshot.Scans) != 1 {
		t.Fatalf("scans = %#v", snapshot.Scans)
	}
	scan := snapshot.Scans[0]
	if !strings.HasPrefix(scan.ScanRef, "scan-") || strings.Contains(strings.ToLower(scan.ScanRef), "host") ||
		strings.Contains(strings.ToLower(scan.ScanRef), "scan\x00") {
		t.Fatalf("scan ref is not opaque: %q", scan.ScanRef)
	}
	wantTime := time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC)
	if scan.StartupObservedAt == nil || !scan.StartupObservedAt.Equal(wantTime) ||
		scan.StartupTimeBasis != ScanTimeBasisTHORStartupRecord {
		t.Fatalf("startup evidence = %#v", scan)
	}
	if scan.LastErrorMessage != "lock failed" || scan.LastErrorAt == nil || !scan.LastErrorAt.Equal(wantTime) ||
		scan.LastErrorTimeBasis != ScanTimeBasisTHORRecord {
		t.Fatalf("error evidence = %#v", scan)
	}
	firstRef := scan.ScanRef
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Simulate a manifest written by the additive v1 schema before scan refs
	// and tombstones existed: one file that holds the scans. Reopening must
	// derive and persist the same ref, in the scan log of the upgrade.
	sessionDir := filepath.Join(casesDir, ".incoming", "lifecycle")
	manifestPath := filepath.Join(sessionDir, manifestFileName)
	singleFile := readManifest(t, sessionDir)
	singleFile.Version, singleFile.ScanLog = manifestVersionSingleFile, nil
	data, err := json.Marshal(singleFile)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]any
	if err := json.Unmarshal(data, &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "removed_scans")
	for _, raw := range legacy["scans"].(map[string]any) {
		delete(raw.(map[string]any), "scan_ref")
	}
	data, err = json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("recover legacy v1 manifest: %v", err)
	}
	defer recovered.Close()
	recoveredSnapshot := recovered.Snapshot()
	if len(recoveredSnapshot.Scans) != 1 || recoveredSnapshot.Scans[0].ScanRef != firstRef {
		t.Fatalf("recovered scan refs = %#v, want %q", recoveredSnapshot.Scans, firstRef)
	}
	upgraded := readManifest(t, sessionDir)
	scanLog := readSessionFile(t, filepath.Join(sessionDir, upgraded.ScanLog.File))
	if upgraded.Version != manifestVersion || !strings.Contains(string(scanLog), firstRef) {
		t.Fatalf("upgraded manifest version %d with scan log %s, want version %d with ref %q",
			upgraded.Version, scanLog, manifestVersion, firstRef)
	}
}

func TestScanConnectionIdentityTracksMixedConnectionsAndReconnects(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "connections", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	first := dialReceiver(t, receiver)
	fmt.Fprintln(first, v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`))
	fmt.Fprintln(first, v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`))
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 2 && scanConnections(snapshot, "scan-a") == 1 && scanConnections(snapshot, "scan-b") == 1
	})
	if !scanConnected(snapshot, "scan-a") || !scanConnected(snapshot, "scan-b") {
		t.Fatalf("mixed connection snapshot = %#v", snapshot.Scans)
	}
	refA := scanRefByID(t, snapshot, "scan-a")
	if _, err := removeScan(receiver, refA); !errors.Is(err, ErrScanConnected) {
		t.Fatalf("removeScan connected error = %v", err)
	}

	second := dialReceiver(t, receiver)
	fmt.Fprintln(second, v3Record("THOR assessment", "Notice", "Files", "HOST-A", "scan-a", "more", `{}`))
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 3 && scanConnections(snapshot, "scan-a") == 2 && scanConnections(snapshot, "scan-b") == 1
	})
	_ = first.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return scanConnections(snapshot, "scan-a") == 1 && scanConnections(snapshot, "scan-b") == 0
	})
	_ = second.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return !scanConnected(snapshot, "scan-a") && !scanConnected(snapshot, "scan-b") && snapshot.ActiveConnections == 0
	})
}

func TestRemoveScanFiltersCheckpointTombstonesReconnectAndDiscardsSource(t *testing.T) {
	casesDir := t.TempDir()
	cfg := Config{CasesDir: casesDir, CaseName: "remove", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "HOST-A", "scan-a", "failed", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
	refA := scanRefByID(t, receiver.Snapshot(), "scan-a")
	preview, err := receiver.PreviewScanRemoval(refA)
	if err != nil || preview.Records != 2 || preview.Connected || preview.Source.Path == "" {
		t.Fatalf("preview = %#v, error=%v", preview, err)
	}
	removal, err := removeScan(receiver, refA)
	if err != nil {
		t.Fatalf("removeScan: %v", err)
	}
	if removal.RemovedAt == nil {
		t.Fatalf("removal = %#v", removal)
	}
	if _, err := os.Stat(removal.Source.Path); err != nil {
		t.Fatalf("retained removal source: %v", err)
	}
	snapshot := receiver.Snapshot()
	if snapshot.Records != 1 || snapshot.IdentifiedScans != 1 || scanByID(snapshot, "scan-a") != nil {
		t.Fatalf("filtered snapshot = %#v", snapshot)
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatalf("CommittedCheckpoint: %v", err)
	}
	if checkpoint.Summary.Records != 1 || len(checkpoint.Sources) != 1 || checkpoint.Sources[0].ScanID != "scan-b" {
		t.Fatalf("filtered checkpoint = %#v", checkpoint)
	}

	// Any later frame bearing the removed identity is dropped before it can
	// recreate a source or scan, and makes rollback intentionally impossible.
	receiver.processFrame([]byte(v3Record("THOR assessment", "Alert", "Files", "HOST-A", "scan-a", "late", `{}`)))
	if got := receiver.Snapshot(); got.Records != 1 || scanByID(got, "scan-a") != nil {
		t.Fatalf("tombstoned frame recreated scan: %#v", got)
	}
	if err := receiver.RestoreScans([]ScanRemoval{removal}); !errors.Is(err, ErrScanRemovalConflict) {
		t.Fatalf("RestoreScans after ignored frame error = %v", err)
	}
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("recover tombstone: %v", err)
	}
	recovered.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "reconnect", `{}`)))
	if got := recovered.Snapshot(); got.Records != 1 || scanByID(got, "scan-a") != nil {
		t.Fatalf("recovered tombstone did not suppress reconnect: %#v", got)
	}
	if err := recovered.DiscardRemovedScanSources([]string{refA}); err != nil {
		t.Fatalf("DiscardRemovedScanSources: %v", err)
	}
	if _, err := os.Stat(removal.Source.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discarded source stat error = %v", err)
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}

	again, err := Open(cfg)
	if err != nil {
		t.Fatalf("recover discarded tombstone: %v", err)
	}
	defer again.Close()
	again.processFrame([]byte(v3Record("THOR assessment", "Alert", "Files", "HOST-A", "scan-a", "later", `{}`)))
	if got := again.Snapshot(); got.Records != 1 || scanByID(got, "scan-a") != nil {
		t.Fatalf("discarded tombstone did not survive recovery: %#v", got)
	}
}

func TestRestoreScanReinstatesExactCommittedSource(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "restore", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR assessment", "Warning", "Files", "HOST", "scan", "finding", `{}`)))
	before := receiver.Snapshot()
	ref := scanRefByID(t, before, "scan")
	removal, err := removeScan(receiver, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := receiver.RestoreScans([]ScanRemoval{removal}); err != nil {
		t.Fatalf("RestoreScans: %v", err)
	}
	after := receiver.Snapshot()
	if after.Records != before.Records || after.Bytes != before.Bytes || len(after.Scans) != 1 || after.Scans[0].ScanRef != ref {
		t.Fatalf("restored snapshot = %#v, before %#v", after, before)
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil || len(checkpoint.Sources) != 1 || checkpoint.Sources[0].Bytes != removal.Source.Bytes {
		t.Fatalf("restored checkpoint = %#v, error=%v", checkpoint, err)
	}
}

func TestBatchScanRemovalChecksEveryVersionBeforeMutatingAndRestoresAtomically(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "batch-remove", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "HOST-A", "scan-a", "failed", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Error", "Init", "HOST-B", "scan-b", "failed", `{}`)))
	before := receiver.Snapshot()
	previewA, err := receiver.PreviewScanRemoval(scanRefByID(t, before, "scan-a"))
	if err != nil {
		t.Fatal(err)
	}
	previewB, err := receiver.PreviewScanRemoval(scanRefByID(t, before, "scan-b"))
	if err != nil {
		t.Fatal(err)
	}
	staleB := previewB
	staleB.Records++
	if _, err := receiver.RemoveScansIfUnchanged([]ScanRemoval{previewA, staleB}); !errors.Is(err, ErrScanRemovalConflict) {
		t.Fatalf("stale batch removal error = %v", err)
	}
	afterRejected := receiver.Snapshot()
	if afterRejected.Records != before.Records || len(afterRejected.Scans) != 2 ||
		scanByID(afterRejected, "scan-a") == nil || scanByID(afterRejected, "scan-b") == nil {
		t.Fatalf("stale batch partially mutated receiver = %#v", afterRejected)
	}

	removed, err := receiver.RemoveScansIfUnchanged([]ScanRemoval{previewA, previewB})
	if err != nil {
		t.Fatalf("RemoveScansIfUnchanged: %v", err)
	}
	if len(removed) != 2 || receiver.Snapshot().Records != 0 || len(receiver.Snapshot().Scans) != 0 {
		t.Fatalf("batch removal result=%#v snapshot=%#v", removed, receiver.Snapshot())
	}
	if err := receiver.RestoreScans(removed); err != nil {
		t.Fatalf("RestoreScans: %v", err)
	}
	afterRestore := receiver.Snapshot()
	if afterRestore.Records != before.Records || len(afterRestore.Scans) != 2 ||
		scanByID(afterRestore, "scan-a") == nil || scanByID(afterRestore, "scan-b") == nil {
		t.Fatalf("batch restore = %#v, before=%#v", afterRestore, before)
	}
}

func TestRemoveScanAllowsDisconnectedCompleteScanAndUpdatesCheckpoint(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "guards", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range completeScan("HOST-A", "complete-a") {
		receiver.processFrame([]byte(record))
	}
	for _, record := range completeScan("HOST-B", "complete-b") {
		receiver.processFrame([]byte(record))
	}
	before := receiver.Snapshot()
	if before.Records != 10 || before.IdentifiedScans != 2 || before.ReportedCompleteScans != 2 ||
		before.PopulationEligibleScans != 2 || before.Completeness != CompletenessReportedComplete {
		t.Fatalf("snapshot before completed scan removal = %#v", before)
	}

	refA := scanRefByID(t, before, "complete-a")
	removal, err := removeScan(receiver, refA)
	if err != nil {
		t.Fatalf("removeScan completed scan: %v", err)
	}
	if !removal.FinishObserved || removal.RemovedAt == nil {
		t.Fatalf("completed scan removal = %#v", removal)
	}
	after := receiver.Snapshot()
	if after.Records != 5 || after.IdentifiedScans != 1 || after.ReportedCompleteScans != 1 ||
		after.PopulationEligibleScans != 1 || after.Completeness != CompletenessReportedComplete ||
		scanByID(after, "complete-a") != nil || scanByID(after, "complete-b") == nil {
		t.Fatalf("snapshot after completed scan removal = %#v", after)
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil {
		t.Fatalf("CommittedCheckpoint after completed scan removal: %v", err)
	}
	if checkpoint.Summary.Records != 5 || checkpoint.Summary.ReportedCompleteScans != 1 ||
		checkpoint.Summary.PopulationEligibleScans != 1 || len(checkpoint.Sources) != 1 ||
		checkpoint.Sources[0].Hostname != "HOST-B" || checkpoint.Sources[0].ScanID != "complete-b" {
		t.Fatalf("checkpoint after completed scan removal = %#v", checkpoint)
	}

	// A retransmission of a deliberately removed completed scan must not
	// resurrect its evidence or change the completed population.
	receiver.processFrame([]byte(completeScan("HOST-A", "complete-a")[0]))
	replayed := receiver.Snapshot()
	if replayed.Records != 5 || replayed.IdentifiedScans != 1 || replayed.ReportedCompleteScans != 1 ||
		scanByID(replayed, "complete-a") != nil {
		t.Fatalf("tombstoned completed scan was recreated: %#v", replayed)
	}
	if err := receiver.DiscardRemovedScanSources([]string{refA}); err != nil {
		t.Fatalf("DiscardRemovedScanSources completed scan: %v", err)
	}
	if _, err := os.Stat(removal.Source.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discarded completed source stat error = %v", err)
	}
	if _, err := removeScan(receiver, "scan-does-not-exist"); !errors.Is(err, ErrScanNotFound) {
		t.Fatalf("missing removal error = %v", err)
	}
	refB := scanRefByID(t, receiver.Snapshot(), "complete-b")
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.PreviewScanRemoval(refB); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed preview error = %v", err)
	}
}

func TestRemoveScanRejectsConnectedCompleteScan(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "connected-complete", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	connection := dialReceiver(t, receiver)
	for _, record := range completeScan("HOST", "complete") {
		if _, err := fmt.Fprintln(connection, record); err != nil {
			t.Fatalf("write completed scan: %v", err)
		}
	}
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 5 && snapshot.ReportedCompleteScans == 1 && snapshot.ActiveConnections == 1
	})
	ref := scanRefByID(t, snapshot, "complete")
	if _, err := removeScan(receiver, ref); !errors.Is(err, ErrScanConnected) {
		t.Fatalf("connected completed removal error = %v", err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 0 })
	removal, err := removeScan(receiver, ref)
	if err != nil {
		t.Fatalf("removeScan after completed sender disconnected: %v", err)
	}
	if err := receiver.DiscardRemovedScanSources([]string{removal.ScanRef}); err != nil {
		t.Fatalf("DiscardRemovedScanSources: %v", err)
	}
}

// removeScan removes one scan as the server does: it previews the removal
// and removes exactly the previewed version.
func removeScan(receiver *Receiver, scanRef string) (ScanRemoval, error) {
	preview, err := receiver.PreviewScanRemoval(scanRef)
	if err != nil {
		return ScanRemoval{}, err
	}
	removed, err := receiver.RemoveScansIfUnchanged([]ScanRemoval{preview})
	if err != nil {
		return ScanRemoval{}, err
	}
	return removed[0], nil
}

func scanByID(snapshot Snapshot, scanID string) *ScanSummary {
	for index := range snapshot.Scans {
		if snapshot.Scans[index].ScanID == scanID {
			return &snapshot.Scans[index]
		}
	}
	return nil
}

func scanRefByID(t *testing.T, snapshot Snapshot, scanID string) string {
	t.Helper()
	scan := scanByID(snapshot, scanID)
	if scan == nil || scan.ScanRef == "" {
		t.Fatalf("scan %q not found in %#v", scanID, snapshot.Scans)
	}
	return scan.ScanRef
}

func scanConnections(snapshot Snapshot, scanID string) int {
	if scan := scanByID(snapshot, scanID); scan != nil {
		return scan.ActiveConnections
	}
	return -1
}

func scanConnected(snapshot Snapshot, scanID string) bool {
	if scan := scanByID(snapshot, scanID); scan != nil {
		return scan.Connected
	}
	return false
}
