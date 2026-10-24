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
// lists every spool that holds bytes, with the spool's exact size.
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
		want recoveredState
	}{
		{
			name: "process crash",
			want: recoveredState{
				records: 8, diagnostics: 1, health: HealthDegraded,
				scans:   map[string]int64{"scan-a": 2, "scan-b": 4, "scan-c": 1},
				sources: map[string]int64{"scan-a": 2, "scan-b": 4, "scan-c": 1, "": 1},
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
