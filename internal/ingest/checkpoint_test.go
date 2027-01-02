package ingest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestCommittedCheckpointReadsPublishedGenerationWithoutReceiverLock(t *testing.T) {
	sessionDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(sessionDir, "sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	committed := []byte(v3Record("THOR assessment", "Alert", "Files", "HOST", "scan", "committed", `{}`) + "\n")
	uncommitted := []byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "tail", `{}`) + "\n")
	spoolName := "host_scan.jsonl"
	spoolPath := filepath.Join(sessionDir, "sources", spoolName)
	if err := os.WriteFile(spoolPath, append(append([]byte(nil), committed...), uncommitted...), 0o600); err != nil {
		t.Fatal(err)
	}

	state, err := newManifest("live-case")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	state.Records = 1
	state.Bytes = int64(len(committed))
	state.FirstReceivedAt = timePointer(now)
	state.LastReceivedAt = timePointer(now)
	state.Sources["host\x00scan"] = &manifestSource{
		Key: "host\x00scan", RelativePath: filepath.Join("sources", spoolName),
		SourceEvidence: timeline.SourceEvidence{
			Name: spoolName, Hostname: "HOST", ScanID: "scan", Records: 1, Bytes: int64(len(committed)),
		},
	}
	if err := saveManifest(sessionDir, state); err != nil {
		t.Fatal(err)
	}

	receiver := &Receiver{cfg: Config{CaseName: "live-case"}, sessionDir: sessionDir}
	receiver.mu.Lock()
	result := make(chan struct {
		checkpoint Checkpoint
		err        error
	}, 1)
	go func() {
		checkpoint, checkpointErr := receiver.CommittedCheckpoint()
		result <- struct {
			checkpoint Checkpoint
			err        error
		}{checkpoint: checkpoint, err: checkpointErr}
	}()

	select {
	case outcome := <-result:
		receiver.mu.Unlock()
		if outcome.err != nil {
			t.Fatalf("CommittedCheckpoint: %v", outcome.err)
		}
		if outcome.checkpoint.Summary.Records != 1 || outcome.checkpoint.Summary.Bytes != int64(len(committed)) {
			t.Fatalf("checkpoint summary = %#v", outcome.checkpoint.Summary)
		}
		if len(outcome.checkpoint.Sources) != 1 || outcome.checkpoint.Sources[0].Bytes != int64(len(committed)) {
			t.Fatalf("checkpoint sources = %#v", outcome.checkpoint.Sources)
		}
		if info, statErr := os.Stat(spoolPath); statErr != nil || info.Size() <= outcome.checkpoint.Sources[0].Bytes {
			t.Fatalf("physical uncommitted tail was not retained: info=%v err=%v", info, statErr)
		}
	case <-time.After(testWaitTimeout):
		receiver.mu.Unlock()
		t.Fatal("CommittedCheckpoint waited for Receiver.mu")
	}
}

func TestInspectPublishedCaseSessionDistinguishesSameSessionLiveCase(t *testing.T) {
	casesDir := t.TempDir()
	caseDir := filepath.Join(casesDir, "live-case")
	if err := os.Mkdir(caseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeMeta := func(lifecycle, finalization string) {
		t.Helper()
		metadata := map[string]any{
			"ingestion": map[string]any{
				"session_id": "same-session",
				"lifecycle":  lifecycle,
				"finalization": map[string]any{
					"status": finalization,
				},
			},
		}
		data, err := json.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeMeta("open", "open")
	inspection, err := inspectPublishedCaseSession(casesDir, "live-case")
	if err != nil {
		t.Fatal(err)
	}
	if !inspection.Exists || inspection.SessionID != "same-session" || inspection.Published {
		t.Fatalf("live inspection = %#v", inspection)
	}

	writeMeta("published", "published")
	inspection, err = inspectPublishedCaseSession(casesDir, "live-case")
	if err != nil {
		t.Fatal(err)
	}
	if !inspection.Exists || inspection.SessionID != "same-session" || !inspection.Published {
		t.Fatalf("published inspection = %#v", inspection)
	}
}

// TestInspectPublishedCaseSessionReadsThePublishedMarker checks which
// ingestion lifecycle and finalization status of case metadata mark the case
// published. Metadata from before live cases has neither marker.
func TestInspectPublishedCaseSessionReadsThePublishedMarker(t *testing.T) {
	for _, test := range []struct {
		lifecycle, finalization string
		published               bool
	}{
		{"", "", true},
		{" ", "\t", true},
		{"published", "", true},
		{"", "published", true},
		{"Published", "open", true},
		{"open", " PUBLISHED ", true},
		{"open", "open", false},
		{"open", "", false},
		{"", "open", false},
		{"finalization_failed", "finalization_failed", false},
		{"receive_failed", "", false},
	} {
		casesDir := t.TempDir()
		caseDir := filepath.Join(casesDir, "live-case")
		if err := os.Mkdir(caseDir, 0o700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"ingestion": map[string]any{
			"session_id": "same-session", "lifecycle": test.lifecycle,
			"finalization": map[string]any{"status": test.finalization},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		inspection, err := inspectPublishedCaseSession(casesDir, "live-case")
		if err != nil || inspection.Published != test.published {
			t.Errorf("lifecycle %q, finalization %q: inspection = %#v, %v; want published %v",
				test.lifecycle, test.finalization, inspection, err, test.published)
		}
	}
}

func TestScanSummaryTracksLocalFirstAndLastReceipt(t *testing.T) {
	state, err := newManifest("receipt-times")
	if err != nil {
		t.Fatal(err)
	}
	receiver := &Receiver{state: state}
	first := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	last := first.Add(5 * time.Minute)
	for index, observed := range []time.Time{last, first} {
		_, envelope, parseErr := parseRecord([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "finding", `{}`)))
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		receiver.updateScanLocked("host\x00scan", "HOST", "scan", envelope, observed)
		if index == 0 {
			continue
		}
	}
	summary := summaryFromManifest(receiver.state, 0, 0)
	if len(summary.Scans) != 1 || summary.Scans[0].FirstReceivedAt == nil || summary.Scans[0].LastReceivedAt == nil {
		t.Fatalf("scan summary = %#v", summary.Scans)
	}
	if !summary.Scans[0].FirstReceivedAt.Equal(first) || !summary.Scans[0].LastReceivedAt.Equal(last) {
		t.Fatalf("receipt range = %v..%v, want %v..%v",
			summary.Scans[0].FirstReceivedAt, summary.Scans[0].LastReceivedAt, first, last)
	}
}

// Every manifest publication changes the committed generation before it
// returns, and never before the new manifest is in place: a reader whose
// generation is at least the one seen after publication k reads a checkpoint
// that includes publication k. The projection skips a tick on this basis.
func TestCommittedGenerationAnnouncesOnlyPublishedManifests(t *testing.T) {
	receiver := openReceiverWithScans(t, 1, true)
	type observation struct {
		generation uint64
		records    int64
		err        error
	}
	stop := make(chan struct{})
	observed := make(chan []observation, 1)
	var reads atomic.Int64
	go func() {
		var seen []observation
		for {
			select {
			case <-stop:
				observed <- seen
				return
			default:
			}
			generation := receiver.CommittedGeneration()
			checkpoint, err := receiver.CommittedCheckpoint()
			seen = append(seen, observation{generation: generation, records: checkpoint.Summary.Records, err: err})
			reads.Add(1)
		}
	}()
	finish := func() []observation {
		close(stop)
		return <-observed
	}

	const publications = 200
	// after[k] is the generation once publication k has returned; publication
	// k commits 1+k records.
	after := make([]uint64, publications+1)
	after[0] = receiver.CommittedGeneration()
	for k := 1; k <= publications; k++ {
		receiver.mu.Lock()
		receiver.state.Records = int64(1 + k)
		receiver.dirtyManifest = true
		err := receiver.flushLocked()
		receiver.mu.Unlock()
		if err != nil {
			finish()
			t.Fatal(err)
		}
		after[k] = receiver.CommittedGeneration()
		if after[k] == after[k-1] {
			finish()
			t.Fatalf("publication %d did not change the committed generation", k)
		}
		// On a fast disk and a busy machine the publications outrun the
		// reader, so wait for one read per publication. The reader itself
		// never waits: its next read overlaps the next publication.
		for deadline := time.Now().Add(30 * time.Second); reads.Load() < int64(k); time.Sleep(50 * time.Microsecond) {
			if time.Now().After(deadline) {
				finish()
				t.Fatalf("reader made only %d observations during %d publications", reads.Load(), k)
			}
		}
	}
	seen := finish()
	if len(seen) < publications {
		t.Fatalf("reader made only %d observations during %d publications", len(seen), publications)
	}
	for _, observation := range seen {
		if observation.err != nil {
			t.Fatalf("CommittedCheckpoint during publications: %v", observation.err)
		}
		// The newest publication that the observed generation announces.
		k := sort.Search(len(after), func(index int) bool { return after[index] > observation.generation }) - 1
		if k >= 1 && observation.records < int64(1+k) {
			t.Fatalf("generation %d announced publication %d, but the checkpoint read after it has %d records, want at least %d",
				observation.generation, k, observation.records, 1+k)
		}
	}
}

// On Windows, reading the manifest fails while saveManifest renames a new one
// over it (TestCommittedGenerationAnnouncesOnlyPublishedManifests failed
// there). The committed read retries the errors that the classifier accepts
// and fails at once on any other.
func TestCommittedManifestReadRetriesTransientErrors(t *testing.T) {
	sessionDir := t.TempDir()
	state, err := newManifest("live-case")
	if err != nil {
		t.Fatal(err)
	}
	state.Records = 7
	if err := saveManifest(sessionDir, state); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessionDir, manifestFileName)

	var calls int
	var slept []time.Duration
	read := func(name string) ([]byte, error) {
		calls++
		if calls <= 2 {
			return nil, errHeldByAnotherHandle
		}
		return os.ReadFile(name)
	}
	got, err := readCommittedManifestFile(path, "live-case", read, transientForTest, recordSleeps(&slept))
	if err != nil || got.Records != 7 {
		t.Fatalf("read after two transient errors = %d records, %v; want 7 records", got.Records, err)
	}
	if calls != 3 || len(slept) != 2 {
		t.Errorf("read %d times and slept %d times, want 3 and 2", calls, len(slept))
	}

	calls, slept = 0, nil
	read = func(string) ([]byte, error) {
		calls++
		return nil, errNotTransient
	}
	if _, err := readCommittedManifestFile(path, "live-case", read, transientForTest, recordSleeps(&slept)); err == nil ||
		err.Error() != "read committed ingestion manifest" {
		t.Errorf("read with a permanent error = %v, want the read error", err)
	}
	if calls != 1 || len(slept) != 0 {
		t.Errorf("a permanent error was read %d times with %d sleeps, want once", calls, len(slept))
	}
}

// The manifest is written compact. A manifest that an earlier version wrote
// indented still opens, and the next checkpoint writes it compact.
func TestManifestIsCompactAndStillOpensIndented(t *testing.T) {
	cfg := Config{CasesDir: t.TempDir(), CaseName: "compact-manifest", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)))
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	path := filepath.Join(receiver.sessionDir, manifestFileName)
	requireCompact := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.ContainsRune(data, '\n') {
			t.Fatalf("manifest is not compact:\n%s", data)
		}
		return data
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, requireCompact(), "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, indented.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open with an indented manifest: %v", err)
	}
	if snapshot := reopened.Snapshot(); snapshot.Lifecycle != LifecycleOpen || snapshot.Records != 1 || scanByID(snapshot, "scan") == nil {
		t.Errorf("reopened: lifecycle=%s records=%d scans=%v, want open with the one scan and record",
			snapshot.Lifecycle, snapshot.Records, snapshot.Scans)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	requireCompact()
}
