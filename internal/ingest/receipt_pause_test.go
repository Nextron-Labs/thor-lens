package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// A sender that connects while receipt is paused waits without being taken.
// Once receipt resumes, the receiver takes it with everything it sent; a seal
// or a stop before that turns it away instead.
func TestPausedReceiptTakesAWaitingSenderOnlyOnceResumed(t *testing.T) {
	tests := []struct {
		name string
		// end ends the pause while the sender waits.
		end func(t *testing.T, receiver *Receiver, resume func())
		// taken is whether the receiver takes the waiting sender.
		taken     bool
		lifecycle LifecycleState
	}{
		{
			name:  "resume",
			end:   func(_ *testing.T, _ *Receiver, resume func()) { resume() },
			taken: true, lifecycle: LifecycleOpen,
		},
		{
			name: "finalize",
			end: func(t *testing.T, receiver *Receiver, resume func()) {
				if err := receiver.Finalize(context.Background(), false); err != nil {
					t.Fatalf("Finalize while a sender waits: %v", err)
				}
				resume()
			},
			lifecycle: LifecyclePublished,
		},
		{
			name: "close",
			end: func(t *testing.T, receiver *Receiver, resume func()) {
				if err := receiver.Close(); err != nil {
					t.Fatalf("Close while a sender waits: %v", err)
				}
				resume()
			},
			lifecycle: LifecycleOpen,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			receiver, cancel, serveDone := startTestReceiver(t, Config{
				CasesDir: t.TempDir(), CaseName: "paused-" + test.name, ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			})
			t.Cleanup(func() { cancel(); _ = receiver.Close() })
			first := dialReceiver(t, receiver)
			for _, record := range completeScan("HOST-A", "scan-a") {
				fmt.Fprintf(first, "%s\n", record)
			}
			_ = first.Close()
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 5 && snapshot.ActiveConnections == 0 })

			resume := receiver.PauseReceipt()
			sender := dialReceiver(t, receiver)
			t.Cleanup(func() { _ = sender.Close() })
			if _, err := fmt.Fprintf(sender, "%s\n", v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)); err != nil {
				t.Fatalf("write while receipt is paused: %v", err)
			}
			time.Sleep(200 * time.Millisecond)
			if snapshot := receiver.Snapshot(); snapshot.ActiveConnections != 0 || snapshot.Records != 5 || snapshot.ConnectionsAccepted != 1 {
				t.Fatalf("while receipt is paused: active=%d records=%d accepted=%d, want the sender to wait",
					snapshot.ActiveConnections, snapshot.Records, snapshot.ConnectionsAccepted)
			}

			test.end(t, receiver, resume)
			if test.taken {
				waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 6 && snapshot.ActiveConnections == 1 })
				return
			}
			_ = sender.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := sender.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("read from the waiting sender after the %s = %v, want its connection closed", test.name, err)
			}
			select {
			case err := <-serveDone:
				if err != nil {
					t.Fatalf("Serve after the %s: %v", test.name, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("Serve did not return after the %s", test.name)
			}
			if snapshot := receiver.Snapshot(); snapshot.Records != 5 || snapshot.Lifecycle != test.lifecycle {
				t.Fatalf("after the %s: records=%d lifecycle=%s, want 5 and %s", test.name, snapshot.Records, snapshot.Lifecycle, test.lifecycle)
			}
		})
	}
}

// Overlapping pauses keep receipt paused until the last one resumes.
func TestReceiptStaysPausedUntilEveryPauseResumes(t *testing.T) {
	receiver, cancel, _ := startTestReceiver(t, Config{CasesDir: t.TempDir(), CaseName: "nested-pauses", ListenAddress: "127.0.0.1:0"})
	t.Cleanup(func() { cancel(); _ = receiver.Close() })
	first, second := receiver.PauseReceipt(), receiver.PauseReceipt()
	sender := dialReceiver(t, receiver)
	t.Cleanup(func() { _ = sender.Close() })
	first()
	first()
	time.Sleep(200 * time.Millisecond)
	if active := receiver.Snapshot().ActiveConnections; active != 0 {
		t.Fatalf("active connections with one pause left = %d, want 0", active)
	}
	second()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 1 })
}
