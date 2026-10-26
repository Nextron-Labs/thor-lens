package server

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

const idleTickCase = "idle-tick"

// idleTickStack is a receiver-only service as serve wires it: a case host
// without an explicit case, a durable receiver, and its live projection.
type idleTickStack struct {
	host     *caseHost
	receiver *ingest.Receiver
	counter  *countingCheckpointReceiver
	service  *ingestionService
}

// countingCheckpointReceiver counts committed checkpoint reads and receiver
// snapshots. It runs afterRead once, after the next checkpoint read and
// before the caller can use it.
type countingCheckpointReceiver struct {
	*ingest.Receiver
	reads     atomic.Int64
	snapshots atomic.Int64
	mu        sync.Mutex
	afterRead func()
}

func (r *countingCheckpointReceiver) Snapshot() ingest.Snapshot {
	r.snapshots.Add(1)
	return r.Receiver.Snapshot()
}

func (r *countingCheckpointReceiver) CommittedCheckpoint() (ingest.Checkpoint, error) {
	r.reads.Add(1)
	checkpoint, err := r.Receiver.CommittedCheckpoint()
	r.mu.Lock()
	afterRead := r.afterRead
	r.afterRead = nil
	r.mu.Unlock()
	if afterRead != nil {
		afterRead()
	}
	return checkpoint, err
}

func (r *countingCheckpointReceiver) setAfterRead(afterRead func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.afterRead = afterRead
}

func openIdleTickStack(tb testing.TB) *idleTickStack {
	tb.Helper()
	casesDir := filepath.Join(tb.TempDir(), "cases")
	host, err := newCaseHost(Config{
		CasesDir: casesDir, IngestListen: "127.0.0.1:0", IngestCase: idleTickCase, IngestLogTimezone: "UTC",
		MCPPort: 0, ScenarioDir: filepath.Join(tb.TempDir(), "scenarios"),
	})
	if err != nil {
		tb.Fatal(err)
	}
	receiver, err := ingest.Open(ingest.Config{
		CasesDir: casesDir, CaseName: idleTickCase, ListenAddress: "127.0.0.1:0",
		Finalize: host.finalizeReceivedCase,
	})
	if err != nil {
		tb.Fatal(err)
	}
	counter := &countingCheckpointReceiver{Receiver: receiver}
	service, err := newIngestionService(host, counter, idleTickCase, receiver.Snapshot().ListenAddress, "", "tcp")
	if err != nil {
		_ = receiver.Close()
		tb.Fatal(err)
	}
	host.installIngestionService(service)
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	tb.Cleanup(sync.OnceFunc(func() {
		cancel()
		host.Close()
		select {
		case <-serveDone:
		case <-time.After(testWaitTimeout):
			tb.Error("receiver did not stop")
		}
	}))
	return &idleTickStack{host: host, receiver: receiver, counter: counter, service: service}
}

// receiveScans sends one record for each of count new scans over one
// connection and waits until the receiver has committed them. The final
// Snapshot takes the receiver lock that every manifest publication holds, so
// the publication that the checkpoint read observed has also returned.
func (s *idleTickStack) receiveScans(tb testing.TB, first, count int) {
	tb.Helper()
	var records strings.Builder
	for index := first; index < first+count; index++ {
		host := fmt.Sprintf("HOST%05d", index)
		records.WriteString(receivedScanTestRecord("THOR assessment", "Warning", "Files", host, "scan", "finding", `{}`))
		records.WriteByte('\n')
	}
	connection, err := net.DialTimeout("tcp", s.receiver.Snapshot().ListenAddress, time.Second)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := connection.Write([]byte(records.String())); err != nil {
		_ = connection.Close()
		tb.Fatal(err)
	}
	if err := connection.Close(); err != nil {
		tb.Fatal(err)
	}
	want := int64(first + count)
	deadline := time.Now().Add(testWaitTimeout)
	for {
		checkpoint, err := s.receiver.CommittedCheckpoint()
		if err == nil && checkpoint.Summary.Records == want && s.receiver.Snapshot().ActiveConnections == 0 {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("receiver did not commit %d records: %v", want, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// tick runs one projection loop iteration and returns the materialized
// record count.
func (s *idleTickStack) tick(tb testing.TB) int64 {
	tb.Helper()
	if err := s.service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		tb.Fatalf("projection tick: %v", err)
	}
	session := s.service.state().Session
	if session == nil || session.ProjectionStatus != "current" {
		tb.Fatalf("projection after the tick = %#v, want current", session)
	}
	return session.MaterializedRecords
}

// Once the projection has caught up and the receiver case is active, a tick
// reads the committed checkpoint only after the receiver has committed
// something new, and takes no receiver snapshot, which copies every scan.
func TestIdleProjectionTickReadsNoUnchangedCheckpoint(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.receiveScans(t, 0, 3)
	if records := stack.tick(t); records != 3 {
		t.Fatalf("materialized records = %d, want 3", records)
	}
	stack.tick(t)
	if state := stack.host.appState(); state.ActiveCase == nil || state.ActiveCase.Name != idleTickCase {
		t.Fatalf("active case = %#v, want the receiver case", state.ActiveCase)
	}
	reads, snapshots := stack.counter.reads.Load(), stack.counter.snapshots.Load()
	for range 5 {
		if err := stack.service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
			t.Fatalf("idle projection tick: %v", err)
		}
	}
	if reads := stack.counter.reads.Load() - reads; reads != 0 {
		t.Errorf("five idle ticks read the committed checkpoint %d times, want 0", reads)
	}
	if snapshots := stack.counter.snapshots.Load() - snapshots; snapshots != 0 {
		t.Errorf("five idle ticks took %d receiver snapshots, want 0", snapshots)
	}
}

// After the projection has gone idle, the first tick after a new commit
// projects it.
func TestIdleProjectionTickProjectsEveryCommittedChange(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.receiveScans(t, 0, 1)
	if records := stack.tick(t); records != 1 {
		t.Fatalf("materialized records = %d, want 1", records)
	}
	for round := 1; round <= 5; round++ {
		for range 3 {
			stack.tick(t)
		}
		stack.receiveScans(t, round, 1)
		if records := stack.tick(t); records != int64(round+1) {
			t.Fatalf("round %d: the first tick after the commit materialized %d records, want %d", round, records, round+1)
		}
	}
}

// A commit that lands while a tick reads the checkpoint, which it then finds
// already projected, is projected by the next tick.
func TestIdleProjectionTickProjectsACommitDuringItsCheckpointRead(t *testing.T) {
	stack := openIdleTickStack(t)
	stack.receiveScans(t, 0, 1)
	if records := stack.tick(t); records != 1 {
		t.Fatalf("materialized records = %d, want 1", records)
	}
	stack.counter.setAfterRead(func() { stack.receiveScans(t, 1, 1) })
	if records := stack.tick(t); records != 1 {
		t.Fatalf("the tick that read the checkpoint before the commit materialized %d records, want 1", records)
	}
	if records := stack.tick(t); records != 2 {
		t.Fatalf("the next tick materialized %d records, want 2", records)
	}
}

// BenchmarkIdleProjectionTick measures one projection tick of a receiver-only
// service whose live case has caught up with every received scan: the work
// the service repeats every 250 ms while nothing arrives. Receiving the scans
// dominates the setup; it syncs each new source spool.
func BenchmarkIdleProjectionTick(b *testing.B) {
	for _, scans := range []int{100, 1000} {
		b.Run(fmt.Sprintf("scans=%d", scans), func(b *testing.B) {
			stack := openIdleTickStack(b)
			stack.receiveScans(b, 0, scans)
			if records := stack.tick(b); records != int64(scans) {
				b.Fatalf("materialized records = %d, want %d", records, scans)
			}
			stack.tick(b)
			ctx := context.Background()
			b.ResetTimer()
			for range b.N {
				if err := stack.service.projectCommittedAndMaybeActivate(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
