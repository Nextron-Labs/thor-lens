package importer

import (
	"context"
	"fmt"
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
