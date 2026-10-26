package ingest

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// These tests hold a lock that a group checkpoint waits for, to stop it at a
// chosen step, and check what runs meanwhile and what reaches the disk.

// startCheckpoint runs a checkpoint of every change so far on its own
// goroutine, as the flush loop does. The returned channel is closed when the
// checkpoint returns.
func startCheckpoint(receiver *Receiver) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		receiver.processMu.RLock()
		defer receiver.processMu.RUnlock()
		receiver.mu.RLock()
		request := receiver.checkpointRequestLocked("could not checkpoint received THOR records")
		receiver.mu.RUnlock()
		receiver.checkpoint(request)
	}()
	return done
}

func waitUntil(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// checkpointInFlight reports whether a checkpoint has fixed its state and not
// yet renamed its manifest into place.
func checkpointInFlight(receiver *Receiver) bool {
	receiver.mu.RLock()
	defer receiver.mu.RUnlock()
	return receiver.inFlight != nil
}

func temporaryManifests(t *testing.T, receiver *Receiver) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(receiver.sessionDir, ".manifest-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// returnsMeanwhile runs f and fails the test if f waits for the checkpoint
// that the test holds.
func returnsMeanwhile(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(testWaitTimeout):
		t.Fatalf("%s waited for the checkpoint", what)
	}
}

// While a checkpoint syncs the spools and writes its manifest, outside r.mu,
// records are received, including the first record of a new scan. A crash at
// that moment recovers every one of them once. The checkpoint publishes the
// state it fixed; Close checkpoints the rest.
func TestRecordsArriveWhileACheckpointIsWritten(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "checkpoint-in-flight", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "one", `{}`)))

	receiver.writeMu.Lock()
	release := sync.OnceFunc(receiver.writeMu.Unlock)
	defer release()
	done := startCheckpoint(receiver)
	waitUntil(t, "the checkpoint has fixed its state", func() bool { return checkpointInFlight(receiver) })
	returnsMeanwhile(t, "receiving", func() {
		receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "two", `{}`)))
		receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
		receiver.Snapshot()
	})
	image, want := crashImage(t, receiver)
	if want.records != 4 {
		t.Fatalf("crash image holds %d records, want 4", want.records)
	}

	release()
	<-done
	if disk := readManifest(t, receiver.sessionDir); disk.Records != 2 {
		t.Errorf("the checkpoint published %d records, want the 2 it fixed", disk.Records)
	}
	if temporary := temporaryManifests(t, receiver); len(temporary) != 0 {
		t.Errorf("temporary manifests left: %v", temporary)
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Records != 4 {
		t.Errorf("Close checkpointed %d records, want 4", disk.Records)
	}
	requireRecoveredTwice(t, image, want)
}

// A checkpoint under r.mu, which Finalize, scan removal and Close run, can
// run while a checkpoint outside r.mu has written its manifest but not renamed
// it yet. The one under r.mu syncs the other's spools too and publishes the
// newer state; the older manifest is dropped, not renamed over it.
func TestCheckpointUnderTheLockSupersedesOneInFlight(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "checkpoint-superseded", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "one", `{}`)))

	receiver.writeMu.Lock()
	release := sync.OnceFunc(receiver.writeMu.Unlock)
	defer release()
	done := startCheckpoint(receiver)
	waitUntil(t, "the checkpoint has fixed its state", func() bool { return checkpointInFlight(receiver) })
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))

	// Holding r.mu stops the checkpoint before its rename.
	receiver.mu.Lock()
	unlock := sync.OnceFunc(receiver.mu.Unlock)
	defer unlock()
	release()
	waitUntil(t, "the checkpoint writes its manifest", func() bool { return len(temporaryManifests(t, receiver)) == 1 })
	if err := receiver.flushLocked(); err != nil {
		t.Fatalf("checkpoint under r.mu: %v", err)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Records != 3 || len(disk.Sources) != 2 {
		t.Errorf("checkpoint under r.mu published %d records in %d sources, want 3 in 2", disk.Records, len(disk.Sources))
	}
	unlock()
	<-done

	if disk := readManifest(t, receiver.sessionDir); disk.Records != 3 || len(disk.Sources) != 2 {
		t.Errorf("after the older checkpoint returned, the manifest lists %d records in %d sources, want 3 in 2",
			disk.Records, len(disk.Sources))
	}
	if temporary := temporaryManifests(t, receiver); len(temporary) != 0 {
		t.Errorf("temporary manifests left: %v", temporary)
	}
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthHealthy {
		t.Errorf("receiver: lifecycle=%s health=%s error=%q, want open and healthy", snapshot.Lifecycle, snapshot.Health, snapshot.Error)
	}
}

// A record that cannot be stored while a checkpoint is written outside r.mu
// stops receipt as any receive failure does: the stop is recorded on the
// manifest in place, and the checkpoint, which fixed its state before the
// failure, is dropped. A restart recovers every stored record.
func TestReceiveFailureWhileACheckpointIsWritten(t *testing.T) {
	captureLogs(t)
	cfg := Config{CasesDir: t.TempDir(), CaseName: "failure-in-flight", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))

	receiver.writeMu.Lock()
	release := sync.OnceFunc(receiver.writeMu.Unlock)
	defer release()
	done := startCheckpoint(receiver)
	waitUntil(t, "the checkpoint has fixed its state", func() bool { return checkpointInFlight(receiver) })
	restore := makeFileReadOnly(t, spoolOf(t, receiver, "HOST-A", "scan-a"))
	returnsMeanwhile(t, "the failing record", func() {
		receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "lost", `{}`)))
	})
	const message = "could not persist received THOR record"
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != receiveFailed || snapshot.Error != message {
		t.Errorf("after the failed append: lifecycle=%s error=%q, want %s %q", snapshot.Lifecycle, snapshot.Error, receiveFailed, message)
	}
	release()
	<-done
	if disk := readManifest(t, receiver.sessionDir); disk.Lifecycle != receiveFailed || disk.Error != message || disk.Records != 1 {
		t.Errorf("manifest: lifecycle=%s error=%q records=%d, want %s %q records=1, the last checkpoint with the stop",
			disk.Lifecycle, disk.Error, disk.Records, receiveFailed, message)
	}
	if temporary := temporaryManifests(t, receiver); len(temporary) != 0 {
		t.Errorf("temporary manifests left: %v", temporary)
	}
	crash(t, receiver)
	restore()

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer recovered.Close()
	if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded || snapshot.Records != 2 {
		t.Errorf("after restart: lifecycle=%s health=%s records=%d, want open degraded records=2",
			snapshot.Lifecycle, snapshot.Health, snapshot.Records)
	}
}

// A checkpoint that fails to sync a spool outside r.mu stops receipt, and no
// checkpoint is published after the failure, not even one under r.mu that
// runs before the failed checkpoint has reported it and could sync the spool
// again: a retried fsync can report success for data that never reached the
// disk.
func TestFailedSyncOutsideTheLockStopsLaterCheckpoints(t *testing.T) {
	captureLogs(t)
	cfg := Config{CasesDir: t.TempDir(), CaseName: "failed-sync-in-flight", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "pending", `{}`)))

	receiver.writeMu.Lock()
	release := sync.OnceFunc(receiver.writeMu.Unlock)
	defer release()
	done := startCheckpoint(receiver)
	waitUntil(t, "the checkpoint has fixed its state", func() bool { return checkpointInFlight(receiver) })
	restore := makeFileReadOnly(t, spoolOf(t, receiver, "HOST-A", "scan-a"))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))

	// Holding r.mu keeps the failed checkpoint from reporting its failure.
	receiver.mu.Lock()
	unlock := sync.OnceFunc(receiver.mu.Unlock)
	defer unlock()
	release()
	waitUntil(t, "the checkpoint has failed", func() bool {
		receiver.writeMu.Lock()
		defer receiver.writeMu.Unlock()
		return receiver.writeFailed
	})
	restore()
	if err := receiver.flushLocked(); !errors.Is(err, errCheckpointsStopped) {
		t.Errorf("checkpoint under r.mu after the failed sync = %v, want %v", err, errCheckpointsStopped)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Records != 1 {
		t.Errorf("checkpoint under r.mu after the failed sync published %d records, want the last checkpoint's 1", disk.Records)
	}
	unlock()
	<-done

	const message = "could not checkpoint received THOR records"
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != receiveFailed || snapshot.Error != message {
		t.Errorf("after the failed sync: lifecycle=%s error=%q, want %s %q", snapshot.Lifecycle, snapshot.Error, receiveFailed, message)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Lifecycle != receiveFailed || disk.Error != message || disk.Records != 1 {
		t.Errorf("manifest: lifecycle=%s error=%q records=%d, want %s %q records=1, the last checkpoint with the stop",
			disk.Lifecycle, disk.Error, disk.Records, receiveFailed, message)
	}
	if temporary := temporaryManifests(t, receiver); len(temporary) != 0 {
		t.Errorf("temporary manifests left: %v", temporary)
	}
	crash(t, receiver)

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer recovered.Close()
	if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded || snapshot.Records != 3 {
		t.Errorf("after restart: lifecycle=%s health=%s records=%d, want open degraded records=3",
			snapshot.Lifecycle, snapshot.Health, snapshot.Records)
	}
}

// The flush loop checkpoints under processMu's read lock, as frames are
// received, so the receiver's exclusive operations wait for its checkpoint.
// Discarding a removed scan's spool, which writes the manifest without a
// checkpoint, therefore cannot be replaced by an older manifest that the
// checkpoint prepared.
func TestDiscardWaitsForTheFlushLoopCheckpoint(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "discard-and-flush", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
	removal, err := removeScan(receiver, scanRefByID(t, receiver.Snapshot(), "scan-a"))
	if err != nil {
		t.Fatalf("removeScan: %v", err)
	}

	receiver.writeMu.Lock()
	release := sync.OnceFunc(receiver.writeMu.Unlock)
	defer release()
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "next", `{}`)))
	waitUntil(t, "the flush loop has fixed its state", func() bool { return checkpointInFlight(receiver) })
	discarded := make(chan error, 1)
	go func() { discarded <- receiver.DiscardRemovedScanSources([]string{removal.ScanRef}) }()
	select {
	case err := <-discarded:
		t.Fatalf("the discard did not wait for the checkpoint in flight: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-discarded; err != nil {
		t.Fatalf("DiscardRemovedScanSources: %v", err)
	}
	waitUntil(t, "the checkpoint has returned", func() bool { return !checkpointInFlight(receiver) })

	key, _, _, _ := canonicalIdentity("HOST-A", "scan-a")
	disk := readManifest(t, receiver.sessionDir)
	if removed := disk.RemovedScans[key]; removed == nil || !removed.SourceDiscarded || disk.Records != 2 {
		t.Errorf("manifest: removed scan %+v, records=%d; want the discarded removal and scan-b's 2 records", removed, disk.Records)
	}
}

// The record that fills a group asks for a checkpoint of everything up to it.
// When another checkpoint fixed its state after that record while the record's
// sender waited for flushMu, the sender returns without writing again.
func TestCheckpointRequestThatAnotherCheckpointReachedWritesNothing(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "checkpoint-reached", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	record := func(index int) []byte {
		return []byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", fmt.Sprintf("record %d", index), `{}`))
	}
	for index := range checkpointRecordLimit - 1 {
		receiver.processFrame(record(index))
	}

	receiver.flushMu.Lock()
	release := sync.OnceFunc(receiver.flushMu.Unlock)
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		receiver.processFrame(record(checkpointRecordLimit))
	}()
	waitUntil(t, "the record fills the group", func() bool { return receivedRecords(receiver) == checkpointRecordLimit })
	receiver.mu.Lock()
	err = receiver.flushLocked()
	generation := receiver.generation
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	// A record after that checkpoint waits for the next one.
	receiver.processFrame(record(checkpointRecordLimit + 1))
	release()
	<-done

	receiver.mu.RLock()
	defer receiver.mu.RUnlock()
	if receiver.generation != generation {
		t.Errorf("the sender fixed generation %d after the checkpoint at %d that included its record", receiver.generation, generation)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Records != checkpointRecordLimit {
		t.Errorf("manifest lists %d records, want %d", disk.Records, checkpointRecordLimit)
	}
}
