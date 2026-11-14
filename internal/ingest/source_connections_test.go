package ingest

import (
	"encoding/json"
	"fmt"
	"net"
	"testing"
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
