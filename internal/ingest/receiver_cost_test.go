package ingest

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// costRecordFields pads synthetic records to about 1 KiB, the order of a
// THOR audit-trail record.
var costRecordFields = `{"path":"` + strings.Repeat("C:\\\\Windows\\\\System32\\\\", 40) + `"}`

// BenchmarkReceiverOneSender measures the records per second one sender gets
// through TCP into one scan, while the receiver also holds the given number of
// other sources. Every group checkpoint rewrites the manifest, which grows
// with the number of sources.
func BenchmarkReceiverOneSender(b *testing.B) {
	const records = 5000
	for _, sources := range []int{0, 1000, 10000} {
		b.Run(fmt.Sprintf("sources=%d", sources), func(b *testing.B) {
			receiver := openReceiverWithScans(b, sources, true)
			ctx, cancel := context.WithCancel(context.Background())
			serveDone := make(chan error, 1)
			go func() { serveDone <- receiver.Serve(ctx) }()
			b.Cleanup(func() {
				cancel()
				_ = receiver.Close()
				<-serveDone
			})
			var batch strings.Builder
			for index := range records {
				batch.WriteString(v3Record("THOR assessment", "Info", "Files", "SENDER", "scan", fmt.Sprintf("record %d", index), costRecordFields))
				batch.WriteByte('\n')
			}
			payload := batch.String()
			base := receivedRecords(receiver)
			b.ResetTimer()
			for iteration := range b.N {
				connection, err := net.DialTimeout("tcp", receiver.Snapshot().ListenAddress, time.Second)
				if err != nil {
					b.Fatal(err)
				}
				writer := bufio.NewWriterSize(connection, 256<<10)
				if _, err := writer.WriteString(payload); err != nil {
					b.Fatal(err)
				}
				if err := writer.Flush(); err != nil {
					b.Fatal(err)
				}
				_ = connection.Close()
				want := base + int64(records*(iteration+1))
				deadline := time.Now().Add(time.Minute)
				for receivedRecords(receiver) < want {
					if time.Now().After(deadline) {
						b.Fatalf("receiver stalled at %d records, want %d", receivedRecords(receiver), want)
					}
					time.Sleep(time.Millisecond)
				}
			}
			b.ReportMetric(float64(records*b.N)/b.Elapsed().Seconds(), "records/s")
		})
	}
}

// BenchmarkReceiverNewScan measures the first record of a new scan while the
// receiver holds the given number of sources: what each new THOR host costs
// every sender, since a record holds the receiver lock. Each new scan is
// dropped from the receiver state again, so the number of sources stays put;
// its spool stays on disk.
func BenchmarkReceiverNewScan(b *testing.B) {
	for _, sources := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("sources=%d", sources), func(b *testing.B) {
			receiver := openReceiverWithScans(b, sources, true)
			frames := make([][]byte, b.N)
			keys := make([]string, b.N)
			for index := range b.N {
				hostname := fmt.Sprintf("NEW%07d", index)
				frames[index] = []byte(v3Record("THOR message", "Info", "Startup", hostname, "scan", "started", costRecordFields))
				keys[index], _, _, _ = canonicalIdentity(hostname, "scan")
			}
			b.ResetTimer()
			for index := range b.N {
				receiver.processFrame(frames[index])
				receiver.mu.Lock()
				if receiver.state.Sources[keys[index]] == nil || receiver.state.Lifecycle != LifecycleOpen {
					receiver.mu.Unlock()
					b.Fatalf("new scan %d was not received: lifecycle=%s error=%q", index, receiver.state.Lifecycle, receiver.state.Error)
				}
				delete(receiver.state.Sources, keys[index])
				delete(receiver.state.Scans, keys[index])
				receiver.mu.Unlock()
			}
		})
	}
}

// BenchmarkReceiverCheckpoint measures one group checkpoint (fsync of the one
// dirty spool and the manifest rewrite) with the given number of sources.
func BenchmarkReceiverCheckpoint(b *testing.B) {
	for _, sources := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("sources=%d", sources), func(b *testing.B) {
			receiver := openReceiverWithScans(b, sources, true)
			receiver.stopFlushLoop()
			receiver.mu.Lock()
			defer receiver.mu.Unlock()
			var dirty *manifestSource
			for _, source := range receiver.state.Sources {
				dirty = source
				break
			}
			b.ResetTimer()
			for range b.N {
				receiver.dirtyManifest = true
				if dirty != nil {
					receiver.dirtySources[dirty.RelativePath] = struct{}{}
				}
				if err := receiver.flushLocked(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkReceiverAppendLatency measures how long each record of one sender
// takes to be received while a second sender sends to another scan and the
// flush loop runs, with the given number of other sources. Group checkpoints
// run by either sender or by the flush loop rewrite the manifest, and the
// percentiles show how long records wait for them. records/s counts the
// records of both senders.
func BenchmarkReceiverAppendLatency(b *testing.B) {
	for _, sources := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("sources=%d", sources), func(b *testing.B) {
			receiver := openReceiverWithScans(b, sources, true)
			measured := []byte(v3Record("THOR assessment", "Info", "Files", "MEASURED", "scan", "record", costRecordFields))
			other := []byte(v3Record("THOR assessment", "Info", "Files", "OTHER", "scan", "record", costRecordFields))
			base := receivedRecords(receiver)
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					select {
					case <-stop:
						return
					default:
						receiver.processFrame(other)
					}
				}
			}()
			latencies := make([]time.Duration, b.N)
			b.ResetTimer()
			for index := range b.N {
				start := time.Now()
				receiver.processFrame(measured)
				latencies[index] = time.Since(start)
			}
			b.StopTimer()
			close(stop)
			<-done
			slices.Sort(latencies)
			quantile := func(q float64) float64 {
				return float64(latencies[int(q*float64(len(latencies)-1))].Microseconds())
			}
			b.ReportMetric(quantile(0.5), "p50-us")
			b.ReportMetric(quantile(0.9), "p90-us")
			b.ReportMetric(quantile(0.99), "p99-us")
			b.ReportMetric(float64(latencies[len(latencies)-1].Microseconds()), "max-us")
			b.ReportMetric(float64(receivedRecords(receiver)-base)/b.Elapsed().Seconds(), "records/s")
		})
	}
}

// receivedRecords returns the receiver's record count.
func receivedRecords(receiver *Receiver) int64 {
	receiver.mu.RLock()
	defer receiver.mu.RUnlock()
	return receiver.state.Records
}
