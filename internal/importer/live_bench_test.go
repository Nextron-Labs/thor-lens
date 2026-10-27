package importer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// The live projection benchmarks project one batch of the generated THOR v3
// JSON log of the import benchmarks, its records spread round-robin over 1,
// 100, 1,000 or 5,000 hosts as a fleet receiver gets them. Normalize is the
// parsing and accounting of the batch alone, Apply the whole projection:
// parsing, the Parquet segments and the publication of the case. Both report
// the time per line, which must not grow with the number of hosts.
//
//	go test -run '^$' -bench 'BenchmarkLive' -benchtime 3x ./internal/importer/
const benchmarkLiveRecords = 10000

var benchmarkLiveHosts = []int{1, 100, 1000, 5000}

func BenchmarkLiveNormalize(b *testing.B) {
	benchmarkLiveProjection(b, func(b *testing.B, live *LiveCase, checkpoint LiveCheckpoint) {
		live.mu.Lock()
		defer live.mu.Unlock()
		planned, _, err := live.planRanges(checkpoint)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, _, _, err := live.normalizeRanges(context.Background(), planned); err != nil {
			b.Fatal(err)
		}
	})
}

func BenchmarkLiveApply(b *testing.B) {
	benchmarkLiveProjection(b, func(b *testing.B, live *LiveCase, checkpoint LiveCheckpoint) {
		snapshot, err := live.Apply(context.Background(), checkpoint)
		if err != nil {
			b.Fatal(err)
		}
		if !snapshot.CaughtUp || snapshot.Revision != 1 {
			b.Fatalf("Apply() snapshot = revision %d, caught up %t; want one batch", snapshot.Revision, snapshot.CaughtUp)
		}
	})
}

func benchmarkLiveProjection(b *testing.B, project func(*testing.B, *LiveCase, LiveCheckpoint)) {
	previous := log.Logger
	log.Logger = zerolog.Nop()
	b.Cleanup(func() { log.Logger = previous })

	lines := benchmarkThorLogLines(benchmarkLiveRecords)
	for _, hosts := range benchmarkLiveHosts {
		b.Run("hosts="+strconv.Itoa(hosts), func(b *testing.B) {
			spool := filepath.Join(b.TempDir(), "host.jsonl")
			size := writeBenchmarkInput(b, spool, benchmarkLiveHostLines(lines, hosts))
			checkpoint := benchmarkLiveCheckpoint(spool, size, int64(len(lines)))
			parent := b.TempDir()
			b.SetBytes(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				name := "bench-" + strconv.Itoa(i)
				live, err := OpenLive(LiveConfig{
					CaseName: name, CaseDir: filepath.Join(parent, name), SessionID: "session-bench",
					LogTimezone: "UTC", MaxBatchBytes: 1 << 30,
				})
				if err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				project(b, live, checkpoint)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(len(lines)), "ns/line")
		})
	}
}

// benchmarkLiveHostLines gives the records of lines to hosts hosts in turn.
func benchmarkLiveHostLines(lines []string, hosts int) []string {
	result := make([]string, len(lines))
	for index, line := range lines {
		host := fmt.Sprintf(`"hostname":"HOST-%05d"`, index%hosts)
		result[index] = strings.Replace(line, `"hostname":"`+benchmarkHost+`"`, host, 1)
	}
	return result
}

// The scan inventory benchmarks keep a live case whose receiver reports an
// inventory of 1,000 or 10,000 scans, as a fleet receiver does. Apply commits
// one batch of one record per iteration and Snapshot copies the case's state.
// Their cost is mostly that of handling the inventory.
//
//	go test -run '^$' -bench 'ScanInventory' -benchtime 10x ./internal/importer/
var benchmarkLiveInventoryScans = []int{1000, 10000}

func BenchmarkLiveApplyScanInventory(b *testing.B) {
	benchmarkLiveScanInventory(b, func(b *testing.B, live *LiveCase, next func() LiveCheckpoint) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			checkpoint := next()
			b.StartTimer()
			if _, err := live.Apply(context.Background(), checkpoint); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkLiveSnapshotScanInventory(b *testing.B) {
	benchmarkLiveScanInventory(b, func(b *testing.B, live *LiveCase, _ func() LiveCheckpoint) {
		for i := 0; i < b.N; i++ {
			if snapshot := live.Snapshot(); snapshot.Meta == nil || snapshot.Meta.Ingestion == nil {
				b.Fatal("snapshot has no ingestion metadata")
			}
		}
	})
}

// benchmarkLiveScanInventory opens a live case and applies its first batch.
// next appends one record to the case's spool and returns the checkpoint
// that commits it.
func benchmarkLiveScanInventory(b *testing.B, run func(*testing.B, *LiveCase, func() LiveCheckpoint)) {
	for _, scans := range benchmarkLiveInventoryScans {
		b.Run("scans="+strconv.Itoa(scans), func(b *testing.B) {
			root := b.TempDir()
			spool := filepath.Join(root, "host.jsonl")
			live, err := OpenLive(LiveConfig{
				CaseName: "inventory", CaseDir: filepath.Join(root, "inventory"), SessionID: "session-bench",
				LogTimezone: "UTC",
			})
			if err != nil {
				b.Fatal(err)
			}
			var size, records int64
			next := func() LiveCheckpoint {
				file, err := os.OpenFile(spool, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
				if err != nil {
					b.Fatal(err)
				}
				written, err := file.WriteString(liveTimedAssessment + "\n")
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
				if err != nil {
					b.Fatal(err)
				}
				size += int64(written)
				records++
				checkpoint := benchmarkLiveCheckpoint(spool, size, records)
				checkpoint.Ingestion = liveScanInventory(checkpoint.SessionID, scans, records)
				return checkpoint
			}
			if _, err := live.Apply(context.Background(), next()); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			run(b, live, next)
		})
	}
}

func benchmarkLiveCheckpoint(path string, size, records int64) LiveCheckpoint {
	now := time.Now().UTC()
	return LiveCheckpoint{
		SessionID: "session-bench",
		Sources: []LiveSource{{
			Name: filepath.Base(path), Path: path, CommittedBytes: size, CommittedRecords: records,
		}},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: "session-bench", Lifecycle: "open",
			Records: records, Bytes: size, LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: "open"},
		},
	}
}
