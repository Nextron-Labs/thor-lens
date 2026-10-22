package ingest

import (
	"fmt"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStalledPartialFramesDoNotDelayOtherSenders(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "stalled-senders", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)
	stalledSenders := receiver.cfg.MaxInFlightFrames
	for range stalledSenders {
		stalled := dialReceiver(t, receiver)
		defer stalled.Close()
		// Half a record, then silence: a suspended laptop or a stalled WAN link.
		fmt.Fprint(stalled, record[:len(record)/2])
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == stalledSenders })
	time.Sleep(200 * time.Millisecond) // let every handler start reading its partial frame

	healthy := dialReceiver(t, receiver)
	defer healthy.Close()
	started := time.Now()
	fmt.Fprintf(healthy, "%s\n", record)
	for receiver.Snapshot().Records == 0 {
		if waited := time.Since(started); waited > time.Second {
			t.Fatalf("a complete record waited %v behind %d stalled partial frames (frame timeout %v)",
				waited.Round(time.Millisecond), stalledSenders, receiver.cfg.FrameTimeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOversizedFrameIsSkippedAndTheConnectionStaysOpen(t *testing.T) {
	good := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "good", `{}`)
	big := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "big", `{"x":"`+strings.Repeat("a", 8000)+`"}`)
	for name, frame := range map[string]func(string) string{
		"newline": func(record string) string { return record + "\n" },
		"octet":   func(record string) string { return fmt.Sprintf("%d %s", len(record), record) },
	} {
		t.Run(name, func(t *testing.T) {
			receiver, cancel, serveDone := startTestReceiver(t, Config{
				CasesDir: t.TempDir(), CaseName: "oversize-" + name, ListenAddress: "127.0.0.1:0", MaxRecordBytes: 4096,
			})
			defer func() { cancel(); receiver.Close(); <-serveDone }()
			connection := dialReceiver(t, receiver)
			defer connection.Close()
			if _, err := io.WriteString(connection, frame(good)+frame(big)+strings.Repeat(frame(good), 5)); err != nil {
				t.Fatalf("send: %v", err)
			}
			snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 6 && snapshot.Rejected == 1 })
			if snapshot.ActiveConnections != 1 || snapshot.Health != HealthDegraded {
				t.Fatalf("after an oversized frame: active connections=%d health=%s, want 1 and %s",
					snapshot.ActiveConnections, snapshot.Health, HealthDegraded)
			}
			if _, err := io.WriteString(connection, frame(good)); err != nil {
				t.Fatalf("send after the oversized frame: %v", err)
			}
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 7 })
		})
	}
}

// Many senders each send most of a maximum-size record and stop. The receiver
// holds MaxInFlightFrames x MaxRecordBytes of frame data at most, not one
// record per connection.
func TestFramesBeingReceivedStayWithinTheFrameBudget(t *testing.T) {
	const recordBytes = 1 << 20
	const senders = 64
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "frame-memory", ListenAddress: "127.0.0.1:0", MaxRecordBytes: recordBytes,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	budget := receiver.cfg.MaxInFlightFrames * recordBytes
	partial := []byte(strings.Repeat("x", recordBytes-1024)) // no delimiter: the frame never completes
	connections := make([]net.Conn, 0, senders)
	for range senders {
		connections = append(connections, dialReceiver(t, receiver))
	}
	before := liveHeapBytes()
	var writers sync.WaitGroup
	for _, connection := range connections {
		writers.Add(1)
		go func() {
			defer writers.Done()
			_, _ = connection.Write(partial)
		}()
	}
	// Wait until the receiver has read all it accepts and the live heap holds
	// still. Buffers a growing frame has outgrown are garbage, but a collection
	// that runs while they are made keeps them, so a single early sample can
	// count them.
	grown := liveHeapBytes() - before
	for settled, deadline := 0, time.Now().Add(5*time.Second); settled < 3 && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		next := liveHeapBytes() - before
		if next-grown < 64<<10 && grown-next < 64<<10 {
			settled++
		} else {
			settled = 0
		}
		grown = next
	}
	for _, connection := range connections {
		_ = connection.Close()
	}
	writers.Wait()
	// Without a bound the receiver would hold senders x recordBytes (64 MiB).
	if grown > 2*budget {
		t.Fatalf("live heap holds %d KiB more after %d senders each sent %d KiB of an unfinished record; frame budget is %d KiB",
			grown>>10, senders, len(partial)>>10, budget>>10)
	}
	t.Logf("live heap +%d KiB, frame budget %d KiB, unbounded would be %d KiB", grown>>10, budget>>10, senders*len(partial)>>10)
}

// More large frames arrive at once than the frame budget holds. Every one of
// them must still be received: partly received frames must not wait on each
// other for budget.
func TestConcurrentLargeRecordsAreAllReceived(t *testing.T) {
	const recordBytes = 64 << 10
	const senders = 6
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "large-records", ListenAddress: "127.0.0.1:0",
		MaxRecordBytes: recordBytes, MaxInFlightFrames: 2,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connections := make([]net.Conn, 0, senders)
	records := make([]string, 0, senders)
	for index := range senders {
		connection := dialReceiver(t, receiver)
		defer connection.Close()
		connections = append(connections, connection)
		fields := `{"x":"` + strings.Repeat("a", recordBytes-512) + `"}`
		records = append(records, v3Record("THOR assessment", "Info", "Files", "HOST", fmt.Sprintf("scan-%d", index), "large", fields)+"\n")
	}
	// Every sender first sends half of its record, so all frames are partly
	// received at the same time, and then the rest.
	var writers sync.WaitGroup
	for index, connection := range connections {
		writers.Add(1)
		go func() {
			defer writers.Done()
			half := len(records[index]) / 2
			_, _ = io.WriteString(connection, records[index][:half])
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(connection, records[index][half:])
		}()
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == senders && snapshot.Rejected == 0 })
	writers.Wait()
}

// Time a frame spends waiting for the receiver to admit it does not count
// against its sender's frame timeout.
func TestWaitingForFrameAdmissionDoesNotCountAgainstTheSender(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "admission-wait", ListenAddress: "127.0.0.1:0",
		MaxInFlightFrames: 1, FrameTimeout: time.Second,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)
	half := len(record) / 2
	started := time.Now()
	// The only in-flight frame stalls until its frame timeout ends it at 1 s.
	stalled := dialReceiver(t, receiver)
	defer stalled.Close()
	fmt.Fprint(stalled, record[:half])
	time.Sleep(300 * time.Millisecond)
	// This frame starts at 0.3 s and waits 0.7 s to be admitted, so its own
	// timeout ends at 2 s, not at 1.3 s.
	waiting := dialReceiver(t, receiver)
	defer waiting.Close()
	fmt.Fprint(waiting, record[:half])
	time.Sleep(time.Until(started.Add(1650 * time.Millisecond)))
	fmt.Fprintf(waiting, "%s\n", record[half:])
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 && snapshot.Rejected == 1 })
}

func liveHeapBytes() int {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int(stats.HeapAlloc)
}
