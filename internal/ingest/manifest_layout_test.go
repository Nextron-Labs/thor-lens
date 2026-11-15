package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A group checkpoint writes what changed since the previous one: the scans a
// session received earlier and that changed no more are not written again, so
// the bytes a checkpoint writes stay the same however many scans came before.
func TestCheckpointBytesDoNotGrowWithOldScans(t *testing.T) {
	// One changed scan, the manifest's own fields and a little slack: far
	// less than the state of the 2,000 old scans.
	const bound = 16 << 10
	for _, scans := range []int{100, 2000} {
		receiver := openReceiverWithScans(t, scans, true)
		receiver.stopFlushLoop()
		receiver.mu.Lock()
		err := saveManifest(receiver.sessionDir, receiver.state)
		receiver.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		before := sessionStateFiles(t, receiver.sessionDir)
		receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST00000", "scan00000", "again", `{}`)))
		receiver.mu.Lock()
		err = receiver.flushLocked()
		receiver.mu.Unlock()
		if err != nil {
			t.Fatalf("checkpoint: %v", err)
		}
		written := checkpointWrittenBytes(before, sessionStateFiles(t, receiver.sessionDir))
		if written > bound {
			t.Errorf("with %d earlier scans one record's checkpoint wrote %d bytes, want at most %d", scans, written, bound)
		}
		if checkpoint, err := receiver.CommittedCheckpoint(); err != nil || len(checkpoint.Summary.Scans) != scans || checkpoint.Summary.Records != int64(scans)+1 {
			t.Errorf("committed checkpoint with %d earlier scans: %d scans, %d records, %v; want %d scans and %d records",
				scans, len(checkpoint.Summary.Scans), checkpoint.Summary.Records, err, scans, scans+1)
		}
	}
}

// Once the scan log has grown to twice its last compaction and the slack, the
// next checkpoint writes every identity to a new log. The old log is removed
// once a manifest that names the new one is in place, and the session reads
// and reopens the same state.
func TestScanLogCompactionReplacesTheLog(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "compaction", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.stopFlushLoop()
	for _, hostname := range []string{"HOST-A", "HOST-B"} {
		receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", hostname, "scan", "started", `{}`)))
	}
	receiver.mu.Lock()
	err = receiver.flushLocked()
	old := *receiver.state.ScanLog
	// The log as long as a compaction allows: the next change compacts it.
	receiver.state.ScanLog.Bytes = 2*old.Base + scanLogSlack
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}

	receiver.processFrame([]byte(v3Record("THOR assessment", "Notice", "Files", "HOST-A", "scan", "found", `{}`)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	compacted := *receiver.state.ScanLog
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint that compacts: %v", err)
	}
	if compacted.File == old.File || compacted.Bytes != compacted.Base {
		t.Fatalf("scan log after compaction = %+v, before %+v; want a new log holding its first write only", compacted, old)
	}
	if _, err := os.Lstat(filepath.Join(receiver.sessionDir, old.File)); !os.IsNotExist(err) {
		t.Errorf("the replaced scan log is still there: %v", err)
	}
	checkpoint, err := receiver.CommittedCheckpoint()
	if err != nil || checkpoint.Summary.Records != 3 || len(checkpoint.Summary.Scans) != 2 {
		t.Fatalf("committed checkpoint after compaction: %d records, %d scans, %v; want 3 and 2",
			checkpoint.Summary.Records, len(checkpoint.Summary.Scans), err)
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if snapshot := reopened.Snapshot(); snapshot.Records != 3 || len(snapshot.Scans) != 2 || snapshot.Health != HealthHealthy {
		t.Errorf("reopened: %d records, %d scans, health %s; want 3, 2, healthy", snapshot.Records, len(snapshot.Scans), snapshot.Health)
	}
}

// sessionStateFiles returns the size of each file in a session directory
// that holds receiver state: everything but the lock, the spools and the
// diagnostics.
func sessionStateFiles(t *testing.T, sessionDir string) map[string]int64 {
	t.Helper()
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		t.Fatal(err)
	}
	sizes := make(map[string]int64)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == sessionLockFileName || name == diagnosticFileName {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		sizes[name] = info.Size()
	}
	return sizes
}

// checkpointWrittenBytes is what a checkpoint wrote between the state files
// before and after it: the whole manifest, which is replaced, and what every
// other state file gained.
func checkpointWrittenBytes(before, after map[string]int64) int64 {
	var written int64
	for name, size := range after {
		if name == manifestFileName {
			written += size
		} else if grown := size - before[name]; grown > 0 {
			written += grown
		}
	}
	return written
}

// A session that a receiver of the single-file layout (manifest version 1)
// left open resumes: it receives, its manifest is upgraded to the current
// layout, and it can be sealed.
func TestVersionOneSessionResumesAndSeals(t *testing.T) {
	casesDir := t.TempDir()
	sessionDir := filepath.Join(casesDir, ".incoming", "golden-case")
	if err := os.MkdirAll(filepath.Join(sessionDir, "sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, manifestFileName), []byte(goldenMinimalManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	// The 300 bytes the golden manifest committed for its one spool.
	record := v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)
	spool := record + strings.Repeat(" ", 299-len(record)) + "\n"
	if err := os.WriteFile(filepath.Join(sessionDir, "sources", "HOST-A_scan-a_00aa.jsonl"), []byte(spool), 0o600); err != nil {
		t.Fatal(err)
	}
	var sealed FinalizeRequest
	cfg := Config{
		CasesDir: casesDir, CaseName: "golden-case", ListenAddress: "127.0.0.1:0",
		Finalize: func(_ context.Context, request FinalizeRequest) error {
			sealed = request
			return nil
		},
	}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open a version-1 session: %v", err)
	}
	defer receiver.Close()
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Records != 1 || scanByID(snapshot, "scan-a") == nil {
		t.Fatalf("resumed: lifecycle=%s records=%d scans=%v, want open with the one record", snapshot.Lifecycle, snapshot.Records, snapshot.Scans)
	}
	if disk := readManifest(t, sessionDir); disk.Version != 2 {
		t.Errorf("manifest version after Open = %d, want the upgrade to 2", disk.Version)
	}
	receiver.processFrame([]byte(v3Record("THOR assessment", "Notice", "Files", "HOST-A", "scan-a", "found", `{}`)))
	if err := receiver.Finalize(context.Background(), true); err != nil {
		t.Fatalf("seal the resumed session: %v", err)
	}
	if sealed.IngestionSummary.Records != 2 || len(sealed.IngestionSummary.Scans) != 1 || sealed.IngestionSummary.Scans[0].Records != 2 {
		t.Errorf("sealed summary: records=%d scans=%v, want 2 records in the one scan", sealed.IngestionSummary.Records, sealed.IngestionSummary.Scans)
	}
	if disk := readManifest(t, sessionDir); disk.Version != 2 || disk.Lifecycle != LifecyclePublished || disk.Records != 2 {
		t.Errorf("manifest after the seal: version=%d lifecycle=%s records=%d, want version 2, published, 2 records",
			disk.Version, disk.Lifecycle, disk.Records)
	}
}
