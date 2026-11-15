package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests pin what recovery does with the tail of a spool beyond its
// checkpoint, and that it counts each line of a tail once however often it
// runs: again after a crash during it, and again after a crash after it.

// recoverRepeatedly reopens the session of cfg three times, as restarts would,
// and calls check after each: after the first recovery; after a crash during
// it, which kept what it wrote to the spools but not its checkpoint; and after
// a crash after it. It returns the last receiver, open.
func recoverRepeatedly(t *testing.T, cfg Config, check func(restart string, receiver *Receiver)) *Receiver {
	t.Helper()
	sessionDir := filepath.Join(cfg.CasesDir, ".incoming", cfg.CaseName)
	// The checkpoint is the manifest and the scan log it names, which a
	// crash before recovery's checkpoint would have kept.
	checkpoint := make(map[string][]byte)
	for _, name := range []string{manifestFileName, readManifest(t, sessionDir).ScanLog.File} {
		data, err := os.ReadFile(filepath.Join(sessionDir, name))
		if err != nil {
			t.Fatal(err)
		}
		checkpoint[name] = data
	}
	var receiver *Receiver
	for index, restart := range []string{"recovery", "recovery after a crash before its checkpoint", "restart after a crash after recovery"} {
		if receiver != nil {
			crash(t, receiver)
		}
		if index == 1 {
			// The crash came after recovery delimited and synced the spools.
			for name, data := range checkpoint {
				if err := os.WriteFile(filepath.Join(sessionDir, name), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		opened, err := Open(cfg)
		if err != nil {
			t.Fatalf("%s: Open: %v", restart, err)
		}
		t.Cleanup(func() { _ = opened.Close() })
		receiver = opened
		check(restart, receiver)
	}
	return receiver
}

// appendToSpool appends text to the spool at path and syncs it, as a write
// that reached the spool before a crash.
func appendToSpool(t *testing.T, path, text string) {
	t.Helper()
	file, err := openAppendNoFollow(path, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(text)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// readSpool returns the contents of the spool at path, empty if it does not
// exist.
func readSpool(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(contents)
}

// delimited is a spool's contents after recovery delimited a cut-off tail.
func delimited(contents string) string {
	if contents != "" && !strings.HasSuffix(contents, "\n") {
		return contents + "\n"
	}
	return contents
}

// Recovery counts each complete record of the spool's scan in a tail as a
// record, and every other line as a diagnostic: a record of another scan, a
// line that is not a record, one longer than a record, and a cut-off line. It
// delimits a cut-off tail, so the next record starts on a line of its own.
func TestRecoveryCountsEveryLineOfASpoolTailOnce(t *testing.T) {
	const maxRecordBytes = 128 << 10
	record := func(message, fields string) string {
		return v3Record("THOR assessment", "Info", "Files", "HOST", "scan", message, fields)
	}
	tooLong := strings.Repeat("x", maxRecordBytes+2)
	for _, test := range []struct {
		name, tail           string
		records, diagnostics int64
	}{
		{name: "records", tail: record("one", `{}`) + "\n" + record("two", `{}`) + "\r\n", records: 2},
		// Recovery reads a tail through a 64 KiB buffer.
		{name: "record longer than the read buffer", tail: record("large", `{"blob":"`+strings.Repeat("x", 100<<10)+`"}`) + "\n", records: 1},
		{name: "record of another scan", tail: v3Record("THOR assessment", "Info", "Files", "OTHER", "scan", "other", `{}`) + "\n", diagnostics: 1},
		{name: "line that is not a record", tail: "not a record\n", diagnostics: 1},
		{name: "line longer than a record", tail: tooLong + "\n", diagnostics: 1},
		{name: "cut-off record", tail: record("one", `{}`) + "\n" + record("cut", `{}`)[:40], records: 1, diagnostics: 1},
		{name: "cut-off line longer than a record", tail: tooLong, diagnostics: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "tail-lines", ListenAddress: "127.0.0.1:0", MaxRecordBytes: maxRecordBytes}
			sessionDir, spool := committedTestSession(t, cfg)
			committed := readSpool(t, spool)
			appendToSpool(t, spool, test.tail)
			want := delimited(committed + test.tail)
			// A line recovery cannot read is charged to the scan of the spool,
			// and the session stays healthy.
			health := HealthHealthy
			key, _, _, _ := canonicalIdentity("HOST", "scan")
			receiver := recoverRepeatedly(t, cfg, func(restart string, receiver *Receiver) {
				snapshot := receiver.Snapshot()
				if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != health || snapshot.Records != 1+test.records ||
					snapshot.Diagnostics != test.diagnostics || snapshot.Rejected != test.diagnostics ||
					len(snapshot.Scans) != 1 || snapshot.Scans[0].RejectedFrames != test.diagnostics {
					t.Errorf("%s: lifecycle=%s health=%s records=%d diagnostics=%d rejected=%d scans=%#v, want open %s records=%d diagnostics=rejected=%d, also on the scan",
						restart, snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Diagnostics, snapshot.Rejected, snapshot.Scans,
						health, 1+test.records, test.diagnostics)
				}
				if contents := readSpool(t, spool); contents != want {
					t.Errorf("%s: spool has %d bytes, want %d: the committed record, the tail and one newline if it was cut off",
						restart, len(contents), len(want))
				}
				if source := readManifest(t, sessionDir).Sources[key]; source == nil || source.Bytes != int64(len(want)) ||
					source.Records != 1+test.records || source.Diagnostics != test.diagnostics {
					t.Errorf("%s: checkpointed source = %+v, want %d bytes, %d records, %d diagnostics",
						restart, source, len(want), 1+test.records, test.diagnostics)
				}
			})
			next := record("next", `{}`)
			receiver.processFrame([]byte(next))
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if contents := readSpool(t, spool); contents != want+next+"\n" {
				t.Errorf("the record received after recovery does not follow the recovered spool on a line of its own")
			}
		})
	}
}

// Rejected frames are spooled as diagnostic envelopes in a spool of their own,
// which the manifest lists before its first append. A crash before the next
// checkpoint leaves the envelopes in a tail, which recovery counts like the
// receiver counted them, and its other lines as diagnostics of their own.
func TestRecoveryReplaysTheDiagnosticSpoolTail(t *testing.T) {
	// The envelope of a frame as long as a record is longer than a record may
	// be, as base64 expands the frame.
	frames := []string{strings.Repeat("x", 1000), "not a record"}
	for _, test := range []struct {
		name string
		// damage changes the diagnostic spool, which holds the two
		// envelopes in lines, after the crash.
		damage func(t *testing.T, spool string, lines []string)
		// envelopes is how many lines recovery counts as envelopes;
		// diagnostics counts them and every other line.
		envelopes, diagnostics int64
	}{
		{name: "envelopes", envelopes: 2, diagnostics: 2},
		{
			name: "torn last envelope", envelopes: 1, diagnostics: 2,
			damage: func(t *testing.T, spool string, lines []string) {
				if err := os.Truncate(spool, int64(len(lines[0])+len(lines[1])/2)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "line that is not an envelope", envelopes: 1, diagnostics: 2,
			damage: func(t *testing.T, spool string, lines []string) {
				tampered := lines[0] + strings.Replace(lines[1], "receiver-diagnostic:", "tampered:", 1)
				if err := os.WriteFile(spool, []byte(tampered), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// The crash came before the first append reached the disk.
			name: "spool lost",
			damage: func(t *testing.T, spool string, _ []string) {
				if err := os.Remove(spool); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "diagnostic-tail", ListenAddress: "127.0.0.1:0", MaxRecordBytes: 1 << 10}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer receiver.Close()
			receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)))
			receiver.mu.Lock()
			err = receiver.flushLocked()
			receiver.mu.Unlock()
			if err != nil {
				t.Fatalf("checkpoint: %v", err)
			}
			receiver.stopFlushLoop()
			for _, frame := range frames {
				receiver.processFrame([]byte(frame))
			}
			sessionDir := receiver.sessionDir
			spool := filepath.Join(sessionDir, diagnosticFileName)
			lines := strings.SplitAfter(readSpool(t, spool), "\n")
			if len(lines) != len(frames)+1 {
				t.Fatalf("diagnostic spool lines = %q", lines)
			}
			crash(t, receiver)
			if test.damage != nil {
				test.damage(t, spool, lines)
			}
			want := delimited(readSpool(t, spool))
			health := HealthHealthy
			if test.diagnostics > 0 {
				health = HealthDegraded
			}
			recovered := recoverRepeatedly(t, cfg, func(restart string, receiver *Receiver) {
				snapshot := receiver.Snapshot()
				if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != health || snapshot.Records != 1 ||
					snapshot.Diagnostics != test.diagnostics || snapshot.Rejected != test.diagnostics {
					t.Errorf("%s: lifecycle=%s health=%s records=%d diagnostics=%d rejected=%d, want open %s records=1 diagnostics=rejected=%d",
						restart, snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Diagnostics, snapshot.Rejected,
						health, test.diagnostics)
				}
				if contents := readSpool(t, spool); contents != want {
					t.Errorf("%s: diagnostic spool has %d bytes, want %d: the envelopes and one newline if the last was cut off",
						restart, len(contents), len(want))
				}
				if source := readManifest(t, sessionDir).Diagnostic; source == nil || source.Bytes != int64(len(want)) ||
					source.Records != test.envelopes || source.Diagnostics != test.diagnostics {
					t.Errorf("%s: checkpointed diagnostic source = %+v, want %d bytes, %d records, %d diagnostics",
						restart, source, len(want), test.envelopes, test.diagnostics)
				}
			})

			// A frame rejected after recovery is spooled on a line of its own.
			recovered.processFrame([]byte("rejected after recovery"))
			if err := recovered.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			contents := readSpool(t, spool)
			last, found := strings.CutPrefix(contents, want)
			if !found || !strings.HasSuffix(last, "\n") || !isReceiverDiagnosticEnvelope([]byte(strings.TrimSuffix(last, "\n"))) {
				t.Errorf("the frame rejected after recovery does not follow the recovered diagnostic spool on a line of its own (spool: %d bytes, recovered: %d)",
					len(contents), len(want))
			}
			if source := readManifest(t, sessionDir).Diagnostic; source == nil || source.Bytes != int64(len(contents)) ||
				source.Records != test.envelopes+1 || source.Diagnostics != test.diagnostics+1 {
				t.Errorf("checkpointed diagnostic source after a later rejection = %+v", source)
			}
		})
	}
}

// A spool that does not match its checkpoint stops receipt, and what recovery
// replayed from the other spools is undone: the receiver reports the last
// checkpoint and keeps it as the recovery boundary, so that once the spool is
// repaired, a restart counts the tail of each spool once. The service log
// names the spool and why it failed, as the public error does not.
func TestRecoveryFailureKeepsTheLastCheckpoint(t *testing.T) {
	tail := v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "tail", `{}`)
	shorten := func(t *testing.T, spool string) func() {
		contents := readSpool(t, spool)
		if err := os.Truncate(spool, int64(len(contents)-1)); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := os.WriteFile(spool, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, test := range []struct {
		name string
		// damage damages the spool of scan-b, or the diagnostic spool if
		// diagnostic is set, and returns its repair.
		damage     func(t *testing.T, spool string) (repair func())
		diagnostic bool
		// records and diagnostics that the repaired spool adds.
		records, diagnostics int64
		// cause is in the logged error after the spool's name, where it does
		// not come from the operating system.
		cause string
	}{
		{name: "shorter than its checkpoint", damage: shorten, cause: "source spool is shorter than its checkpoint"},
		{
			name: "diagnostic spool shorter than its checkpoint", damage: shorten, diagnostic: true,
			cause: "source spool is shorter than its checkpoint",
		},
		{
			name: "missing",
			damage: func(t *testing.T, spool string) func() {
				if err := os.Rename(spool, spool+".moved"); err != nil {
					t.Fatal(err)
				}
				return func() {
					if err := os.Rename(spool+".moved", spool); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
		{
			name: "replaced by a directory", cause: "source is not a regular file",
			damage: func(t *testing.T, spool string) func() {
				if err := os.Rename(spool, spool+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(spool, 0o700); err != nil {
					t.Fatal(err)
				}
				return func() {
					if err := os.Remove(spool); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(spool+".moved", spool); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
		{
			// Recovery cannot read the tail.
			name: "unreadable with a tail", records: 1,
			damage: func(t *testing.T, spool string) func() {
				appendToSpool(t, spool, tail+"\n")
				if err := os.Chmod(spool, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(spool, 0o600) })
				if probe, err := os.Open(spool); err == nil {
					_ = probe.Close()
					t.Skip("file permissions are not enforced for this user")
				}
				return func() {
					if err := os.Chmod(spool, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
		{
			// Recovery cannot delimit the tail.
			name: "read-only with a cut-off tail", diagnostics: 1,
			damage: func(t *testing.T, spool string) func() {
				appendToSpool(t, spool, tail[:40])
				return makeFileReadOnly(t, spool)
			},
		},
		{
			// Recovery cannot sync the tail.
			name: "read-only with a tail", records: 1,
			damage: func(t *testing.T, spool string) func() {
				appendToSpool(t, spool, tail+"\n")
				return makeFileReadOnly(t, spool)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			cfg := Config{CasesDir: t.TempDir(), CaseName: "recovery-failure", ListenAddress: "127.0.0.1:0"}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "committed", `{}`)))
			receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "committed", `{}`)))
			receiver.processFrame([]byte("not a record"))
			damaged := spoolOf(t, receiver, "HOST-B", "scan-b")
			if test.diagnostic {
				damaged = filepath.Join(receiver.sessionDir, diagnosticFileName)
			}
			spoolA := spoolOf(t, receiver, "HOST-A", "scan-a")
			sessionDir := receiver.sessionDir
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			keyA, _, _, _ := canonicalIdentity("HOST-A", "scan-a")
			checkpointed := readManifest(t, sessionDir).Sources[keyA].Bytes
			appendToSpool(t, spoolA, v3Record("THOR assessment", "Info", "Files", "HOST-A", "scan-a", "tail", `{}`)+"\n")
			repair := test.damage(t, damaged)

			failed, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open with a damaged spool: %v", err)
			}
			snapshot := failed.Snapshot()
			if snapshot.Lifecycle != receiveFailed || snapshot.Health != HealthFailed || snapshot.Transport != TransportClosed ||
				snapshot.Records != 2 || snapshot.Diagnostics != 1 || snapshot.Error != "one or more durable source spools failed recovery validation" {
				t.Errorf("with a damaged spool: lifecycle=%s health=%s transport=%s records=%d diagnostics=%d error=%q, want stopped with the checkpointed 2 records and 1 diagnostic",
					snapshot.Lifecycle, snapshot.Health, snapshot.Transport, snapshot.Records, snapshot.Diagnostics, snapshot.Error)
			}
			relative, err := filepath.Rel(sessionDir, damaged)
			if err != nil {
				t.Fatal(err)
			}
			if entry := logs.find("Network ingestion recovery failed"); entry == nil {
				t.Errorf("no log entry for the failed recovery; logs:\n%s", logs)
			} else if cause, _ := entry["error"].(string); entry["level"] != "error" || entry["case"] != cfg.CaseName ||
				!strings.Contains(cause, relative) || !strings.Contains(cause, test.cause) {
				t.Errorf("logged recovery failure = %v, want level error, the case and an error that names %s (and %q)",
					entry, relative, test.cause)
			}
			if err := failed.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if disk := readManifest(t, sessionDir); disk.Records != 2 || disk.Sources[keyA].Bytes != checkpointed {
				t.Errorf("checkpoint after the failed recovery: records=%d, scan-a spool bytes=%d, want 2 and %d",
					disk.Records, disk.Sources[keyA].Bytes, checkpointed)
			}

			repair()
			resumed, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open with the repaired spool: %v", err)
			}
			defer resumed.Close()
			if snapshot := resumed.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded ||
				snapshot.Records != 3+test.records || snapshot.Diagnostics != 1+test.diagnostics {
				t.Errorf("with the repaired spool: lifecycle=%s health=%s records=%d diagnostics=%d, want open degraded records=%d diagnostics=%d",
					snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Diagnostics, 3+test.records, 1+test.diagnostics)
			}
		})
	}
}

// The checkpoint takes the time a replayed tail was received from its spool's
// modification time, as the records in it carry no receipt time.
func TestRecoveryTakesTheReceiptTimeOfATailFromItsSpool(t *testing.T) {
	for _, test := range []struct {
		name string
		// shift is how long before the first or after the last checkpointed
		// receipt the tail was written.
		shift time.Duration
	}{
		{name: "written before the first receipt", shift: -time.Hour},
		{name: "written after the last receipt", shift: time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "tail-time", ListenAddress: "127.0.0.1:0"}
			sessionDir, spool := committedTestSession(t, cfg)
			checkpoint := readManifest(t, sessionDir)
			first, last := *checkpoint.FirstReceivedAt, *checkpoint.LastReceivedAt
			appendToSpool(t, spool, v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "tail", `{}`)+"\n")
			var written time.Time
			if test.shift < 0 {
				written = first.Add(test.shift).Truncate(time.Second)
				first = written
			} else {
				written = last.Add(test.shift).Truncate(time.Second)
				last = written
			}
			if err := os.Chtimes(spool, written, written); err != nil {
				t.Fatal(err)
			}

			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer receiver.Close()
			snapshot := receiver.Snapshot()
			if snapshot.Records != 2 || snapshot.FirstReceivedAt == nil || !snapshot.FirstReceivedAt.Equal(first) ||
				snapshot.LastReceivedAt == nil || !snapshot.LastReceivedAt.Equal(last) {
				t.Errorf("records=%d first=%v last=%v, want 2 records, first %v, last %v",
					snapshot.Records, snapshot.FirstReceivedAt, snapshot.LastReceivedAt, first, last)
			}
		})
	}
}

// A torn spool is set aside only once the checkpoint counts it (see
// recoverSpools). When it cannot be set aside, Open fails after that
// checkpoint, and the next start counts the spool again: twice rather than not
// at all.
func TestTornSpoolIsCountedAgainWhenSettingItAsideFails(t *testing.T) {
	captureLogs(t)
	cfg := Config{CasesDir: t.TempDir(), CaseName: "torn-set-aside", ListenAddress: "127.0.0.1:0"}
	sessionDir, _ := committedTestSession(t, cfg)
	key, hostname, scanID, _ := canonicalIdentity("HOST-D", "scan-d")
	spool := filepath.Join(sessionDir, "sources", sourceForIdentity(key, hostname, scanID, false).Name)
	torn := v3Record("THOR message", "Info", "Startup", "HOST-D", "scan-d", "started", `{}`)[:30]
	if err := os.WriteFile(spool, []byte(torn), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := makeReadOnly(t, filepath.Dir(spool))
	if receiver, err := Open(cfg); err == nil || !strings.Contains(err.Error(), "set aside torn source spool") {
		if receiver != nil {
			_ = receiver.Close()
		}
		t.Fatalf("Open with a read-only spool directory: %v, want the failure to set the torn spool aside", err)
	}
	restore()
	if disk := readManifest(t, sessionDir); disk.Records != 1 || disk.Rejected != 1 || disk.Diagnostics != 1 {
		t.Errorf("checkpoint after the failure: records=%d rejected=%d diagnostics=%d, want 1, 1, 1",
			disk.Records, disk.Rejected, disk.Diagnostics)
	}

	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded ||
		snapshot.Records != 1 || snapshot.Rejected != 2 || snapshot.Diagnostics != 2 {
		t.Errorf("lifecycle=%s health=%s records=%d rejected=%d diagnostics=%d, want open degraded 1, 2, 2",
			snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Rejected, snapshot.Diagnostics)
	}
	if _, err := os.Lstat(spool); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the torn spool is still in place: %v", err)
	}
	if aside, err := filepath.Glob(spool + ".cut-*"); err != nil || len(aside) != 1 || readSpool(t, aside[0]) != torn {
		t.Errorf("set-aside files = %v, %v; want one with the torn bytes", aside, err)
	}
}
