package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// sourceLimitRefusals reads the count of connections refused for the
// per-source limit from the snapshot's JSON, as a client reads it.
func sourceLimitRefusals(t *testing.T, snapshot Snapshot) int64 {
	t.Helper()
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var counters struct {
		SourceLimitRefusals int64 `json:"source_limit_refusals"`
	}
	if err := json.Unmarshal(encoded, &counters); err != nil {
		t.Fatal(err)
	}
	return counters.SourceLimitRefusals
}

// One source address cannot take every connection: by default it may hold
// half of them. A connection beyond that is closed, counted apart from
// transport errors, and does not change receiver health; a connection that
// ends frees its place for the next one.
func TestConnectionsFromOneSourceAddressAreLimited(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "source-limit", ListenAddress: "127.0.0.1:0", MaxConnections: 4,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	connections := make([]net.Conn, 0, 3)
	for index := range 3 {
		connection := dialReceiver(t, receiver)
		defer connection.Close()
		connections = append(connections, connection)
		// Every connection from 127.0.0.1 is taken, refused or failed before
		// the next one is made.
		waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
			return int64(snapshot.ActiveConnections)+snapshot.TransportErrors+sourceLimitRefusals(t, snapshot) == int64(index+1)
		})
	}
	snapshot := receiver.Snapshot()
	if refused := sourceLimitRefusals(t, snapshot); snapshot.ActiveConnections != 2 || refused != 1 ||
		snapshot.ConnectionsAccepted != 2 || snapshot.TransportErrors != 0 || snapshot.Health != HealthHealthy {
		t.Fatalf("3 connections from one address with 4 allowed in all: active=%d refused for the source limit=%d accepted=%d transport errors=%d health=%s, want 2, 1, 2, 0 and %s",
			snapshot.ActiveConnections, refused, snapshot.ConnectionsAccepted, snapshot.TransportErrors, snapshot.Health, HealthHealthy)
	}
	requireClosedByReceiver(t, connections[2])

	_ = connections[0].Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 1 })
	next := dialReceiver(t, receiver)
	defer next.Close()
	fmt.Fprintf(next, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`))
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 && snapshot.ActiveConnections == 2 })
}

func TestMaxConnectionsPerSourceDefaultsToHalfTheConnections(t *testing.T) {
	for _, test := range []struct {
		connections, perSource, want int
	}{
		{connections: 0, perSource: 0, want: defaultMaxConnections / 2},
		{connections: 4, perSource: 0, want: 2},
		{connections: 1, perSource: 0, want: 1},
		{connections: 4, perSource: 4, want: 4},
		{connections: 4, perSource: 1, want: 1},
	} {
		cfg, _, err := validateConfig(Config{
			CasesDir: t.TempDir(), CaseName: "case", ListenAddress: "127.0.0.1:0",
			MaxConnections: test.connections, MaxConnectionsPerSource: test.perSource,
		})
		if err != nil || cfg.MaxConnectionsPerSource != test.want {
			t.Errorf("%d connections, %d per source: per source = %d, %v; want %d",
				test.connections, test.perSource, cfg.MaxConnectionsPerSource, err, test.want)
		}
	}
	for _, perSource := range []int{-1, 5} {
		if _, _, err := validateConfig(Config{
			CasesDir: t.TempDir(), CaseName: "case", ListenAddress: "127.0.0.1:0",
			MaxConnections: 4, MaxConnectionsPerSource: perSource,
		}); err == nil {
			t.Errorf("%d connections per source of 4 accepted", perSource)
		}
	}
}

// Every refused connection is counted, but the warning that names the source
// address is written once a minute per address.
func TestSourceLimitRefusalsAreLoggedOnceAMinutePerAddress(t *testing.T) {
	logs := captureLogs(t)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "source-limit-log", ListenAddress: "127.0.0.1:0", MaxConnectionsPerSource: 1,
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()
	held := dialReceiver(t, receiver)
	defer held.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 1 })
	for range 3 {
		refused := dialReceiver(t, receiver)
		requireClosedByReceiver(t, refused)
		_ = refused.Close()
	}
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.SourceLimitRefusals == 3 })
	output := logs.String()
	if warnings := strings.Count(output, "its source address already holds the connections one source may hold"); warnings != 1 ||
		!strings.Contains(output, `"source":"127.0.0.1"`) || !strings.Contains(output, `"max_connections_per_source":1`) {
		t.Fatalf("%d warnings for 3 refused connections from 127.0.0.1, want 1 naming the address and the limit:\n%s", warnings, output)
	}
}

// A seal is refused while a sender is connected, and the refusal says which
// connections have carried nothing for IdleConnectionAge and the hosts whose
// scans they carried. StopReceipt closes the listener and every connection
// without sealing; the session can be sealed then, and the connections it
// ended are neither transport errors nor rejected frames.
func TestStopReceiptEndsIdleConnectionsThatKeepTheSealRefused(t *testing.T) {
	logs := captureLogs(t)
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "stop-receiving", ListenAddress: "127.0.0.1:0",
		IdleConnectionAge: time.Hour,
		Finalize:          func(context.Context, FinalizeRequest) error { return nil },
	})
	defer func() { cancel(); receiver.Close() }()
	finished := dialReceiver(t, receiver)
	defer finished.Close()
	fmt.Fprint(finished, strings.Join(completeScan("HOST-A", "scan-a"), "\n")+"\n")
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 5 })
	// The sender of the finished scan has sent nothing for two hours: once
	// its last frame has ended, its end moves back.
	var finishedState *connectionState
	for finishedState == nil || finishedState.inFrame.Load() {
		receiver.connectionsMu.Lock()
		for _, state := range receiver.connections {
			finishedState = state
		}
		receiver.connectionsMu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	finishedState.lastFrame.Store(time.Now().Add(-2 * time.Hour).UnixNano())
	partial := dialReceiver(t, receiver)
	defer partial.Close()
	record := v3Record("THOR assessment", "Info", "Files", "HOST-B", "scan-b", "one", `{}`)
	fmt.Fprint(partial, record[:len(record)/2])
	// Stopping discards the half record only once the receiver has begun to
	// read it: wait until the second connection is inside a frame.
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		receiver.connectionsMu.Lock()
		defer receiver.connectionsMu.Unlock()
		for _, state := range receiver.connections {
			if state != finishedState && state.inFrame.Load() {
				return snapshot.ActiveConnections == 2
			}
		}
		return false
	})
	if snapshot.IdleConnections != 1 || snapshot.ReceiptStopped {
		t.Fatalf("before stopping: idle connections=%d receipt stopped=%t, want 1 and false", snapshot.IdleConnections, snapshot.ReceiptStopped)
	}

	err := receiver.Finalize(context.Background(), false)
	var refusal *ActiveConnectionsError
	if !errors.Is(err, ErrActiveConnections) || !errors.As(err, &refusal) || refusal.Connections != 2 ||
		refusal.Idle != 1 || refusal.IdleAge != time.Hour || !slices.Equal(refusal.IdleHosts, []string{"HOST-A"}) {
		t.Fatalf("seal with an idle and a sending connection = %#v (%v), want 2 connections, 1 idle for an hour on HOST-A", refusal, err)
	}

	if err := receiver.StopReceipt(); err != nil {
		t.Fatalf("StopReceipt: %v", err)
	}
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve after StopReceipt = %v, want nil", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("Serve did not return after StopReceipt")
	}
	requireClosedByReceiver(t, finished)
	requireClosedByReceiver(t, partial)
	snapshot = receiver.Snapshot()
	if snapshot.ActiveConnections != 0 || snapshot.Transport != TransportClosed || !snapshot.ReceiptStopped ||
		snapshot.Lifecycle != LifecycleOpen || snapshot.TransportErrors != 0 || snapshot.Rejected != 0 || snapshot.Health != HealthHealthy {
		t.Fatalf("after StopReceipt: %#v, want no connections, transport closed, receipt stopped, open, no transport errors or rejected frames and healthy", snapshot)
	}
	if again, err := net.DialTimeout("tcp", snapshot.ListenAddress, time.Second); err == nil {
		_ = again.Close()
		t.Fatal("a sender connected after StopReceipt")
	}
	if err := receiver.StopReceipt(); err != nil {
		t.Fatalf("StopReceipt again: %v", err)
	}
	if !strings.Contains(logs.String(), `"connections":2,"discarded_frames":1`) {
		t.Errorf("stop log does not count 2 connections and 1 discarded frame:\n%s", logs.String())
	}

	if err := receiver.Finalize(context.Background(), false); err != nil {
		t.Fatalf("seal after StopReceipt: %v", err)
	}
	if snapshot := receiver.Snapshot(); snapshot.Lifecycle != LifecyclePublished || snapshot.ReceiptStopped {
		t.Fatalf("after the seal: lifecycle=%s receipt stopped=%t, want %s and false", snapshot.Lifecycle, snapshot.ReceiptStopped, LifecyclePublished)
	}
}

func TestSourceAddressIsTheIPAddressWithoutThePort(t *testing.T) {
	for _, test := range []struct {
		remote net.Addr
		want   string
	}{
		{remote: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9443}, want: "192.0.2.1"},
		{remote: &net.TCPAddr{IP: net.ParseIP("::ffff:192.0.2.1"), Port: 9443}, want: "192.0.2.1"},
		{remote: &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 9443}, want: "2001:db8::1"},
		{remote: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Zone: "eth0", Port: 9443}, want: "fe80::1%eth0"},
		{remote: &net.UnixAddr{Name: "receiver.sock", Net: "unix"}, want: "receiver.sock"},
	} {
		if got := sourceAddress(test.remote); got != test.want {
			t.Errorf("sourceAddress(%v) = %q, want %q", test.remote, got, test.want)
		}
	}
}
