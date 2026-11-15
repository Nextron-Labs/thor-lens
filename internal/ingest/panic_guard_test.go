package ingest

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A frame whose parse panics is kept as a receiver diagnostic, like a frame
// that is not a record, and the frames after it on the same connection are
// received. The panic value is not written to the session.
func TestReceiverKeepsAFrameWhoseParsePanicsAsADiagnostic(t *testing.T) {
	parse := recordParser
	recordParser = func(frame []byte) ([]byte, recordEnvelope, error) {
		if bytes.Contains(frame, []byte("panic-on-parse")) {
			panic("test: record parse panicked")
		}
		return parse(frame)
	}
	t.Cleanup(func() { recordParser = parse })
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "parse-panic", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	connection := dialReceiver(t, receiver)
	for _, frame := range []string{
		v3Record("THOR message", "Info", "Startup", "HOST", "scan", "before", `{}`),
		v3Record("THOR assessment", "Alert", "Files", "HOST", "scan", "panic-on-parse", `{}`),
		v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "after", `{}`),
	} {
		fmt.Fprintf(connection, "%s\n", frame)
	}
	_ = connection.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 2 && snapshot.Rejected == 1 && snapshot.ActiveConnections == 0
	})
	// The rejected frame is charged to the scan its connection carried, not to
	// the session (see chargeRejectionLocked).
	if snapshot.TransportErrors != 0 || snapshot.Health != HealthHealthy ||
		len(snapshot.Scans) != 1 || snapshot.Scans[0].RejectedFrames != 1 || snapshot.Scans[0].PopulationEligible {
		t.Fatalf("snapshot = %#v, want the panicking frame as a diagnostic charged to its scan and no transport error", snapshot)
	}
	diagnostics := string(readSessionFile(t, filepath.Join(receiver.sessionDir, diagnosticFileName)))
	if !strings.Contains(diagnostics, "internal error") || strings.Contains(diagnostics, "test: record parse panicked") {
		t.Fatalf("receiver diagnostics = %s, want the frame kept for an internal error without the panic value", diagnostics)
	}
}

// panicOnReadListener hands out connections whose reads panic while it is
// armed, and plain connections otherwise.
type panicOnReadListener struct {
	net.Listener
	armed atomic.Bool
}

func (l *panicOnReadListener) Accept() (net.Conn, error) {
	connection, err := l.Listener.Accept()
	if err != nil || !l.armed.Load() {
		return connection, err
	}
	return panicOnReadConn{connection}, nil
}

type panicOnReadConn struct{ net.Conn }

func (panicOnReadConn) Read([]byte) (int, error) { panic("test: connection read panicked") }

// A panic on a connection's goroutine closes that connection and counts a
// transport error. The receiver goes on serving other connections.
func TestReceiverEndsOnlyTheConnectionThatPanics(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "connection-panic", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.mu.Lock()
	listener := &panicOnReadListener{Listener: receiver.listener}
	listener.armed.Store(true)
	receiver.listener = listener
	receiver.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- receiver.Serve(ctx) }()
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	panicking := dialReceiver(t, receiver)
	defer panicking.Close()
	waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.TransportErrors == 1 && snapshot.ActiveConnections == 0
	})

	listener.armed.Store(false)
	connection := dialReceiver(t, receiver)
	fmt.Fprintf(connection, "%s\n", v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "after", `{}`))
	_ = connection.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.Records == 1 && snapshot.ActiveConnections == 0
	})
	if snapshot.TransportErrors != 1 || snapshot.Rejected != 0 || snapshot.Health != HealthHealthy {
		t.Fatalf("snapshot = %#v, want one transport error and a healthy session", snapshot)
	}
}
