package ingest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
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
		Key: "host\x00scan", Name: spoolName, RelativePath: filepath.Join("sources", spoolName),
		Hostname: "HOST", ScanID: "scan", Records: 1, Bytes: int64(len(committed)),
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
	case <-time.After(time.Second):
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
