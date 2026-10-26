package server

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// BenchmarkLiveProjectionTrickle sends THOR file findings from 100 hosts to
// a receiver-only service while its projection loop runs, and then queries
// the live case. "trickle" sends 240 small batches, one every 250 ms, as
// scanning hosts do; "burst" sends the same records at once. It reports the
// live batches (projection steps) and Parquet files the records left, how
// long a record took to become queryable after it was sent (median and
// maximum), how long an API read (query lease and GetEvents(50)) took
// meanwhile (median and 90th percentile), and the median of seven engine
// opens, GetFilteredCounts and GetEvents(50) calls on the result and,
// prefixed one-step-, on the same records projected in one step. A trickle
// run takes about a minute.
//
//	go test -run '^$' -bench 'BenchmarkLiveProjectionTrickle' -benchtime 1x ./internal/server/
func BenchmarkLiveProjectionTrickle(b *testing.B) {
	previous := log.Logger
	log.Logger = zerolog.Nop()
	b.Cleanup(func() { log.Logger = previous })

	for _, test := range []struct {
		name     string
		batches  int
		records  int
		interval time.Duration
	}{
		{name: "trickle", batches: 240, records: 25, interval: 250 * time.Millisecond},
		{name: "burst", batches: 1, records: 6000},
	} {
		b.Run(test.name, func(b *testing.B) {
			for range b.N {
				benchmarkLiveProjectionTrickle(b, test.batches, test.records, test.interval)
			}
		})
	}
}

func benchmarkLiveProjectionTrickle(b *testing.B, batches, records int, interval time.Duration) {
	stack := openIdleTickStack(b)
	service := stack.service
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.startProjection(ctx)
	projected := func() int64 {
		service.statusMu.RLock()
		defer service.statusMu.RUnlock()
		return service.liveSnapshot.ProjectedRecords
	}

	sentAt := make([]time.Time, batches)
	visibleAt := make([]time.Time, batches)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		next := 0
		deadline := time.Now().Add(time.Duration(batches)*interval + 2*time.Minute)
		for next < batches && time.Now().Before(deadline) {
			count := projected()
			now := time.Now()
			for next < batches && count >= int64((next+1)*records) {
				visibleAt[next] = now
				next++
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	// An API request every 100 ms, as an open Timeline makes them: it takes a
	// query lease, which waits while the projection publishes a step.
	var reads []float64
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-watched:
				return
			case <-time.After(100 * time.Millisecond):
			}
			stack.host.runtimeMu.RLock()
			runtime := stack.host.runtime
			stack.host.runtimeMu.RUnlock()
			if runtime == nil || runtime.query == nil {
				continue
			}
			started := time.Now()
			lease, err := runtime.query.AcquireQueryGeneration(0)
			if err != nil {
				continue
			}
			_, err = runtime.query.GetEvents(storage.EventsFilter{Limit: 50})
			lease.Release()
			if err == nil {
				reads = append(reads, float64(time.Since(started).Microseconds())/1000)
			}
		}
	}()

	connection, err := net.DialTimeout("tcp", stack.receiver.Snapshot().ListenAddress, time.Second)
	if err != nil {
		b.Fatal(err)
	}
	for batch := range batches {
		var lines strings.Builder
		for record := batch * records; record < (batch+1)*records; record++ {
			lines.WriteString(trickleTestRecord(record))
			lines.WriteByte('\n')
		}
		if _, err := connection.Write([]byte(lines.String())); err != nil {
			b.Fatal(err)
		}
		sentAt[batch] = time.Now()
		if interval > 0 {
			time.Sleep(interval)
		}
	}
	_ = connection.Close()
	<-watched
	<-readerDone
	if got := projected(); got != int64(batches*records) {
		b.Fatalf("projected records = %d, want %d", got, batches*records)
	}
	cancel()
	service.runMu.Lock()
	done := service.runDone
	service.runMu.Unlock()
	<-done

	b.StopTimer()
	delays := make([]float64, batches)
	for batch := range batches {
		delays[batch] = float64(visibleAt[batch].Sub(sentAt[batch]).Microseconds()) / 1000
	}
	sort.Float64s(delays)
	service.statusMu.RLock()
	revision := service.liveSnapshot.Revision
	service.statusMu.RUnlock()
	b.ReportMetric(float64(revision), "batches")
	b.ReportMetric(delays[len(delays)/2], "visible-median-ms")
	b.ReportMetric(delays[len(delays)-1], "visible-max-ms")
	if len(reads) > 0 {
		sort.Float64s(reads)
		b.ReportMetric(reads[len(reads)/2], "read-median-ms")
		b.ReportMetric(reads[len(reads)*9/10], "read-p90-ms")
	}
	reportLiveCaseQueries(b, service.caseDir, "")

	// The same records projected in one step, for reference.
	checkpoint, err := stack.receiver.CommittedCheckpoint()
	if err != nil {
		b.Fatal(err)
	}
	referenceDir := filepath.Join(b.TempDir(), "reference")
	reference, err := importer.OpenLive(importer.LiveConfig{
		CaseName: "reference", CaseDir: referenceDir, SessionID: checkpoint.Summary.SessionID, LogTimezone: "UTC",
	})
	if err != nil {
		b.Fatal(err)
	}
	for {
		snapshot, err := reference.Apply(context.Background(), liveCheckpointFromReceiver(checkpoint, false))
		if err != nil {
			b.Fatal(err)
		}
		if snapshot.CaughtUp {
			break
		}
	}
	reportLiveCaseQueries(b, referenceDir, "one-step-")
	b.StartTimer()
}

// reportLiveCaseQueries reports the Parquet files of a case and the median
// times of an engine open, GetFilteredCounts and GetEvents(50) on it.
func reportLiveCaseQueries(b *testing.B, caseDir, prefix string) {
	b.Helper()
	files := 0
	if err := filepath.WalkDir(filepath.Join(caseDir, "events"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".parquet") {
			files++
		}
		return err
	}); err != nil {
		b.Fatal(err)
	}
	openMS := medianMilliseconds(b, func() {
		engine, err := storage.NewDuckDBEngine(caseDir)
		if err != nil {
			b.Fatal(err)
		}
		_ = engine.Close()
	})
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		b.Fatal(err)
	}
	defer engine.Close()
	countsMS := medianMilliseconds(b, func() {
		if _, err := engine.GetFilteredCounts("", "", "", ""); err != nil {
			b.Fatal(err)
		}
	})
	eventsMS := medianMilliseconds(b, func() {
		if _, err := engine.GetEvents(storage.EventsFilter{Limit: 50}); err != nil {
			b.Fatal(err)
		}
	})
	b.ReportMetric(float64(files), prefix+"files")
	b.ReportMetric(openMS, prefix+"open-ms")
	b.ReportMetric(countsMS, prefix+"counts-ms")
	b.ReportMetric(eventsMS, prefix+"events-ms")
}

func medianMilliseconds(b *testing.B, run func()) float64 {
	b.Helper()
	times := make([]float64, 7)
	for index := range times {
		started := time.Now()
		run()
		times[index] = float64(time.Since(started).Microseconds()) / 1000
	}
	sort.Float64s(times)
	return times[len(times)/2]
}

// trickleTestRecord is a THOR file finding from one of 100 hosts whose file
// times spread over two years, as those of a scanned disk do.
func trickleTestRecord(index int) string {
	at := func(salt int) string {
		offset := time.Duration((uint64(index)*2654435761+uint64(salt)*104729)%(730*24*3600)) * time.Second
		return time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC).Add(offset).Format(time.RFC3339)
	}
	host := fmt.Sprintf("HOST%03d", index%100)
	return fmt.Sprintf(`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-24T12:%02d:%02dZ","level":"Warning","module":"Filescan","hostname":%q,"scan_id":"scan-%s"},`+
		`"message":"File found","score":60,"subject":{"type":"file","path":"C:\\Users\\user%d\\AppData\\Local\\Temp\\tool%d.exe","exists":"yes","extension":".exe",`+
		`"hashes":{"md5":"%032x","sha1":"%040x","sha256":"%064x"},"file_times":{"modified":%q,"accessed":%q,"created":%q},"size":%d},`+
		`"reasons":[{"type":"reason","summary":"Filename IOC tool","signature":{"score":60,"origin":"internal","kind":"Filename IOC","rule_name":"Detects tool"}}],"reason_count":1,"context":null}`,
		index/60%60, index%60, host, host, index%13, index, index, index, index, at(1), at(2), at(3), 4096+index%900000)
}
