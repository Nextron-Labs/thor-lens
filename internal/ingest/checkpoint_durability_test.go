package ingest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// These tests pin what the receiver's group checkpoints guarantee, whichever
// goroutine runs them and whatever runs at the same time: a manifest lists
// only spool bytes that are synced, a crash at any moment recovers every
// received record exactly once, a failed checkpoint stops receipt on the last
// manifest in place, and Close and Finalize checkpoint everything.

// crashImage copies the session of receiver as a process crash would leave it
// at this moment: every byte written so far survives, in the page cache if
// not on disk. It holds appendsMu and r.mu, so no record is half written or
// written and not counted, and copies the manifest first, so a checkpoint that
// publishes meanwhile lists no more than the spools copied after it hold. The
// session lock file is left out: a crash releases the lock, and opening the
// copy takes it again as a restart does (on Windows, the live lock file cannot
// even be read). It returns a configuration that opens the copy and the state
// the receiver held, which a restart must recover.
func crashImage(t *testing.T, receiver *Receiver) (Config, recoveredState) {
	t.Helper()
	receiver.appendsMu.Lock()
	defer receiver.appendsMu.Unlock()
	receiver.mu.Lock()
	defer receiver.mu.Unlock()
	return crashImageLocked(t, receiver)
}

// crashImageLocked is crashImage for a caller that holds r.mu, for reading at
// least, and not appendsMu: the image also holds the records that are written
// meanwhile, which the returned state does not count yet.
func crashImageLocked(t *testing.T, receiver *Receiver) (Config, recoveredState) {
	t.Helper()
	cfg := receiver.cfg
	cfg.CasesDir = t.TempDir()
	target := filepath.Join(cfg.CasesDir, ".incoming", cfg.CaseName)
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	copyFile := func(from, to string) {
		if err := os.WriteFile(to, readSessionFile(t, from), 0o600); err != nil {
			t.Fatalf("copy %s into the crash image: %v", from, err)
		}
	}
	copyFile(filepath.Join(receiver.sessionDir, manifestFileName), filepath.Join(target, manifestFileName))
	err := filepath.WalkDir(receiver.sessionDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(receiver.sessionDir, path)
		if err != nil || relative == "." || relative == manifestFileName || relative == sessionLockFileName {
			return err
		}
		if entry.IsDir() {
			return os.Mkdir(filepath.Join(target, relative), 0o700)
		}
		copyFile(path, filepath.Join(target, relative))
		return nil
	})
	if err != nil {
		t.Fatalf("copy the session into the crash image: %v", err)
	}
	want := recoveredState{
		records: receiver.state.Records, diagnostics: receiver.state.Diagnostics, health: receiver.state.Health,
		scans: map[string]int64{}, sources: map[string]int64{},
	}
	for _, scan := range receiver.state.Scans {
		want.scans[scan.ScanID] = scan.Records
	}
	for _, source := range receiver.state.Sources {
		if source.Records > 0 || source.Diagnostics > 0 {
			want.sources[source.ScanID] = source.Records
		}
	}
	return cfg, want
}

// requireRecoveredTwice opens cfg, checks that it recovers want, and checks
// that a crash right after that recovery recovers the same state again:
// recovery counts nothing twice.
func requireRecoveredTwice(t *testing.T, cfg Config, want recoveredState) {
	t.Helper()
	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("open the crash image: %v", err)
	}
	defer recovered.Close()
	requireRecovered(t, recovered, want)
	crash(t, recovered)
	again, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen after a crash after recovery: %v", err)
	}
	defer again.Close()
	requireRecovered(t, again, want)
}

// A group checkpoint syncs the dirty spools, writes the new manifest to a
// temporary file and renames that over the manifest. A crash can stop it after
// any step, and records arrive while it runs. Whichever step the crash stops,
// a restart recovers every record once: the manifest in place lists synced
// bytes only, and recovery replays the spool bytes after them, including the
// spool of a scan that started after the manifest.
func TestCrashAtEachCheckpointStepRecoversEveryRecordOnce(t *testing.T) {
	pending := recoveredState{
		records: 4, health: HealthHealthy,
		scans:   map[string]int64{"scan-a": 3, "scan-b": 1},
		sources: map[string]int64{"scan-a": 3, "scan-b": 1},
	}
	for _, test := range []struct {
		name string
		// crashAt takes the image at the step the crash stops.
		crashAt func(t *testing.T, receiver *Receiver) (Config, recoveredState)
	}{
		{
			// Syncing a spool changes nothing a process crash can see.
			name: "before the manifest is written",
			crashAt: func(t *testing.T, receiver *Receiver) (Config, recoveredState) {
				return crashImage(t, receiver)
			},
		},
		{
			name: "after the new manifest is written, before the rename",
			crashAt: func(t *testing.T, receiver *Receiver) (Config, recoveredState) {
				receiver.mu.RLock()
				next, err := json.Marshal(receiver.state)
				receiver.mu.RUnlock()
				if err != nil {
					t.Fatal(err)
				}
				cfg, want := crashImage(t, receiver)
				temporary := filepath.Join(cfg.CasesDir, ".incoming", cfg.CaseName, ".manifest-crashed.tmp")
				if err := os.WriteFile(temporary, next, 0o600); err != nil {
					t.Fatal(err)
				}
				return cfg, want
			},
		},
		{
			name: "after the rename",
			crashAt: func(t *testing.T, receiver *Receiver) (Config, recoveredState) {
				receiver.mu.Lock()
				err := receiver.flushLocked()
				receiver.mu.Unlock()
				if err != nil {
					t.Fatalf("checkpoint: %v", err)
				}
				return crashImage(t, receiver)
			},
		},
		{
			// Records that arrive while the checkpoint runs are not in it.
			name: "with records received after the checkpoint's state",
			crashAt: func(t *testing.T, receiver *Receiver) (Config, recoveredState) {
				receiver.mu.Lock()
				err := receiver.flushLocked()
				receiver.mu.Unlock()
				if err != nil {
					t.Fatalf("checkpoint: %v", err)
				}
				receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "after", `{}`)))
				receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-C", "scan-c", "started", `{}`)))
				cfg, want := crashImage(t, receiver)
				if want.records != pending.records+2 {
					t.Fatalf("image holds %d records, want %d", want.records, pending.records+2)
				}
				return cfg, want
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "checkpoint-steps", ListenAddress: "127.0.0.1:0"})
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
			for _, record := range []string{
				v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "one", `{}`),
				v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "two", `{}`),
				v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`),
			} {
				receiver.processFrame([]byte(record))
			}

			cfg, want := test.crashAt(t, receiver)
			if want.records < pending.records {
				t.Fatalf("image holds %d records, want at least %d", want.records, pending.records)
			}
			requireRecoveredTwice(t, cfg, want)
		})
	}
}

// Several senders send while group checkpoints run: the flush loop's and
// those of the records that fill a group. A crash at any moment recovers each
// record that was received by then exactly once, and Close or Finalize
// checkpoints every record.
func TestConcurrentSendersKeepEveryRecordOnce(t *testing.T) {
	const senders, perSender = 4, 3 * checkpointRecordLimit
	for _, end := range []string{"close", "finalize"} {
		t.Run(end, func(t *testing.T) {
			var sealed FinalizeRequest
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "concurrent-senders", ListenAddress: "127.0.0.1:0",
				Finalize: func(_ context.Context, request FinalizeRequest) error {
					sealed = request
					return nil
				},
			}
			receiver, cancel, serveDone := startTestReceiver(t, cfg)
			var stopOnce sync.Once
			stop := func() {
				stopOnce.Do(func() {
					cancel()
					_ = receiver.Close()
					<-serveDone
				})
			}
			defer stop()

			sent := make(chan error, senders)
			for sender := range senders {
				connection := dialReceiver(t, receiver)
				go func() {
					defer connection.Close()
					writer := bufio.NewWriter(connection)
					for index := range perSender {
						fmt.Fprintf(writer, "%s\n", v3Record("THOR assessment", "Info", "Files",
							fmt.Sprintf("HOST-%d", sender), fmt.Sprintf("scan-%d", sender), fmt.Sprintf("record %d", index), `{}`))
					}
					sent <- writer.Flush()
				}()
			}
			const total = senders * perSender
			type image struct {
				cfg  Config
				want recoveredState
			}
			var images []image
			// On a loaded machine, receiving every record can take longer
			// than a minute. The test fails once no record arrives for
			// testWaitTimeout.
			progress, progressed := int64(-1), time.Now()
			stalled := func() bool {
				if received := receivedRecords(receiver); received != progress {
					progress, progressed = received, time.Now()
				}
				return time.Since(progressed) > testWaitTimeout
			}
			for len(images) < 3 {
				if receivedRecords(receiver) >= int64(len(images)+1)*total/4 {
					cfg, want := crashImage(t, receiver)
					images = append(images, image{cfg: cfg, want: want})
					continue
				}
				if stalled() {
					t.Fatalf("receiver stalled at %d of %d records", receivedRecords(receiver), total)
				}
				time.Sleep(time.Millisecond)
			}
			for range senders {
				if err := <-sent; err != nil {
					t.Fatalf("send: %v", err)
				}
			}
			for receivedRecords(receiver) < total || receiver.Snapshot().ActiveConnections > 0 {
				if stalled() {
					t.Fatalf("receiver stalled at %d of %d records", receivedRecords(receiver), total)
				}
				time.Sleep(time.Millisecond)
			}

			all := recoveredState{records: total, health: HealthHealthy, scans: map[string]int64{}, sources: map[string]int64{}}
			for sender := range senders {
				all.scans[fmt.Sprintf("scan-%d", sender)] = perSender
				all.sources[fmt.Sprintf("scan-%d", sender)] = perSender
			}
			switch end {
			case "close":
				stop()
			case "finalize":
				if err := receiver.Finalize(context.Background(), true); err != nil {
					t.Fatalf("Finalize: %v", err)
				}
				var records int64
				for _, source := range sealed.Sources {
					records += source.Records
					if info, err := os.Stat(source.Path); err != nil || info.Size() != source.Bytes {
						t.Errorf("sealed source %s: %d bytes, spool %v (%v)", source.Name, source.Bytes, info, err)
					}
				}
				if records != total || len(sealed.Sources) != senders {
					t.Errorf("sealed %d records in %d sources, want %d in %d", records, len(sealed.Sources), total, senders)
				}
				stop()
			}
			disk := readManifest(t, receiver.sessionDir)
			if disk.Records != total {
				t.Errorf("manifest after %s lists %d records, want %d", end, disk.Records, total)
			}
			for _, source := range disk.Sources {
				path, err := receiver.sourcePath(source.RelativePath)
				if err != nil {
					t.Fatal(err)
				}
				if info, err := os.Stat(path); err != nil || info.Size() != source.Bytes || source.Records != perSender {
					t.Errorf("manifest after %s lists %s with %d records and %d bytes; spool %v (%v)",
						end, source.Name, source.Records, source.Bytes, info, err)
				}
			}
			if end == "close" {
				requireRecoveredTwice(t, cfg, all)
			}
			for index, image := range images {
				t.Run(fmt.Sprintf("crash image %d", index), func(t *testing.T) {
					requireRecoveredTwice(t, image.cfg, image.want)
				})
			}
		})
	}
}

// A group checkpoint that cannot sync a dirty spool stops receipt, whichever
// goroutine runs it: the record that filled the group, a completion marker or
// the flush loop. The stop is recorded on the manifest in place, the last
// checkpoint, and a restart recovers every record from it once the fault is
// cleared.
func TestFailedGroupCheckpointStopsReceiptOnTheLastCheckpoint(t *testing.T) {
	for _, test := range []struct {
		name string
		// flushLoop keeps the periodic checkpoint running.
		flushLoop bool
		// send sends scan-b's records, which make the receiver checkpoint.
		send    func(receiver *Receiver) int64
		message string
	}{
		{
			name: "record that fills a group",
			send: func(receiver *Receiver) int64 {
				// One record of scan-a is pending already.
				for index := range checkpointRecordLimit - 1 {
					receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", fmt.Sprintf("record %d", index), `{}`)))
				}
				return checkpointRecordLimit - 1
			},
			message: "could not checkpoint received THOR record",
		},
		{
			name: "completion marker",
			send: func(receiver *Receiver) int64 {
				receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
				receiver.processFrame([]byte(finishRecord("HOST-B", "scan-b", "2026-08-22T12:00:00Z")))
				return 2
			},
			message: "could not checkpoint THOR completion evidence",
		},
		{
			name: "flush loop", flushLoop: true,
			send: func(receiver *Receiver) int64 {
				receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
				return 1
			},
			message: "could not checkpoint received THOR records",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			captureLogs(t)
			cfg := Config{CasesDir: t.TempDir(), CaseName: "failed-checkpoint", ListenAddress: "127.0.0.1:0"}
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
			releaseFlushLoop := func() {}
			if !test.flushLoop {
				receiver.stopFlushLoop()
			} else {
				// Hold the flush loop's next checkpoint until scan-b's records
				// are in: a tick before the spool is read-only would commit the
				// pending record, and one before scan-b's records would stop
				// receipt without them.
				receiver.flushMu.Lock()
				releaseFlushLoop = sync.OnceFunc(receiver.flushMu.Unlock)
				defer releaseFlushLoop()
			}
			receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "pending", `{}`)))
			// The checkpoint opens a dirty spool to sync it, which a read-only
			// spool refuses, as a failing disk refuses the sync.
			restore := makeFileReadOnly(t, spoolOf(t, receiver, "HOST-A", "scan-a"))
			received := 2 + test.send(receiver)
			releaseFlushLoop()
			stopped := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Lifecycle != LifecycleOpen })
			if stopped.Lifecycle != receiveFailed || stopped.Health != HealthFailed || stopped.Error != test.message {
				t.Errorf("after the failed checkpoint: lifecycle=%s health=%s error=%q, want %s failed %q",
					stopped.Lifecycle, stopped.Health, stopped.Error, receiveFailed, test.message)
			}
			if disk := readManifest(t, receiver.sessionDir); disk.Lifecycle != receiveFailed || disk.Health != HealthFailed ||
				disk.Error != test.message || disk.Records != 1 {
				t.Errorf("manifest after the failed checkpoint: lifecycle=%s health=%s error=%q records=%d, want %s failed %q records=1",
					disk.Lifecycle, disk.Health, disk.Error, disk.Records, receiveFailed, test.message)
			}
			crash(t, receiver)
			restore()

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer recovered.Close()
			if snapshot := recovered.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded ||
				snapshot.Records != received {
				t.Errorf("after restart: lifecycle=%s health=%s records=%d error=%q, want open degraded records=%d",
					snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Error, received)
			}
		})
	}
}
