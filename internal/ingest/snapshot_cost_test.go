package ingest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// BenchmarkReceiverSnapshot measures Snapshot with many identified scans.
// GET /api/ingest calls it on every poll, and a receiver-only service on every
// projection tick.
func BenchmarkReceiverSnapshot(b *testing.B) {
	for _, scans := range []int{1000, 5000, 10000} {
		b.Run(fmt.Sprintf("scans=%d", scans), func(b *testing.B) {
			receiver := openReceiverWithScans(b, scans, false)
			b.ResetTimer()
			for range b.N {
				if snapshot := receiver.Snapshot(); len(snapshot.Scans) != scans {
					b.Fatalf("snapshot has %d scans, want %d", len(snapshot.Scans), scans)
				}
			}
		})
	}
}

// BenchmarkCommittedCheckpoint measures one read of the committed checkpoint
// with one durable source per scan.
func BenchmarkCommittedCheckpoint(b *testing.B) {
	for _, sources := range []int{1000, 5000, 10000} {
		b.Run(fmt.Sprintf("sources=%d", sources), func(b *testing.B) {
			receiver := openReceiverWithScans(b, sources, true)
			b.ResetTimer()
			for range b.N {
				checkpoint, err := receiver.CommittedCheckpoint()
				if err != nil || len(checkpoint.Sources) != sources {
					b.Fatalf("checkpoint has %d sources, %v; want %d", len(checkpoint.Sources), err, sources)
				}
			}
		})
	}
}

// openReceiverWithScans opens a receiver whose state holds the given number of
// completed scans, each with its own source of one record. With durable set,
// it also writes the source spools and checkpoints the manifest.
func openReceiverWithScans(tb testing.TB, scans int, durable bool) *Receiver {
	tb.Helper()
	// The benchmarks add scans to these, which the default scan limit would
	// refuse at 10,000.
	receiver, err := Open(Config{CasesDir: tb.TempDir(), CaseName: "many-scans", ListenAddress: "127.0.0.1:0", MaxScans: maximumScans})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = receiver.Close() })
	if durable {
		if err := ensureManagedDirectory(filepath.Join(receiver.sessionDir, "sources"), 0o700); err != nil {
			tb.Fatal(err)
		}
	}
	record := []byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`) + "\n")
	counts := map[string]int64{"alerts": 0, "warnings": 0, "notices": 0, "infos": 1}
	now := time.Now().UTC()
	receiver.mu.Lock()
	defer receiver.mu.Unlock()
	for index := range scans {
		key := fmt.Sprintf("host%05d\x00scan%05d", index, index)
		name := fmt.Sprintf("HOST%05d_SCAN%05d.jsonl", index, index)
		relative := filepath.Join("sources", name)
		if durable {
			if err := os.WriteFile(filepath.Join(receiver.sessionDir, relative), record, 0o600); err != nil {
				tb.Fatal(err)
			}
		}
		receiver.state.Scans[key] = &manifestScan{
			Key: key, ScanRef: stableScanRef(receiver.state.SessionID, key), ScanEvidence: timeline.ScanEvidence{
				Hostname: fmt.Sprintf("HOST%05d", index), ScanID: fmt.Sprintf("SCAN%05d", index), Records: 1,
				FirstReceivedAt: &now, LastReceivedAt: &now,
				Assessments: maps.Clone(counts), ReportedAssessments: maps.Clone(counts),
				Messages: map[string]int64{}, ReportedMessages: map[string]int64{},
				FinishObserved: true, CompletionMarkerCount: 1,
			},
		}
		receiver.state.Sources[key] = &manifestSource{
			Key: key, RelativePath: relative,
			SourceEvidence: timeline.SourceEvidence{
				Name: name, Hostname: fmt.Sprintf("HOST%05d", index),
				ScanID: fmt.Sprintf("SCAN%05d", index), Records: 1, Bytes: int64(len(record)),
			},
		}
		receiver.state.Records++
		receiver.state.Bytes += int64(len(record))
		receiver.dirtyKeys[key] = struct{}{}
	}
	if durable {
		receiver.dirtyManifest = true
		if err := receiver.flushLocked(); err != nil {
			tb.Fatal(err)
		}
	}
	return receiver
}
