package ingest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A scan that starts after the last checkpoint has records in its new spool
// before any checkpoint lists the spool. These tests stop the receiver as a
// crash would, before that checkpoint, and check exactly what a restart
// recovers, and that recovering it again counts nothing twice.

// crash stops receiver as a process crash would: nothing it holds in memory
// reaches the disk any more, and its session lock is released so that the
// session can be reopened. Records it processed are in the spools, as the page
// cache survives a process crash, but no checkpoint after the last one is.
// Callers stop the flush loop before the records whose checkpoint the crash
// should miss, and send fewer than checkpointRecordLimit of them and no
// completion marker, either of which checkpoints at once.
func crash(t *testing.T, receiver *Receiver) {
	t.Helper()
	receiver.stopFlushLoop()
	receiver.mu.Lock()
	receiver.closed = true
	listener := receiver.listener
	receiver.listener = nil
	receiver.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	if err := receiver.lock.Close(); err != nil {
		t.Fatalf("release the session lock: %v", err)
	}
	receiver.lock = nil
}

// recoveredState is what a reopened receiver reports. scans maps each scan ID
// to its record count; sources maps the scan ID of each source that holds
// records or diagnostics (empty for the ambiguous source) to its record count.
type recoveredState struct {
	records, diagnostics int64
	health               HealthState
	scans, sources       map[string]int64
}

// requireRecovered checks the receiver's state and that its durable manifest
// lists every spool that holds bytes, with the spool's exact size. Files that
// are not named like a spool are not checked.
func requireRecovered(t *testing.T, receiver *Receiver, want recoveredState) {
	t.Helper()
	snapshot := receiver.Snapshot()
	if snapshot.Lifecycle != LifecycleOpen || snapshot.Health != want.health ||
		snapshot.Records != want.records || snapshot.Diagnostics != want.diagnostics {
		t.Errorf("recovered: lifecycle=%s health=%s records=%d diagnostics=%d error=%q, want open %s records=%d diagnostics=%d",
			snapshot.Lifecycle, snapshot.Health, snapshot.Records, snapshot.Diagnostics, snapshot.Error,
			want.health, want.records, want.diagnostics)
	}
	scans := map[string]int64{}
	for _, scan := range snapshot.Scans {
		scans[scan.ScanID] = scan.Records
	}
	if !mapsEqual(scans, want.scans) || len(scans) != len(want.scans) {
		t.Errorf("recovered scans = %v, want %v", scans, want.scans)
	}
	sources := map[string]int64{}
	for _, source := range snapshot.Sources {
		if source.Records > 0 || source.Diagnostics > 0 {
			sources[source.ScanID] = source.Records
		}
	}
	if !mapsEqual(sources, want.sources) || len(sources) != len(want.sources) {
		t.Errorf("recovered sources = %v, want %v", sources, want.sources)
	}

	disk := readManifest(t, receiver.sessionDir)
	if disk.Records != want.records {
		t.Errorf("manifest records = %d, want %d", disk.Records, want.records)
	}
	listed := map[string]int64{}
	for _, source := range disk.Sources {
		listed[source.Name] = source.Bytes
	}
	entries, err := os.ReadDir(filepath.Join(receiver.sessionDir, "sources"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if bytes, ok := listed[entry.Name()]; (ok || info.Size() > 0) && bytes != info.Size() {
			t.Errorf("spool %s has %d bytes, manifest lists %d (listed: %v)", entry.Name(), info.Size(), bytes, ok)
		}
	}
}

// spoolOf returns the spool path of the scan's source.
func spoolOf(t *testing.T, receiver *Receiver, hostname, scanID string) string {
	t.Helper()
	key, _, _, _ := canonicalIdentity(hostname, scanID)
	receiver.mu.RLock()
	source := receiver.state.Sources[key]
	receiver.mu.RUnlock()
	if source == nil {
		t.Fatalf("no source for %q/%q", hostname, scanID)
	}
	path, err := receiver.sourcePath(source.RelativePath)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNewScansSurviveACrashBeforeTheirFirstCheckpoint(t *testing.T) {
	for _, test := range []struct {
		name string
		// powerLoss also loses every spool byte that no checkpoint made
		// durable: a spool keeps the bytes the manifest on disk lists for it,
		// an unlisted one none. The directory entry of a new spool survives,
		// because the receiver syncs the directory when it creates a spool.
		powerLoss bool
		want      recoveredState
	}{
		{
			name: "process crash",
			want: recoveredState{
				records: 8, diagnostics: 1, health: HealthDegraded,
				scans:   map[string]int64{"scan-a": 2, "scan-b": 4, "scan-c": 1},
				sources: map[string]int64{"scan-a": 2, "scan-b": 4, "scan-c": 1, "": 1},
			},
		},
		{
			// Only the checkpointed first record survives.
			name: "power loss", powerLoss: true,
			want: recoveredState{
				records: 1, health: HealthHealthy,
				scans:   map[string]int64{"scan-a": 1},
				sources: map[string]int64{"scan-a": 1},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "new-scan-crash", ListenAddress: "127.0.0.1:0"}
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
			for _, record := range []string{
				v3Record("THOR assessment", "Warning", "Files", "HOST-A", "scan-a", "tail", `{}`),
				v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`),
				v3Record("THOR assessment", "Alert", "Files", "HOST-B", "scan-b", "finding", `{}`),
				v3Record("THOR assessment", "Notice", "Files", "HOST-B", "scan-b", "notice", `{}`),
				v3Record("THOR message", "Error", "Init", "HOST-B", "scan-b", "failed", `{}`),
				v3Record("THOR message", "Info", "Startup", "HOST-C", "scan-c", "started", `{}`),
				v3Record("THOR assessment", "Info", "Files", "", "", "no identity", `{}`),
			} {
				receiver.processFrame([]byte(record))
			}
			newSpools := []string{
				spoolOf(t, receiver, "HOST-B", "scan-b"), spoolOf(t, receiver, "HOST-C", "scan-c"), spoolOf(t, receiver, "", ""),
			}
			crash(t, receiver)
			if test.powerLoss {
				durable := map[string]int64{}
				for _, source := range readManifest(t, receiver.sessionDir).Sources {
					durable[source.Name] = source.Bytes
				}
				for _, spool := range append([]string{spoolOf(t, receiver, "HOST-A", "scan-a")}, newSpools...) {
					if err := os.Truncate(spool, durable[filepath.Base(spool)]); err != nil {
						t.Fatal(err)
					}
				}
			}

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after the crash: %v", err)
			}
			defer recovered.Close()
			requireRecovered(t, recovered, test.want)

			// A crash right after recovery replays nothing a second time.
			crash(t, recovered)
			again, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after a crash after recovery: %v", err)
			}
			defer again.Close()
			requireRecovered(t, again, test.want)

			// The scans continue in their recovered spools.
			again.processFrame([]byte(v3Record("THOR message", "Info", "Scan", "HOST-B", "scan-b", "next", `{}`)))
			if err := again.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			want := test.want
			want.records++
			want.scans = copyCounts(want.scans)
			want.scans["scan-b"]++
			want.sources = copyCounts(want.sources)
			want.sources["scan-b"]++
			last, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after Close: %v", err)
			}
			defer last.Close()
			requireRecovered(t, last, want)
			contents, err := os.ReadFile(newSpools[0])
			if err != nil {
				t.Fatal(err)
			}
			if lines := strings.Count(string(contents), "\n"); int64(lines) != want.sources["scan-b"] {
				t.Errorf("scan-b spool has %d lines, want %d:\n%s", lines, want.sources["scan-b"], contents)
			}
		})
	}
}

// A crash can cut off the first record of a new spool. A restart keeps the
// cut-off bytes as a diagnostic and delimits them, and later records of the
// scan follow them.
func TestCutOffFirstRecordOfANewScanIsKeptAfterACrash(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "cut-off-first-record", ListenAddress: "127.0.0.1:0"}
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
	large := v3Record("THOR assessment", "Alert", "Files", "HOST-D", "scan-d", "large", `{"blob":"`+strings.Repeat("x", 3*4096)+`"}`)
	receiver.processFrame([]byte(large))
	spool := spoolOf(t, receiver, "HOST-D", "scan-d")
	crash(t, receiver)
	// The write of the record was cut at a page boundary.
	const cut = 4096
	if err := os.Truncate(spool, cut); err != nil {
		t.Fatal(err)
	}

	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen after the crash: %v", err)
	}
	defer recovered.Close()
	requireRecovered(t, recovered, recoveredState{
		records: 1, diagnostics: 1, health: HealthDegraded,
		scans:   map[string]int64{"scan-a": 1},
		sources: map[string]int64{"scan-a": 1, "scan-d": 0},
	})
	next := v3Record("THOR message", "Info", "Scan", "HOST-D", "scan-d", "next", `{}`)
	recovered.processFrame([]byte(next))
	if err := recovered.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen after Close: %v", err)
	}
	defer again.Close()
	requireRecovered(t, again, recoveredState{
		records: 2, diagnostics: 1, health: HealthDegraded,
		scans:   map[string]int64{"scan-a": 1, "scan-d": 1},
		sources: map[string]int64{"scan-a": 1, "scan-d": 1},
	})
	contents, err := os.ReadFile(spool)
	if err != nil {
		t.Fatal(err)
	}
	if want := large[:cut] + "\n" + next + "\n"; string(contents) != want {
		t.Errorf("spool = %q\nwant  %q", contents, want)
	}
}

// The source of a new scan is listed by the next group checkpoint, like every
// other change, instead of by two manifest rewrites when the scan's first
// record arrives.
func TestNewScanDoesNotRewriteTheManifest(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "new-scan-manifest", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	path := filepath.Join(receiver.sessionDir, manifestFileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, hostname := range []string{"HOST-A", "HOST-B", "HOST-C"} {
		receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", hostname, "scan", "started", `{}`)))
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("three new scans rewrote the manifest before the next checkpoint (it lists %d sources), error=%v",
			len(readManifest(t, receiver.sessionDir).Sources), err)
	}
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if disk := readManifest(t, receiver.sessionDir); len(disk.Sources) != 3 || disk.Records != 3 {
		t.Errorf("after the checkpoint the manifest lists %d sources and %d records, want 3 and 3", len(disk.Sources), disk.Records)
	}
}

// Recovery attributes an unlisted spool to the scan it is named after, by its
// first record. When that record belongs to another scan or is not a THOR
// record, receipt stays stopped, as for a spool that does not match its
// checkpoint, and the spool is left as it is: a later record of the scan the
// spool is named after would otherwise be appended to bytes that are not its
// own. Files that the receiver does not name like a spool are left alone.
func TestRecoveryStopsReceiptForAnUnlistedSpoolItCannotAttribute(t *testing.T) {
	other := v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)
	key, hostname, scanID, _ := canonicalIdentity("HOST-X", "scan-x")
	spoolName := sourceForIdentity(key, hostname, scanID, false).Name
	for _, test := range []struct {
		name, file, contents string
		stops                bool
	}{
		{name: "first record of another scan", file: spoolName, contents: other + "\n", stops: true},
		{name: "cut-off first record of another scan", file: spoolName, contents: other[:strings.Index(other, `"message"`)], stops: true},
		{name: "not a THOR record", file: spoolName, contents: "not a record\n", stops: true},
		{name: "not named like a spool", file: "notes.txt", contents: "not a record\n"},
		{name: "hidden", file: "._" + spoolName, contents: "not a record\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			captureLogs(t)
			cfg := Config{CasesDir: t.TempDir(), CaseName: "unattributable-spool", ListenAddress: "127.0.0.1:0"}
			sessionDir, _ := committedTestSession(t, cfg)
			path := filepath.Join(sessionDir, "sources", test.file)
			if err := os.WriteFile(path, []byte(test.contents), 0o600); err != nil {
				t.Fatal(err)
			}

			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			snapshot := receiver.Snapshot()
			if stopped := snapshot.Lifecycle == receiveFailed && snapshot.Health == HealthFailed; stopped != test.stops ||
				snapshot.Records != 1 || (!test.stops && snapshot.Lifecycle != LifecycleOpen) {
				t.Errorf("reopened: lifecycle=%s health=%s records=%d, want stopped=%v with the 1 checkpointed record",
					snapshot.Lifecycle, snapshot.Health, snapshot.Records, test.stops)
			}
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if contents, err := os.ReadFile(path); err != nil || string(contents) != test.contents {
				t.Errorf("the file changed: %q, %v", contents, err)
			}
			if !test.stops {
				return
			}

			// Once the file is gone, the session receives again.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			resumed, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open without the file: %v", err)
			}
			defer resumed.Close()
			if snapshot := resumed.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Records != 1 {
				t.Errorf("without the file: lifecycle=%s records=%d, want open with 1 record", snapshot.Lifecycle, snapshot.Records)
			}
		})
	}
}

// A power loss during the first write of a new scan's spool can leave only the
// start of its first record, cut before its meta object, or zeros: nothing
// names the scan. Master listed the source before that write, kept the bytes
// as a diagnostic and received on. Recovery keeps that outcome: it renames
// the spool aside, counts one diagnostic, and receives on. Nothing is resent
// (the receiver acknowledges nothing to senders), so the scan's next records
// start a clean spool and are counted once; the bytes set aside stay on disk
// and are never replayed.
func TestTornFirstWriteOfANewScanIsMovedAside(t *testing.T) {
	first := v3Record("THOR message", "Info", "Startup", "HOST-D", "scan-d", "started", `{}`)
	for _, test := range []struct{ name, torn string }{
		{name: "cut before its meta object", torn: first[:30]},
		{name: "zeros", torn: strings.Repeat("\x00", 4096)},
	} {
		t.Run(test.name, func(t *testing.T) {
			captureLogs(t)
			cfg := Config{CasesDir: t.TempDir(), CaseName: "torn-first-write", ListenAddress: "127.0.0.1:0"}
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
			receiver.processFrame([]byte(first))
			spool := spoolOf(t, receiver, "HOST-D", "scan-d")
			crash(t, receiver)
			if err := os.WriteFile(spool, []byte(test.torn), 0o600); err != nil {
				t.Fatal(err)
			}

			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after the crash: %v", err)
			}
			defer recovered.Close()
			moved := recoveredState{
				records: 1, diagnostics: 1, health: HealthDegraded,
				scans: map[string]int64{"scan-a": 1}, sources: map[string]int64{"scan-a": 1},
			}
			requireRecovered(t, recovered, moved)
			if _, err := os.Lstat(spool); err == nil {
				t.Errorf("the torn spool is still in place")
			}
			requireSetAside := func() {
				t.Helper()
				aside, err := filepath.Glob(spool + ".*")
				if err != nil || len(aside) != 1 {
					t.Fatalf("set-aside files = %v, %v; want one", aside, err)
				}
				if contents, err := os.ReadFile(aside[0]); err != nil || string(contents) != test.torn {
					t.Errorf("set-aside bytes = %q, %v; want the torn bytes", contents, err)
				}
			}
			requireSetAside()

			// The scan sends on; its records start a clean spool.
			next := []string{
				v3Record("THOR assessment", "Alert", "Files", "HOST-D", "scan-d", "finding", `{}`),
				v3Record("THOR message", "Info", "Scan", "HOST-D", "scan-d", "next", `{}`),
			}
			for _, record := range next {
				recovered.processFrame([]byte(record))
			}
			if err := recovered.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			again, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after Close: %v", err)
			}
			defer again.Close()
			continued := recoveredState{
				records: 3, diagnostics: 1, health: HealthDegraded,
				scans: map[string]int64{"scan-a": 1, "scan-d": 2}, sources: map[string]int64{"scan-a": 1, "scan-d": 2},
			}
			requireRecovered(t, again, continued)
			if contents, err := os.ReadFile(spool); err != nil || string(contents) != strings.Join(next, "\n")+"\n" {
				t.Errorf("scan-d spool = %q, %v; want only the records sent after the restart", contents, err)
			}
			requireSetAside()

			// A crash and another restart replay nothing a second time.
			crash(t, again)
			last, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen after a crash: %v", err)
			}
			defer last.Close()
			requireRecovered(t, last, continued)
			requireSetAside()
		})
	}
}
