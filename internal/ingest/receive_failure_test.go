package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// receiveFailed is the lifecycle of a receiver that stopped receiving because
// it could not store or verify received evidence. The value is persisted in
// the receiver manifest, so the tests spell it out.
const receiveFailed LifecycleState = "receive_failed"

// A spool that cannot be written stops receipt for every sender. That is a
// receive failure, not a failed seal: sealing is refused without replacing the
// first reason, and a restart resumes receiving from the last checkpoint once
// the spool is writable again.
func TestReceiveFailureStopsReceivingAndRestartResumes(t *testing.T) {
	captureLogs(t)
	cfg := Config{
		CasesDir: t.TempDir(), CaseName: "receive-failure", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	}
	receiver, cancel, serveDone := startTestReceiver(t, cfg)
	var stopOnce sync.Once
	stopReceiver := func() {
		stopOnce.Do(func() {
			cancel()
			_ = receiver.Close()
			<-serveDone
		})
	}
	defer stopReceiver()
	connection := dialReceiver(t, receiver)
	defer connection.Close()
	fmt.Fprintf(connection, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`))
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 })
	receiver.mu.Lock()
	err := receiver.flushLocked()
	var spool string
	for _, source := range receiver.state.Sources {
		spool, _ = receiver.sourcePath(source.RelativePath)
	}
	receiver.mu.Unlock()
	if err != nil || spool == "" {
		t.Fatalf("checkpoint first record: spool=%q error=%v", spool, err)
	}

	// A spool that can no longer be opened for appending stands in for ENOSPC
	// or EIO. Nothing is pending, so the receiver records why it stopped.
	restore := makeFileReadOnly(t, spool)
	fmt.Fprintf(connection, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "two", `{}`))
	stopped := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Lifecycle != LifecycleOpen })
	if stopped.Lifecycle != receiveFailed || stopped.Transport != TransportClosed ||
		stopped.Health != HealthFailed || stopped.Error != "could not persist received THOR record" {
		t.Errorf("after the failed append: lifecycle=%s transport=%s health=%s error=%q, want %s closed failed with the append error",
			stopped.Lifecycle, stopped.Transport, stopped.Health, stopped.Error, receiveFailed)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Lifecycle != receiveFailed || disk.Records != 1 {
		t.Errorf("manifest after the failed append: lifecycle=%s records=%d, want %s records=1", disk.Lifecycle, disk.Records, receiveFailed)
	}
	if err := receiver.Finalize(context.Background(), true); err == nil {
		t.Error("sealing after a receive failure succeeded")
	}
	if refused := receiver.Snapshot(); refused.Lifecycle != stopped.Lifecycle || refused.Error != stopped.Error {
		t.Errorf("refused seal changed the receiver: lifecycle=%s error=%q, want %s %q",
			refused.Lifecycle, refused.Error, stopped.Lifecycle, stopped.Error)
	}

	restore()
	stopReceiver()
	resumed, cancelResumed, resumedDone := startTestReceiver(t, cfg)
	defer func() {
		cancelResumed()
		_ = resumed.Close()
		<-resumedDone
	}()
	snapshot := resumed.Snapshot()
	if snapshot.Lifecycle != LifecycleOpen || snapshot.Transport == TransportClosed || snapshot.ListenAddress == "" {
		t.Fatalf("after restart: lifecycle=%s transport=%s listen=%q error=%q, want an open session that listens",
			snapshot.Lifecycle, snapshot.Transport, snapshot.ListenAddress, snapshot.Error)
	}
	// Records sent while receipt was stopped may be missing, so the session
	// is no longer clean, but it no longer reports a current failure.
	if snapshot.Health != HealthDegraded || snapshot.Error != "" || snapshot.Records != 1 {
		t.Errorf("after restart: health=%s error=%q records=%d, want degraded, no error, records=1",
			snapshot.Health, snapshot.Error, snapshot.Records)
	}
	again := dialReceiver(t, resumed)
	defer again.Close()
	fmt.Fprintf(again, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "three", `{}`))
	waitSnapshot(t, resumed, func(snapshot Snapshot) bool { return snapshot.Records == 2 })
}

// A case directory that already uses the configured name stops Open. Open
// checks the destination every time, so the clash must not be recorded in the
// session: once the directory is gone, the same session receives normally.
func TestDestinationClashDoesNotStopTheSession(t *testing.T) {
	for _, test := range []struct {
		name string
		// evidence receives and checkpoints one record before the clash.
		evidence bool
	}{
		{name: "new session"},
		{name: "session with evidence", evidence: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			casesDir := t.TempDir()
			cfg := Config{
				CasesDir: casesDir, CaseName: "incident", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
			records := int64(0)
			if test.evidence {
				committedTestSession(t, cfg)
				records = 1
			}
			clash := filepath.Join(casesDir, "incident")
			if err := os.Mkdir(clash, 0o700); err != nil {
				t.Fatal(err)
			}
			if receiver, err := Open(cfg); !errors.Is(err, ErrCaseConflict) {
				if receiver != nil {
					_ = receiver.Close()
				}
				t.Fatalf("Open with a clashing case directory: %v, want ErrCaseConflict", err)
			}
			if disk := readManifest(t, filepath.Join(casesDir, ".incoming", "incident")); disk.Lifecycle != LifecycleOpen || disk.Error != "" {
				t.Errorf("manifest after the clash: lifecycle=%s error=%q, want open without an error", disk.Lifecycle, disk.Error)
			}

			if err := os.RemoveAll(clash); err != nil {
				t.Fatal(err)
			}
			receiver, cancel, serveDone := startTestReceiver(t, cfg)
			defer func() {
				cancel()
				_ = receiver.Close()
				<-serveDone
			}()
			if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Transport == TransportClosed {
				t.Fatalf("after the clash was removed: lifecycle=%s transport=%s error=%q, want an open session that listens",
					snapshot.Lifecycle, snapshot.Transport, snapshot.Error)
			}
			connection := dialReceiver(t, receiver)
			fmt.Fprintf(connection, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "after", `{}`))
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == records+1 })
			_ = connection.Close()
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 0 })
			if err := receiver.Finalize(context.Background(), true); err != nil {
				t.Fatalf("seal after the clash was removed: %v", err)
			}
		})
	}
}

// Every way a session can leave the open state, and what the next Open makes
// of it. Only a session that never reached the finalizer resumes receiving;
// one that did is sealed again. Damaged spools keep receipt stopped.
func TestReceiverLifecycleTransitions(t *testing.T) {
	finalizedAt := time.Date(2026, 8, 22, 12, 30, 0, 0, time.UTC)
	persisted := func(lifecycle LifecycleState, health HealthState, message string, sealed bool) func(*manifest) {
		return func(state *manifest) {
			state.Lifecycle, state.Health, state.Error = lifecycle, health, message
			if sealed {
				state.FinalizedAt = timePointer(finalizedAt)
			}
		}
	}
	damageSpool := func(t *testing.T, path string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, info.Size()-1); err != nil {
			t.Fatal(err)
		}
	}
	seal := func(t *testing.T, receiver *Receiver, _ string) {
		if err := receiver.Finalize(context.Background(), true); err == nil {
			t.Error("seal succeeded")
		}
	}
	for _, test := range []struct {
		name string
		// persisted edits the manifest an earlier run left, before Open.
		persisted func(*manifest)
		// damage changes the committed spool before Open.
		damage func(*testing.T, string)
		// marker leaves an empty stop marker before Open, as an earlier run
		// does that could not write the manifest or the marker's message.
		marker bool
		// act runs after Open, with the committed spool's path.
		act     func(*testing.T, *Receiver, string)
		sealErr error

		want       LifecycleState
		listening  bool
		wantHealth HealthState
		onDisk     LifecycleState
	}{
		{
			name: "open session", want: LifecycleOpen, listening: true, wantHealth: HealthHealthy, onDisk: LifecycleOpen,
		},
		{
			name:      "receive failure resumes",
			persisted: persisted(receiveFailed, HealthFailed, "could not persist received THOR record", false),
			want:      LifecycleOpen, listening: true, wantHealth: HealthDegraded, onDisk: LifecycleOpen,
		},
		{
			name:      "receive failure recorded by an older binary resumes",
			persisted: persisted(LifecycleFinalizationFailed, HealthFailed, "could not persist received THOR record", false),
			want:      LifecycleOpen, listening: true, wantHealth: HealthDegraded, onDisk: LifecycleOpen,
		},
		{
			name:      "name clash recorded by an older binary resumes",
			persisted: persisted(LifecycleFinalizationFailed, HealthHealthy, "destination case belongs to a different ingestion session", false),
			want:      LifecycleOpen, listening: true, wantHealth: HealthHealthy, onDisk: LifecycleOpen,
		},
		{
			name:      "receive failure after a seal attempt is sealed again",
			persisted: persisted(receiveFailed, HealthFailed, "could not checkpoint received records for finalization", true),
			want:      LifecycleFinalizationFailed, wantHealth: HealthDegraded, onDisk: LifecycleFinalizationFailed,
		},
		{
			name:      "failed seal stays failed",
			persisted: persisted(LifecycleFinalizationFailed, HealthHealthy, "case finalization failed", true),
			want:      LifecycleFinalizationFailed, wantHealth: HealthHealthy, onDisk: LifecycleFinalizationFailed,
		},
		{
			name:      "interrupted seal",
			persisted: persisted(LifecycleFinalizing, HealthHealthy, "", true),
			want:      LifecycleFinalizationFailed, wantHealth: HealthHealthy, onDisk: LifecycleFinalizationFailed,
		},
		{
			name:      "receive failure with a damaged spool stays stopped",
			persisted: persisted(receiveFailed, HealthFailed, "could not persist received THOR record", false),
			damage:    damageSpool,
			want:      receiveFailed, wantHealth: HealthFailed, onDisk: receiveFailed,
		},
		{
			// The stop is recorded on the last checkpoint, as for a receive
			// failure while receiving.
			name:   "damaged spool stops an open session",
			damage: damageSpool,
			want:   receiveFailed, wantHealth: HealthFailed, onDisk: receiveFailed,
		},
		{
			name: "stop marker resumes", marker: true,
			want: LifecycleOpen, listening: true, wantHealth: HealthDegraded, onDisk: LifecycleOpen,
		},
		{
			name:      "stop marker after a seal attempt is sealed again",
			persisted: persisted(LifecycleFinalizationFailed, HealthHealthy, "case finalization failed", true),
			marker:    true,
			want:      LifecycleFinalizationFailed, wantHealth: HealthDegraded, onDisk: LifecycleFinalizationFailed,
		},
		{
			// The marker is in the manifest before the spools are checked.
			name: "stop marker with a damaged spool stays stopped", marker: true, damage: damageSpool,
			want: receiveFailed, wantHealth: HealthFailed, onDisk: receiveFailed,
		},
		{
			name: "seal that finds a damaged spool stops receiving",
			act: func(t *testing.T, receiver *Receiver, spool string) {
				damageSpool(t, spool)
				seal(t, receiver, spool)
			},
			want: receiveFailed, wantHealth: HealthFailed, onDisk: receiveFailed,
		},
		{
			name: "failed seal", sealErr: errors.New("injected finalizer failure"), act: seal,
			want: LifecycleFinalizationFailed, wantHealth: HealthHealthy, onDisk: LifecycleFinalizationFailed,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "transitions", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return test.sealErr },
			}
			sessionDir, spool := committedTestSession(t, cfg)
			if test.persisted != nil {
				state := readManifest(t, sessionDir)
				test.persisted(&state)
				if err := saveManifest(sessionDir, state); err != nil {
					t.Fatal(err)
				}
			}
			if test.damage != nil {
				test.damage(t, spool)
			}
			marker := filepath.Join(sessionDir, receiveStopFileName)
			if test.marker {
				if err := os.WriteFile(marker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer receiver.Close()
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Errorf("stop marker after Open: %v, want it removed", err)
			}
			if test.act != nil {
				test.act(t, receiver, spool)
			}
			snapshot := receiver.Snapshot()
			listening := snapshot.Transport != TransportClosed && snapshot.ListenAddress != ""
			if snapshot.Lifecycle != test.want || listening != test.listening || snapshot.Health != test.wantHealth {
				t.Errorf("lifecycle=%s listening=%t health=%s error=%q, want %s listening=%t health=%s",
					snapshot.Lifecycle, listening, snapshot.Health, snapshot.Error, test.want, test.listening, test.wantHealth)
			}
			if disk := readManifest(t, sessionDir); disk.Lifecycle != test.onDisk {
				t.Errorf("manifest lifecycle=%s, want %s", disk.Lifecycle, test.onDisk)
			}
		})
	}
}

// A spool that fails recovery when the session opens stops receipt, like a
// receive failure while receiving: records sent until a restart may be
// missing. The stop must be on disk as soon as receipt stops, not only once
// the receiver closes, so that a restart after a crash, with the spool
// repaired, still reports the session degraded.
func TestRecoveryFailureSurvivesACrash(t *testing.T) {
	const message = "one or more durable source spools failed recovery validation"
	logs := captureLogs(t)
	cfg := Config{CasesDir: t.TempDir(), CaseName: "recovery-crash", ListenAddress: "127.0.0.1:0"}
	sessionDir, spool := committedTestSession(t, cfg)
	contents := readSpool(t, spool)
	if err := os.Truncate(spool, int64(len(contents)-1)); err != nil {
		t.Fatal(err)
	}

	failed, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open with a damaged spool: %v", err)
	}
	if snapshot := failed.Snapshot(); snapshot.Lifecycle != receiveFailed || snapshot.Error != message {
		t.Errorf("with a damaged spool: lifecycle=%s error=%q, want %s %q", snapshot.Lifecycle, snapshot.Error, receiveFailed, message)
	}
	if disk := readManifest(t, sessionDir); disk.Lifecycle != receiveFailed || disk.Health != HealthFailed ||
		disk.Error != message || disk.Records != 1 {
		t.Errorf("manifest after the failed recovery: lifecycle=%s health=%s error=%q records=%d, want %s failed %q records=1",
			disk.Lifecycle, disk.Health, disk.Error, disk.Records, receiveFailed, message)
	}
	crash(t, failed)
	if err := os.WriteFile(spool, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open with the repaired spool: %v", err)
	}
	defer recovered.Close()
	snapshot := recovered.Snapshot()
	listening := snapshot.Transport != TransportClosed && snapshot.ListenAddress != ""
	if snapshot.Lifecycle != LifecycleOpen || !listening || snapshot.Health != HealthDegraded ||
		snapshot.Error != "" || snapshot.Records != 1 {
		t.Errorf("after the repair: lifecycle=%s listening=%t health=%s error=%q records=%d, want open listening=true health=degraded error=\"\" records=1",
			snapshot.Lifecycle, listening, snapshot.Health, snapshot.Error, snapshot.Records)
	}
	if entry := logs.find("continues a session whose receipt stopped"); entry == nil || entry["reason"] != message {
		t.Errorf("resume log = %v, want one with reason %q", entry, message)
	}
}

// committedTestSession creates the session for cfg with one checkpointed
// record and closes it. It returns the session directory and the record's
// spool.
func committedTestSession(t *testing.T, cfg Config) (sessionDir, spool string) {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "committed", `{}`)))
	receiver.mu.Lock()
	err = receiver.flushLocked()
	for _, source := range receiver.state.Sources {
		spool, _ = receiver.sourcePath(source.RelativePath)
	}
	receiver.mu.Unlock()
	if err != nil || spool == "" {
		_ = receiver.Close()
		t.Fatalf("checkpoint the committed record: spool=%q error=%v", spool, err)
	}
	if err := receiver.Close(); err != nil {
		t.Fatal(err)
	}
	return receiver.sessionDir, spool
}

// makeFileReadOnly removes write permission from path and returns a function
// that restores it. It skips the test where permissions are not enforced
// (root).
func makeFileReadOnly(t *testing.T, path string) func() {
	t.Helper()
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	restore := func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Errorf("restore permissions: %v", err)
		}
	}
	if probe, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0); err == nil {
		_ = probe.Close()
		restore()
		t.Skip("file permissions are not enforced for this user")
	}
	return restore
}

// A receive failure while records wait for the next checkpoint must survive a
// restart. The previous checkpoint stays the recovery boundary, so the restart
// replays the records after it, but receipt did stop: records sent meanwhile
// may be missing, so the session must not report healthy. Each case fails in a
// different place and then stops as a crash would, so only what was written at
// the failure itself can tell the restart.
func TestReceiveFailureWithRecordsPendingIsNotHealthyAfterRestart(t *testing.T) {
	for _, test := range []struct {
		name string
		// fail makes the receiver fail and returns a function that clears the
		// fault. spool is scan-a's spool, which has a record after the last
		// checkpoint; scan-b's spool is not listed yet.
		fail    func(t *testing.T, receiver *Receiver, spool string) (restore func())
		message string
		// manifestReplaced is set where the failure leaves no manifest to read.
		manifestReplaced bool
	}{
		{
			name: "spool append",
			fail: func(t *testing.T, receiver *Receiver, spool string) func() {
				restore := makeFileReadOnly(t, spool)
				receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "lost", `{}`)))
				return restore
			},
			message: "could not persist received THOR record",
		},
		{
			// The checkpoint cannot open a dirty spool to sync it, while the
			// manifest is still writable.
			name: "spool sync at a checkpoint",
			fail: func(t *testing.T, receiver *Receiver, spool string) func() {
				restore := makeFileReadOnly(t, spool)
				if err := receiver.Finalize(context.Background(), true); err == nil {
					t.Error("seal with an unwritable spool succeeded")
				}
				return restore
			},
			message: "could not checkpoint received records for finalization",
		},
		{
			// A directory in the manifest's place refuses the rename that
			// publishes a checkpoint, as a rename refused on Windows or a full
			// disk refuses a new manifest. The session directory still takes a
			// small file.
			name: "manifest write", manifestReplaced: true,
			fail: func(t *testing.T, receiver *Receiver, _ string) func() {
				path := filepath.Join(receiver.sessionDir, manifestFileName)
				saved := path + ".saved"
				if err := os.Rename(path, saved); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := receiver.Finalize(context.Background(), true); err == nil {
					t.Error("seal with an unpublishable manifest succeeded")
				}
				return func() {
					if err := os.RemoveAll(path); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(saved, path); err != nil {
						t.Fatal(err)
					}
				}
			},
			message: "could not checkpoint received records for finalization",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "pending-failure", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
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
			receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))

			restore := test.fail(t, receiver, spoolOf(t, receiver, "HOST-A", "scan-a"))
			if snapshot := receiver.Snapshot(); snapshot.Lifecycle != receiveFailed || snapshot.Health != HealthFailed ||
				snapshot.Error != test.message {
				t.Fatalf("after the failure: lifecycle=%s health=%s error=%q, want %s failed %q",
					snapshot.Lifecycle, snapshot.Health, snapshot.Error, receiveFailed, test.message)
			}
			if !test.manifestReplaced {
				// The stop is recorded on the last checkpoint, not on the
				// records received after it.
				if disk := readManifest(t, receiver.sessionDir); disk.Lifecycle != receiveFailed ||
					disk.Health != HealthFailed || disk.Error != test.message || disk.Records != 1 {
					t.Errorf("manifest after the failure: lifecycle=%s health=%s error=%q records=%d, want %s failed %q records=1",
						disk.Lifecycle, disk.Health, disk.Error, disk.Records, receiveFailed, test.message)
				}
			}
			crash(t, receiver)
			restore()

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer recovered.Close()
			snapshot := recovered.Snapshot()
			listening := snapshot.Transport != TransportClosed && snapshot.ListenAddress != ""
			if snapshot.Lifecycle != LifecycleOpen || !listening || snapshot.Health != HealthDegraded ||
				snapshot.Error != "" || snapshot.Records != 3 {
				t.Errorf("after restart: lifecycle=%s listening=%t health=%s error=%q records=%d, want open listening=true health=degraded error=\"\" records=3",
					snapshot.Lifecycle, listening, snapshot.Health, snapshot.Error, snapshot.Records)
			}
			if disk := readManifest(t, recovered.sessionDir); disk.Lifecycle != LifecycleOpen ||
				disk.Health != HealthDegraded || disk.Records != 3 {
				t.Errorf("manifest after restart: lifecycle=%s health=%s records=%d, want open degraded records=3",
					disk.Lifecycle, disk.Health, disk.Records)
			}
			if entry := logs.find("continues a session whose receipt stopped"); entry == nil || entry["reason"] != test.message {
				t.Errorf("resume log = %v, want one with reason %q", entry, test.message)
			}
			entries, err := os.ReadDir(recovered.sessionDir)
			if err != nil {
				t.Fatal(err)
			}
			scanLog := readManifest(t, recovered.sessionDir).ScanLog.File
			for _, entry := range entries {
				if name := entry.Name(); name != manifestFileName && name != scanLog && name != sessionLockFileName && name != "sources" {
					t.Errorf("session directory keeps %s after the restart", name)
				}
			}
		})
	}
}
