package ingest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A record of a scan past the scan limit of its connection or of the session
// is refused: it is kept as a receiver diagnostic and counted, and the session
// is degraded. The refusal is not sticky: the scan that one connection could
// not add, another connection can, while the session has room.
func TestScanLimitsRefuseAndCountRecords(t *testing.T) {
	cfg := Config{
		CasesDir: t.TempDir(), CaseName: "scan-limits", ListenAddress: "127.0.0.1:0",
		MaxScans: 3, MaxScansPerConnection: 2,
	}
	receiver, cancel, serveDone := startTestReceiver(t, cfg)
	first := dialReceiver(t, receiver)
	for _, scanID := range []string{"scan-1", "scan-2", "scan-3"} {
		fmt.Fprintln(first, v3Record("THOR message", "Info", "Startup", "HOST", scanID, "started", `{}`))
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records+snapshot.Rejected == 3 })
	second := dialReceiver(t, receiver)
	fmt.Fprintln(second, v3Record("THOR message", "Info", "Startup", "HOST", "scan-3", "started", `{}`))
	fmt.Fprintln(second, v3Record("THOR message", "Info", "Startup", "HOST", "scan-4", "started", `{}`))
	fmt.Fprintln(second, v3Record("THOR assessment", "Notice", "Files", "HOST", "scan-1", "found", `{}`))
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records+snapshot.Rejected == 6 })
	_ = first.Close()
	_ = second.Close()
	if snapshot.Records != 4 || snapshot.Rejected != 2 || snapshot.IdentifiedScans != 3 || scanByID(snapshot, "scan-4") != nil ||
		snapshot.Health != HealthDegraded {
		t.Errorf("records=%d rejected=%d scans=%d health=%s, want 4 records of 3 scans, 2 refused, degraded",
			snapshot.Records, snapshot.Rejected, snapshot.IdentifiedScans, snapshot.Health)
	}
	if limits := snapshot.Limits; limits.RefusedRecords != 2 || limits.MaxScans != 3 || limits.MaxScansPerConnection != 2 {
		t.Errorf("limits = %+v, want 2 refused records of the limits 3 and 2", limits)
	}
	cancel()
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-serveDone
	diagnostics, err := os.ReadFile(filepath.Join(receiver.sessionDir, diagnosticFileName))
	if err != nil || strings.Count(string(diagnostics), "scan limit") != 2 {
		t.Errorf("diagnostics = %q, %v; want the 2 refused records with their reason", diagnostics, err)
	}
	reopened, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if limits := reopened.Snapshot().Limits; limits.RefusedRecords != 2 {
		t.Errorf("refused records after a restart = %d, want 2", limits.RefusedRecords)
	}
}

// Past the diagnostics limit a rejected frame is counted as before, and in
// the unstored diagnostics, but its bytes are not kept.
func TestDiagnosticsPastTheLimitAreCountedNotStored(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "diagnostic-limit", ListenAddress: "127.0.0.1:0", MaxDiagnosticBytes: 4096}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = receiver.Close() })
	const frames = 20
	for index := range frames {
		receiver.processFrame([]byte(fmt.Sprintf("not a THOR record %d %s", index, strings.Repeat("x", 300))))
	}
	snapshot := receiver.Snapshot()
	var stored *SourceSummary
	for index := range snapshot.Sources {
		if snapshot.Sources[index].Name == diagnosticFileName {
			stored = &snapshot.Sources[index]
		}
	}
	if stored == nil || stored.Bytes > 4096 || stored.Records+snapshot.Limits.UnstoredDiagnostics != frames ||
		snapshot.Limits.UnstoredDiagnostics == 0 || snapshot.Rejected != frames {
		t.Fatalf("stored=%+v rejected=%d limits=%+v, want at most 4096 stored bytes and the rest of %d frames counted unstored",
			stored, snapshot.Rejected, snapshot.Limits, frames)
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if after := reopened.Snapshot(); after.Rejected != frames || after.Limits.UnstoredDiagnostics != snapshot.Limits.UnstoredDiagnostics {
		t.Errorf("after a restart rejected=%d unstored=%d, want %d and %d",
			after.Rejected, after.Limits.UnstoredDiagnostics, frames, snapshot.Limits.UnstoredDiagnostics)
	}
}

// Below the free-space low-water mark receipt pauses: senders stay connected
// and their records wait. Once the volume has room again, receipt resumes by
// itself and every record arrives.
func TestReceiptPausesBelowTheLowWaterMarkAndResumes(t *testing.T) {
	var free atomic.Uint64
	free.Store(1 << 40)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "low-water", ListenAddress: "127.0.0.1:0",
		MinFreeBytes: 1 << 20, FreeSpace: func(string) (uint64, error) { return free.Load(), nil },
	})
	defer func() { cancel(); _ = receiver.Close(); <-serveDone }()
	sender := dialReceiver(t, receiver)
	defer sender.Close()
	fmt.Fprintln(sender, v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`))
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 })

	free.Store(4096)
	paused := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Limits.Paused })
	if !strings.Contains(paused.Limits.PauseReason, "free") {
		t.Errorf("pause reason = %q, want one about free space", paused.Limits.PauseReason)
	}
	for index := range 5 {
		fmt.Fprintln(sender, v3Record("THOR assessment", "Notice", "Files", "HOST", "scan", fmt.Sprintf("held %d", index), `{}`))
	}
	time.Sleep(5 * checkpointInterval)
	if snapshot := receiver.Snapshot(); snapshot.Records != 1 || snapshot.Rejected != 0 || snapshot.ActiveConnections != 1 {
		t.Errorf("while paused: records=%d rejected=%d connections=%d, want the records held on the open connection",
			snapshot.Records, snapshot.Rejected, snapshot.ActiveConnections)
	}

	free.Store(1 << 40)
	resumed := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 6 })
	if resumed.Limits.Paused || resumed.Rejected != 0 {
		t.Errorf("after resuming: limits=%+v rejected=%d, want receipt resumed with nothing lost", resumed.Limits, resumed.Rejected)
	}
}

// A spool write that finds the disk full pauses receipt as well, until the
// volume has room for the frames that may be in progress. A receiver that
// cannot read the free space cannot tell when that is, and stops receipt as
// for any other write failure instead.
func TestFullDiskPausesReceiptUntilThereIsRoom(t *testing.T) {
	var free atomic.Uint64
	receiver, err := Open(Config{
		CasesDir: t.TempDir(), CaseName: "disk-full", ListenAddress: "127.0.0.1:0",
		FreeSpace: func(string) (uint64, error) { return free.Load(), nil },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	receiver.mu.Lock()
	paused := receiver.noSpaceLocked()
	receiver.mu.Unlock()
	if limits := receiver.Snapshot().Limits; !paused || !limits.Paused || !strings.Contains(limits.PauseReason, "full") {
		t.Fatalf("after a full disk: paused=%t limits=%+v, want receipt paused for the full disk", paused, limits)
	}
	free.Store(1 << 20)
	receiver.checkSpace()
	if limits := receiver.Snapshot().Limits; !limits.Paused {
		t.Errorf("with 1 MiB free: limits=%+v, want receipt still paused", limits)
	}
	free.Store(1 << 40)
	receiver.checkSpace()
	if limits := receiver.Snapshot().Limits; limits.Paused || limits.PauseReason != "" {
		t.Errorf("with room again: limits=%+v, want receipt resumed", limits)
	}

	unread, err := Open(Config{CasesDir: t.TempDir(), CaseName: "disk-full", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer unread.Close()
	unread.mu.Lock()
	paused = unread.noSpaceLocked()
	unread.mu.Unlock()
	if paused || unread.Snapshot().Limits.Paused {
		t.Errorf("without FreeSpace a full disk paused receipt, want the caller to stop it")
	}
}

// At the session's byte limit receipt pauses as well. Removing a scan makes
// room, and receipt resumes by itself.
func TestReceiptPausesAtTheSessionLimitAndResumesWhenAScanIsRemoved(t *testing.T) {
	record := func(scanID, message string) string {
		return v3Record("THOR assessment", "Notice", "Files", "HOST", scanID, message, `{}`)
	}
	// Every record has the same size. The limit lets 7 of them in: the 3 of
	// scan-a, and 4 of scan-b's 6 until scan-a is removed.
	size := int64(len(record("scan-a", "record 0")) + 1)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "session-limit", ListenAddress: "127.0.0.1:0", MaxSessionBytes: 7 * size,
	})
	defer func() { cancel(); _ = receiver.Close(); <-serveDone }()
	old := dialReceiver(t, receiver)
	for index := range 3 {
		fmt.Fprintln(old, record("scan-a", fmt.Sprintf("record %d", index)))
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 3 })
	_ = old.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 0 })

	sender := dialReceiver(t, receiver)
	defer sender.Close()
	for index := range 6 {
		fmt.Fprintln(sender, record("scan-b", fmt.Sprintf("record %d", index)))
	}
	paused := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Limits.Paused && snapshot.Records == 7 })
	if !strings.Contains(paused.Limits.PauseReason, "limit") || paused.Limits.MaxSessionBytes != 7*size {
		t.Errorf("paused: limits=%+v, want a pause at the session's byte limit", paused.Limits)
	}
	time.Sleep(5 * checkpointInterval)
	if snapshot := receiver.Snapshot(); snapshot.Records != 7 {
		t.Errorf("while paused: records=%d, want the other records held", snapshot.Records)
	}

	if _, err := removeScan(receiver, scanRefByID(t, paused, "scan-a")); err != nil {
		t.Fatalf("remove scan-a: %v", err)
	}
	resumed := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 6 && !snapshot.Limits.Paused })
	if scan := scanByID(resumed, "scan-b"); scan == nil || scan.Records != 6 || resumed.Rejected != 0 {
		t.Errorf("after removing scan-a: scan-b=%v rejected=%d, want all 6 records of scan-b", scan, resumed.Rejected)
	}
}
