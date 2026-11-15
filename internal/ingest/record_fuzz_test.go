package ingest

import (
	"bufio"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FuzzReceiveRecord runs what the receiver does with the content of a frame:
// the record parse, the scan evidence it counts, and what recovery reads back
// from a spool. None of it may panic, and the identity that recovery reads
// from a spooled record must be the one the receiver parsed. The seeds are a
// few records of the THOR JSON log v3 test scans, in the framings that
// frameVariants gives them. go test runs only the seeds; the nightly Platforms
// workflow fuzzes it.
func FuzzReceiveRecord(f *testing.F) {
	file, err := os.Open(filepath.Join("..", "..", "testdata", "standard-log-seeds.jsonl"))
	if err != nil {
		f.Fatal(err)
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		for _, frame := range frameVariants(scanner.Text()) {
			f.Add([]byte(frame))
		}
	}
	if err := scanner.Err(); err != nil {
		f.Fatal(err)
	}
	_ = file.Close()
	receivedAt := time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, frame []byte) {
		_, _, _ = spoolRecordIdentity(frame, false)
		_ = isReceiverDiagnosticEnvelope(frame)
		payload, envelope, err := parseRecord(frame)
		if err != nil {
			return
		}
		hostname, scanID, identified := spoolRecordIdentity(payload, true)
		if !identified || hostname != envelope.Meta.Hostname || scanID != envelope.Meta.ScanID {
			t.Fatalf("spooled record %q reads back as %q/%q (%t), received as %q/%q",
				payload, hostname, scanID, identified, envelope.Meta.Hostname, envelope.Meta.ScanID)
		}
		receiver := &Receiver{state: manifest{SessionID: "fuzz", Scans: make(map[string]*manifestScan)}}
		key, displayHost, displayScan, ambiguous := canonicalIdentity(envelope.Meta.Hostname, envelope.Meta.ScanID)
		if !ambiguous {
			// Twice: the second record of a scan takes the other branches.
			receiver.updateScanLocked(key, displayHost, displayScan, envelope, receivedAt)
			receiver.updateScanLocked(key, displayHost, displayScan, envelope, receivedAt.Add(time.Second))
		}
		receiver.replayRecoveredLine(&manifestSource{Key: key}, payload, false, receivedAt)
		_, _, _, _ = exactFinishEvidence(envelope)
	})
}
