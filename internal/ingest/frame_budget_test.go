package ingest

import (
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestStalledPartialFramesDoNotDelayOtherSenders(t *testing.T) {
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)
	for _, test := range []struct {
		name string
		// partial is what a stalled sender sends of a frame, given the
		// receiver's record size limit.
		partial func(maxRecordBytes int) string
	}{
		{name: "newline", partial: func(int) string { return record[:len(record)/2] }},
		{
			// An RFC 6587 frame that declares the largest record allowed.
			name: "octet",
			partial: func(maxRecordBytes int) string {
				return fmt.Sprintf("%d %s", maxRecordBytes, record[:len(record)/2])
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				receiver := openPipeReceiver(t, Config{
					CasesDir: t.TempDir(), CaseName: "stalled-senders", ListenAddress: "127.0.0.1:0",
				})
				defer receiver.Close()
				stalledSenders := receiver.cfg.MaxInFlightFrames
				for range stalledSenders {
					stalled := connectPipe(t, receiver)
					defer stalled.Close()
					// Part of a frame, then silence: a suspended laptop or a stalled WAN link.
					fmt.Fprint(stalled, test.partial(receiver.cfg.MaxRecordBytes))
				}
				// Every handler is inside its partial frame.
				synctest.Wait()

				healthy := connectPipe(t, receiver)
				defer healthy.Close()
				started := time.Now()
				fmt.Fprintf(healthy, "%s\n", record)
				// The handler has received the record, or it waits for something.
				synctest.Wait()
				if records, waited := receiver.Snapshot().Records, time.Since(started); records != 1 || waited != 0 {
					t.Fatalf("%d records after %v behind %d stalled partial frames (frame timeout %v), want the record at once",
						records, waited, stalledSenders, receiver.cfg.FrameTimeout)
				}
			})
		})
	}
}

// openPipeReceiver opens a receiver without its listener. Its senders connect
// with connectPipe, over in-memory pipes whose read deadlines, and so the
// receiver's frame timeouts, run on the clock of the synctest bubble.
func openPipeReceiver(t *testing.T, cfg Config) *Receiver {
	t.Helper()
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return receiver
}

// connectPipe connects a sender to the receiver and returns the sender's end.
func connectPipe(t *testing.T, receiver *Receiver) net.Conn {
	t.Helper()
	connection, peer := net.Pipe()
	if added, _ := receiver.addConnection(connection); !added {
		t.Fatal("the receiver refused the connection")
	}
	go receiver.handleConnection(connection)
	return peer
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
			// The frame is charged to the scan its connection carried, not to
			// the session.
			if snapshot.ActiveConnections != 1 || snapshot.Health != HealthHealthy ||
				len(snapshot.Scans) != 1 || snapshot.Scans[0].RejectedFrames != 1 {
				t.Fatalf("after an oversized frame: active connections=%d health=%s scans=%#v, want 1, %s and one scan with the frame",
					snapshot.ActiveConnections, snapshot.Health, snapshot.Scans, HealthHealthy)
			}
			if _, err := io.WriteString(connection, frame(good)); err != nil {
				t.Fatalf("send after the oversized frame: %v", err)
			}
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 7 })
		})
	}
}

// An oversized frame that its sender never finishes, because it disconnects
// or stalls past the frame timeout, is one rejected frame. The connection
// ends there, but not with a transport error: the frame is what was wrong.
func TestOversizedFrameThatItsSenderCutsOffIsOneRejection(t *testing.T) {
	big := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "big", `{"x":"`+strings.Repeat("a", 8000)+`"}`)
	for _, test := range []struct {
		name string
		// sent is the part of the frame that the sender sends. Both are more
		// than the 4096-byte limit plus a CRLF, so the receiver is skipping
		// the frame when the sender stops.
		sent  string
		stall bool
	}{
		{name: "octet/disconnects", sent: fmt.Sprintf("%d %s", len(big), big[:5000])},
		{name: "newline/disconnects", sent: big[:5000]},
		{name: "octet/stalls", sent: fmt.Sprintf("%d %s", len(big), big[:5000]), stall: true},
		{name: "newline/stalls", sent: big[:5000], stall: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			receiver, cancel, serveDone := startTestReceiver(t, Config{
				CasesDir: t.TempDir(), CaseName: "oversize-cut-off", ListenAddress: "127.0.0.1:0",
				MaxRecordBytes: 4096, FrameTimeout: 200 * time.Millisecond,
			})
			defer func() { cancel(); receiver.Close(); <-serveDone }()
			connection := dialReceiver(t, receiver)
			defer connection.Close()
			if _, err := io.WriteString(connection, test.sent); err != nil {
				t.Fatalf("send: %v", err)
			}
			if test.stall {
				requireClosedByReceiver(t, connection)
			} else {
				_ = connection.Close()
			}
			snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
				return snapshot.Rejected == 1 && snapshot.ActiveConnections == 0
			})
			// The connection carried no scan, so the frame is noise.
			if snapshot.TransportErrors != 0 || snapshot.Records != 0 || snapshot.Diagnostics != 1 ||
				snapshot.UnattributedFrames != 1 || snapshot.Health != HealthHealthy {
				t.Fatalf("after a cut-off oversized frame: transport errors=%d records=%d diagnostics=%d unattributed=%d health=%s, want 0, 0, 1, 1 and %s",
					snapshot.TransportErrors, snapshot.Records, snapshot.Diagnostics, snapshot.UnattributedFrames, snapshot.Health, HealthHealthy)
			}
		})
	}
}

// Many senders each send most of a maximum-size record and stop. The receiver
// holds MaxInFlightFrames x MaxRecordBytes of frame data at most, not one
// record per connection.
func TestFramesBeingReceivedStayWithinTheFrameBudget(t *testing.T) {
	const recordBytes = 1 << 20
	body := strings.Repeat("x", recordBytes-1024)
	for name, partial := range map[string][]byte{
		"newline": []byte(body), // no delimiter: the frame never completes
		"octet":   []byte(fmt.Sprintf("%d %s", recordBytes, body)),
	} {
		t.Run(name, func(t *testing.T) { requireFramesWithinTheFrameBudget(t, recordBytes, partial) })
	}
}

func requireFramesWithinTheFrameBudget(t *testing.T, recordBytes int, partial []byte) {
	const senders = 64
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "frame-memory", ListenAddress: "127.0.0.1:0", MaxRecordBytes: recordBytes,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	budget := receiver.cfg.MaxInFlightFrames * recordBytes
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
	for name, frame := range map[string]func(string) string{
		"newline": func(record string) string { return record + "\n" },
		"octet":   func(record string) string { return fmt.Sprintf("%d %s", len(record), record) },
	} {
		t.Run(name, func(t *testing.T) { requireConcurrentLargeRecordsReceived(t, frame) })
	}
}

func requireConcurrentLargeRecordsReceived(t *testing.T, frame func(string) string) {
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
		records = append(records, frame(v3Record("THOR assessment", "Info", "Files", "HOST", fmt.Sprintf("scan-%d", index), "large", fields)))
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
// against its sender's frame timeout. The timeouts run on the clock of the
// synctest bubble, so the waiting frame's deadline is pinned to the millisecond.
func TestWaitingForFrameAdmissionDoesNotCountAgainstTheSender(t *testing.T) {
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)
	half := len(record) / 2
	for _, test := range []struct {
		name string
		// completed is when the sender of the waiting frame sends its rest.
		completed         time.Duration
		records, rejected int64
	}{
		{name: "completed before its timeout", completed: 2*time.Second - time.Millisecond, records: 1, rejected: 1},
		{name: "completed after its timeout", completed: 2*time.Second + time.Millisecond, records: 0, rejected: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				receiver := openPipeReceiver(t, Config{
					CasesDir: t.TempDir(), CaseName: "admission-wait", ListenAddress: "127.0.0.1:0",
					MaxInFlightFrames: 1, FrameTimeout: time.Second,
				})
				defer receiver.Close()
				started := time.Now()
				// The only in-flight frame stalls until its frame timeout ends it at 1 s.
				stalled := connectPipe(t, receiver)
				defer stalled.Close()
				fmt.Fprint(stalled, record[:half])
				time.Sleep(300 * time.Millisecond)
				// This frame starts at 0.3 s and waits 0.7 s to be admitted, so its own
				// timeout ends at 2 s, not at 1.3 s.
				waiting := connectPipe(t, receiver)
				defer waiting.Close()
				fmt.Fprint(waiting, record[:half])
				time.Sleep(time.Until(started.Add(test.completed)))
				// After the frame's timeout, the receiver has closed the connection
				// and the write fails.
				_, _ = fmt.Fprintf(waiting, "%s\n", record[half:])
				synctest.Wait()
				if snapshot := receiver.Snapshot(); snapshot.Records != test.records || snapshot.Rejected != test.rejected {
					t.Errorf("rest sent at %v: records=%d rejected=%d, want records=%d rejected=%d",
						test.completed, snapshot.Records, snapshot.Rejected, test.records, test.rejected)
				}
			})
		})
	}
}

func TestFrameChargeWaitsForReleasedBudgetAndStopsAtShutdown(t *testing.T) {
	budget := newFrameBudget(10)
	shutdown := make(chan struct{})
	type result struct {
		waited time.Duration
		err    error
	}
	growAsync := func(charge *frameCharge, n int) <-chan result {
		done := make(chan result, 1)
		go func() {
			waited, err := charge.grow(n)
			done <- result{waited, err}
		}()
		return done
	}

	first := frameCharge{budget: budget, cancel: shutdown}
	if waited, err := first.grow(10); waited != 0 || err != nil {
		t.Fatalf("grow from a free pool = %v, %v", waited, err)
	}
	overdrawn := frameCharge{budget: budget, cancel: shutdown}
	if _, err := overdrawn.grow(5); err != nil || !overdrawn.overdraft {
		t.Fatalf("grow past an empty pool: overdraft=%v error=%v", overdrawn.overdraft, err)
	}
	if waited, err := overdrawn.grow(1 << 20); waited != 0 || err != nil {
		t.Fatalf("an overdrawn frame must keep growing without waiting: %v, %v", waited, err)
	}

	waiting := frameCharge{budget: budget, cancel: shutdown}
	done := growAsync(&waiting, 4)
	select {
	case got := <-done:
		t.Fatalf("grow returned %+v while the pool and the overdraft were taken", got)
	case <-time.After(50 * time.Millisecond):
	}
	first.release()
	if got := <-done; got.err != nil || got.waited <= 0 || waiting.bytes != 4 {
		t.Fatalf("grow after a release = %+v holding %d bytes, want a positive wait and 4 bytes", got, waiting.bytes)
	}

	blocked := frameCharge{budget: budget, cancel: shutdown}
	done = growAsync(&blocked, 7)
	close(shutdown)
	if got := <-done; !errors.Is(got.err, ErrClosed) || blocked.bytes != 0 {
		t.Fatalf("grow at shutdown = %+v holding %d bytes, want ErrClosed and nothing held", got, blocked.bytes)
	}

	for _, charge := range []*frameCharge{&overdrawn, &waiting, &blocked} {
		charge.release()
	}
	if budget.available != 10 || len(budget.overdraft) != 0 {
		t.Fatalf("after every release: available=%d overdraft tokens=%d, want 10 and 0", budget.available, len(budget.overdraft))
	}
}

func liveHeapBytes() int {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int(stats.HeapAlloc)
}
