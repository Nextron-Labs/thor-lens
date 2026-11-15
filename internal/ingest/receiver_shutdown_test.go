package ingest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const receiverStoppedWarning = "Network ingestion receiver stopped while THOR senders were connected"

// Stopping the receiver ends the connections of senders that are still
// connected, over TLS also those still in their handshake. That is the
// receiver's doing, not a transport error: the service log gets one warning
// with the number of connections instead. A connection that the sender resets
// is still a transport error.
func TestCloseDoesNotCountConnectedSendersAsTransportErrors(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		name := map[bool]string{false: "tcp", true: "tls"}[useTLS]
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			cfg := Config{CasesDir: t.TempDir(), CaseName: "close-connected-" + name, ListenAddress: "127.0.0.1:0"}
			if useTLS {
				// The idle senders never send a ClientHello, so their handshakes
				// wait until Close ends them.
				cfg.TLSCertFile, cfg.TLSKeyFile = writeTestCertificate(t)
				cfg.HandshakeTimeout = time.Minute
			}
			receiver, cancel, serveDone := startTestReceiver(t, cfg)
			reset := dialReceiver(t, receiver)
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 1 })
			if err := reset.(*net.TCPConn).SetLinger(0); err != nil {
				t.Fatalf("SetLinger: %v", err)
			}
			_ = reset.Close()
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
				return snapshot.TransportErrors == 1 && snapshot.ActiveConnections == 0
			})
			for range 3 {
				idle := dialReceiver(t, receiver)
				defer idle.Close()
			}
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.ActiveConnections == 3 })
			cancel()
			if err := receiver.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			<-serveDone
			if closed := receiver.Snapshot(); closed.TransportErrors != 1 {
				t.Errorf("transport errors after Close = %d, want 1 (the reset connection)", closed.TransportErrors)
			}

			reopened, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer reopened.Close()
			if snapshot := reopened.Snapshot(); snapshot.TransportErrors != 1 || snapshot.ConnectionsAccepted != 4 {
				t.Errorf("after reopen: transport errors = %d, connections accepted = %d, want 1 and 4",
					snapshot.TransportErrors, snapshot.ConnectionsAccepted)
			}
			entry := logs.find(receiverStoppedWarning)
			if entry == nil {
				t.Fatalf("Close logged no %q warning:\n%s", receiverStoppedWarning, logs)
			}
			if entry["level"] != "warn" || entry["connections"] != float64(3) || entry["discarded_frames"] != float64(0) {
				t.Errorf("receiver stopped warning = %v, want level warn, 3 connections, 0 discarded frames", entry)
			}
		})
	}
}

// Stopping the receiver while a sender is in the middle of a frame discards
// the part received so far. The frame was not rejected: it neither degrades
// the session nor keeps a session whose scans all report complete from being
// sealed normally.
func TestCloseDuringAPartialFrameDoesNotDegradeTheSession(t *testing.T) {
	logs := captureLogs(t)
	cfg := Config{
		CasesDir: t.TempDir(), CaseName: "close-mid-frame", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { return nil },
	}
	// The handler can notice the shutdown at more than one point while it
	// reads a frame, so stop the receiver several times.
	const rounds = 8
	for round := range rounds {
		receiver, cancel, serveDone := startTestReceiver(t, cfg)
		connection := dialReceiver(t, receiver)
		hostname := fmt.Sprintf("HOST%d", round)
		cutOff := v3Record("THOR assessment", "Info", "Files", hostname, "next", "cut off", `{}`)
		// One write, so the handler has the start of the cut-off frame once
		// it has received the complete scan.
		sent := strings.Join(completeScan(hostname, "scan"), "\n") + "\n" + cutOff[:len(cutOff)/2]
		if _, err := io.WriteString(connection, sent); err != nil {
			t.Fatalf("round %d: send: %v", round, err)
		}
		waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
			return snapshot.Records == int64(5*(round+1)) && snapshot.ActiveConnections == 1
		})
		cancel()
		if err := receiver.Close(); err != nil {
			t.Fatalf("round %d: Close: %v", round, err)
		}
		<-serveDone
		_ = connection.Close()
	}

	reopened, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	snapshot := reopened.Snapshot()
	if snapshot.Records != 5*rounds || snapshot.Rejected != 0 || snapshot.Diagnostics != 0 ||
		snapshot.TransportErrors != 0 || snapshot.Health != HealthHealthy {
		t.Errorf("after %d stops during a partial frame: records=%d rejected=%d diagnostics=%d transport errors=%d health=%s, want %d records, nothing rejected and health %s",
			rounds, snapshot.Records, snapshot.Rejected, snapshot.Diagnostics, snapshot.TransportErrors, snapshot.Health,
			5*rounds, HealthHealthy)
	}
	if err := reopened.Finalize(context.Background(), false); err != nil {
		t.Errorf("Finalize of complete scans after stops during a partial frame = %v, want nil", err)
	}
	entry := logs.find(receiverStoppedWarning)
	if entry == nil {
		t.Fatalf("Close logged no %q warning:\n%s", receiverStoppedWarning, logs)
	}
	if entry["connections"] != float64(1) || entry["discarded_frames"] != float64(1) {
		t.Errorf("receiver stopped warning = %v, want 1 connection and 1 discarded frame", entry)
	}
}

// A frame that the receiver has read before it stops is settled: a record
// that the sender sent in full, or a frame that its sender left incomplete,
// which is rejected evidence. A stop that begins while the frame waits for a
// frame permit must not drop it, because the sender cannot know that it was
// dropped, and Close waits for the connection handlers before its last
// checkpoint. Other frames hold every permit here, so the frame waits for one
// until Close has begun, and nothing but the stop can end that wait.
func TestCloseKeepsAFrameReadBeforeTheStop(t *testing.T) {
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "read before the stop", `{}`)
	for _, test := range []struct {
		name string
		// send writes the frame to the sender's end of the connection, and
		// returns once the receiver has read it.
		send              func(t *testing.T, peer net.Conn)
		records, rejected int64
		health            HealthState
	}{
		{
			name: "read in full", records: 1, health: HealthHealthy,
			send: func(t *testing.T, peer net.Conn) {
				if _, err := io.WriteString(peer, record+"\n"); err != nil {
					t.Fatalf("send: %v", err)
				}
			},
		},
		{
			// Its connection carried no scan, so the frame is noise.
			name: "left incomplete by its sender", rejected: 1, health: HealthHealthy,
			send: func(t *testing.T, peer net.Conn) {
				if _, err := io.WriteString(peer, record[:len(record)/2]); err != nil {
					t.Fatalf("send: %v", err)
				}
				// The frame timeout runs out on the bubble's clock.
				time.Sleep(2 * time.Second)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			captureLogs(t)
			synctest.Test(t, func(t *testing.T) {
				cfg := Config{
					CasesDir: t.TempDir(), CaseName: "stop-after-frame", ListenAddress: "127.0.0.1:0",
					FrameTimeout: time.Second,
				}
				receiver, err := Open(cfg)
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				permits := cap(receiver.framePermits)
				for range permits {
					receiver.framePermits <- struct{}{}
				}
				connection, peer := net.Pipe()
				defer peer.Close()
				if added, _ := receiver.addConnection(connection); !added {
					t.Fatal("the receiver refused the connection")
				}
				go receiver.handleConnection(connection)
				test.send(t, peer)
				// The handler has read the frame and waits for a permit.
				synctest.Wait()
				closed := make(chan error, 1)
				go func() { closed <- receiver.Close() }()
				// Close has stopped the receiver and waits for the handler.
				synctest.Wait()
				for range permits {
					<-receiver.framePermits
				}
				if err := <-closed; err != nil {
					t.Fatalf("Close: %v", err)
				}

				snapshot := receiver.Snapshot()
				if discarded := receiver.discardedFrames.Load(); snapshot.Records != test.records ||
					snapshot.Rejected != test.rejected || snapshot.Health != test.health || discarded != 0 {
					t.Errorf("after Close: records=%d rejected=%d health=%s discarded frames=%d, want records=%d rejected=%d health=%s and none discarded",
						snapshot.Records, snapshot.Rejected, snapshot.Health, discarded, test.records, test.rejected, test.health)
				}
				if disk := readManifest(t, receiver.sessionDir); disk.Records != test.records || disk.Rejected != test.rejected {
					t.Errorf("last checkpoint: records=%d rejected=%d, want records=%d rejected=%d",
						disk.Records, disk.Rejected, test.records, test.rejected)
				}
			})
		})
	}
}

// Close releases the session lock, so another receiver can own the session.
// Finalize on the closed receiver must neither seal the case nor write the
// manifest.
func TestFinalizeAfterCloseReturnsErrClosed(t *testing.T) {
	var seals atomic.Int64
	cfg := Config{
		CasesDir: t.TempDir(), CaseName: "finalize-closed", ListenAddress: "127.0.0.1:0",
		Finalize: func(context.Context, FinalizeRequest) error { seals.Add(1); return nil },
	}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, record := range completeScan("HOST", "scan") {
		receiver.processFrame([]byte(record))
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	owner, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	defer owner.Close()

	if err := receiver.Finalize(context.Background(), false); !errors.Is(err, ErrClosed) {
		t.Errorf("Finalize on a closed receiver = %v, want ErrClosed", err)
	}
	if seals.Load() != 0 {
		t.Errorf("Finalize on a closed receiver ran the finalizer %d times, want 0", seals.Load())
	}
	if state := readManifest(t, owner.sessionDir); state.Lifecycle != LifecycleOpen || state.FinalizedAt != nil {
		t.Errorf("manifest after Finalize on the closed receiver: lifecycle %s, finalized at %v, want %s and none",
			state.Lifecycle, state.FinalizedAt, LifecycleOpen)
	}
	if err := owner.Finalize(context.Background(), false); err != nil {
		t.Errorf("Finalize by the receiver that owns the session = %v, want nil", err)
	}
}

// writeTestCertificate writes a self-signed certificate for 127.0.0.1 and its
// key, and returns their paths.
func writeTestCertificate(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for path, block := range map[string]*pem.Block{
		certFile: {Type: "CERTIFICATE", Bytes: certificate},
		keyFile:  {Type: "PRIVATE KEY", Bytes: privateKey},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return certFile, keyFile
}
