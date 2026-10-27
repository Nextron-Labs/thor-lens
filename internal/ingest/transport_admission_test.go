package ingest

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// tlsSenderConfig trusts the receiver's test certificate and nothing else.
func tlsSenderConfig(t *testing.T, certFile string) *tls.Config {
	t.Helper()
	data, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		t.Fatal("test certificate is not PEM")
	}
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func dialTLSReceiver(receiver *Receiver, config *tls.Config) (*tls.Conn, error) {
	dialer := &net.Dialer{Timeout: testWaitTimeout}
	return tls.DialWithDialer(dialer, "tcp", receiver.Snapshot().ListenAddress, config)
}

// requireClosedByReceiver reads from connection until the receiver closes it.
func requireClosedByReceiver(t *testing.T, connection net.Conn) {
	t.Helper()
	if err := connection.SetReadDeadline(time.Now().Add(testWaitTimeout)); err != nil {
		t.Fatal(err)
	}
	// The receiver closes with or without a reset; either ends the copy.
	if _, err := io.Copy(io.Discard, connection); err != nil {
		if timeout := net.Error(nil); errors.As(err, &timeout) && timeout.Timeout() {
			t.Fatal("the receiver did not close the connection")
		}
	}
}

// startTLSTestReceiver starts a receiver with a self-signed certificate and
// returns the configuration a sender that trusts it uses.
func startTLSTestReceiver(t *testing.T, cfg Config) (*Receiver, *tls.Config) {
	t.Helper()
	certFile, keyFile := writeTestCertificate(t)
	cfg.TLSCertFile, cfg.TLSKeyFile = certFile, keyFile
	receiver, cancel, serveDone := startTestReceiver(t, cfg)
	t.Cleanup(func() {
		cancel()
		_ = receiver.Close()
		<-serveDone
	})
	return receiver, tlsSenderConfig(t, certFile)
}

func TestTLSReceiverReceivesRecordsFromAVerifyingSender(t *testing.T) {
	receiver, sender := startTLSTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "tls-records", ListenAddress: "127.0.0.1:0",
	})
	connection, err := dialTLSReceiver(receiver, sender)
	if err != nil {
		t.Fatalf("TLS handshake with the receiver: %v", err)
	}
	defer connection.Close()
	if version := connection.ConnectionState().Version; version < tls.VersionTLS12 {
		t.Fatalf("negotiated TLS version %#x, want TLS 1.2 or later", version)
	}
	if _, err := io.WriteString(connection, strings.Join(completeScan("HOST", "scan"), "\n")+"\n"); err != nil {
		t.Fatalf("send: %v", err)
	}
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 5 })
	if snapshot.Rejected != 0 || snapshot.TransportErrors != 0 || snapshot.ActiveConnections != 1 {
		t.Fatalf("after records over TLS: rejected=%d transport errors=%d active connections=%d, want 0, 0 and 1",
			snapshot.Rejected, snapshot.TransportErrors, snapshot.ActiveConnections)
	}
}

// A sender whose TLS handshake fails is a transport error, not rejected
// evidence: nothing it sends is received, the receiver closes the connection
// and goes on serving other senders.
func TestTLSReceiverCountsFailedHandshakesAsTransportErrors(t *testing.T) {
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "finding", `{}`) + "\n"
	for _, test := range []struct {
		name string
		// connect makes the failing connection. It returns the connection
		// when the receiver is the one to close it, otherwise nil.
		connect func(t *testing.T, receiver *Receiver, sender *tls.Config) net.Conn
	}{
		{
			// THOR configured for TCP against a TCP-TLS receiver.
			name: "plain text",
			connect: func(t *testing.T, receiver *Receiver, _ *tls.Config) net.Conn {
				connection := dialReceiver(t, receiver)
				if _, err := io.WriteString(connection, record); err != nil {
					t.Fatalf("send: %v", err)
				}
				return connection
			},
		},
		{
			// The receiver requires TLS 1.2 or later.
			name: "TLS 1.1",
			connect: func(t *testing.T, receiver *Receiver, sender *tls.Config) net.Conn {
				legacy := sender.Clone()
				legacy.MinVersion, legacy.MaxVersion = tls.VersionTLS10, tls.VersionTLS11
				connection, err := dialTLSReceiver(receiver, legacy)
				if err == nil {
					_ = connection.Close()
					t.Fatal("a TLS 1.1 handshake succeeded")
				}
				return nil
			},
		},
		{
			// A sender that connects and never starts the handshake is dropped
			// after the handshake timeout.
			name: "silent",
			connect: func(t *testing.T, receiver *Receiver, _ *tls.Config) net.Conn {
				return dialReceiver(t, receiver)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			receiver, sender := startTLSTestReceiver(t, Config{
				CasesDir: t.TempDir(), CaseName: "tls-handshake", ListenAddress: "127.0.0.1:0",
				HandshakeTimeout: 200 * time.Millisecond,
			})
			if connection := test.connect(t, receiver, sender); connection != nil {
				defer connection.Close()
				requireClosedByReceiver(t, connection)
			}
			snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
				return snapshot.TransportErrors == 1 && snapshot.ActiveConnections == 0
			})
			if snapshot.Records != 0 || snapshot.Rejected != 0 || snapshot.Diagnostics != 0 || snapshot.Health != HealthHealthy {
				t.Fatalf("after a failed handshake: records=%d rejected=%d diagnostics=%d health=%s, want nothing received and health %s",
					snapshot.Records, snapshot.Rejected, snapshot.Diagnostics, snapshot.Health, HealthHealthy)
			}

			trusted, err := dialTLSReceiver(receiver, sender)
			if err != nil {
				t.Fatalf("TLS handshake after a failed one: %v", err)
			}
			defer trusted.Close()
			if _, err := io.WriteString(trusted, record); err != nil {
				t.Fatalf("send over TLS: %v", err)
			}
			waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.Records == 1 })
		})
	}
}

// A certificate or key that cannot be loaded fails Open before the session is
// held: a corrected configuration opens the same session.
func TestOpenRefusesAnUnusableTLSKeyPairAndReleasesTheSession(t *testing.T) {
	certFile, keyFile := writeTestCertificate(t)
	otherCert, otherKey := writeTestCertificate(t)
	for name, pair := range map[string][2]string{
		"missing certificate": {certFile + ".missing", keyFile},
		"swapped":             {keyFile, certFile},
		"key of another":      {certFile, otherKey},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "tls-pair", ListenAddress: "127.0.0.1:0",
				TLSCertFile: pair[0], TLSKeyFile: pair[1],
			}
			if receiver, err := Open(cfg); err == nil || !strings.Contains(err.Error(), "load receiver TLS certificate") {
				if receiver != nil {
					_ = receiver.Close()
				}
				t.Fatalf("Open with an unusable key pair = %v, want a TLS certificate error", err)
			}
			cfg.TLSCertFile, cfg.TLSKeyFile = otherCert, otherKey
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open with a usable key pair after a refused one: %v", err)
			}
			if err := receiver.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A connection from outside the allowed source CIDRs is closed before
// anything is read from it. It is counted as denied, not as a transport error
// or accepted connection, and the count survives a restart. A loopback
// listener applies the allow list as well when one is given.
func TestConnectionsFromOutsideTheAllowedCIDRsAreDeniedAndCounted(t *testing.T) {
	record := v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "finding", `{}`) + "\n"
	for _, test := range []struct {
		name    string
		allowed []string
		denied  bool
	}{
		{name: "outside", allowed: []string{"10.0.0.0/8"}, denied: true},
		{name: "IPv6 only", allowed: []string{"::1/128"}, denied: true},
		{name: "second CIDR", allowed: []string{"10.0.0.0/8", "127.0.0.0/8"}},
		{name: "host bits and spaces", allowed: []string{" 127.1.2.3/8 "}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{CasesDir: t.TempDir(), CaseName: "cidr", ListenAddress: "127.0.0.1:0", AllowedCIDRs: test.allowed}
			receiver, cancel, serveDone := startTestReceiver(t, cfg)
			for range 2 {
				connection := dialReceiver(t, receiver)
				// A write can fail once the receiver has closed the connection.
				_, _ = io.WriteString(connection, record)
				if test.denied {
					requireClosedByReceiver(t, connection)
				}
				_ = connection.Close()
			}
			var snapshot Snapshot
			if test.denied {
				snapshot = waitSnapshot(t, receiver, func(snapshot Snapshot) bool { return snapshot.DeniedConnections == 2 })
			} else {
				snapshot = waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
					return snapshot.Records == 2 && snapshot.ActiveConnections == 0
				})
			}
			wantDenied, wantAccepted, wantRecords := int64(0), int64(2), int64(2)
			if test.denied {
				wantDenied, wantAccepted, wantRecords = 2, 0, 0
			}
			if snapshot.DeniedConnections != wantDenied || snapshot.ConnectionsAccepted != wantAccepted ||
				snapshot.Records != wantRecords || snapshot.TransportErrors != 0 || snapshot.Health != HealthHealthy {
				t.Fatalf("denied=%d accepted=%d records=%d transport errors=%d health=%s, want %d, %d, %d, 0 and %s",
					snapshot.DeniedConnections, snapshot.ConnectionsAccepted, snapshot.Records, snapshot.TransportErrors,
					snapshot.Health, wantDenied, wantAccepted, wantRecords, HealthHealthy)
			}
			cancel()
			if err := receiver.Close(); err != nil {
				t.Fatal(err)
			}
			<-serveDone

			reopened, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer reopened.Close()
			if denied := reopened.Snapshot().DeniedConnections; denied != wantDenied {
				t.Fatalf("denied connections after a restart = %d, want %d", denied, wantDenied)
			}
		})
	}
}

// A peer address that names no IP address cannot be in an allowed CIDR.
func TestRemoteAllowedDeniesAPeerWithoutAnIPAddress(t *testing.T) {
	receiver := &Receiver{allowedCIDRs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}}
	for _, remote := range []net.Addr{
		&net.UnixAddr{Name: "receiver.sock", Net: "unix"},
		&net.TCPAddr{},
	} {
		if receiver.remoteAllowed(remote) {
			t.Errorf("remoteAllowed(%q) = true, want false", remote)
		}
	}
	if !receiver.remoteAllowed(&net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9443}) {
		t.Error("remoteAllowed denied an IPv4 peer that 0.0.0.0/0 allows")
	}
}

// A link-local IPv6 sender arrives with the zone of the interface it came in
// on, such as fe80::1%eth0. An allowed CIDR names no interface, so the zone
// does not keep out a sender that the CIDR allows.
func TestRemoteAllowedAllowsALinkLocalSenderWhosePrefixIsAllowed(t *testing.T) {
	receiver := &Receiver{allowedCIDRs: []netip.Prefix{netip.MustParsePrefix("fe80::/10")}}
	for _, test := range []struct {
		remote  *net.TCPAddr
		allowed bool
	}{
		{remote: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Zone: "eth0", Port: 9443}, allowed: true},
		{remote: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 9443}, allowed: true},
		{remote: &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 9443}},
		{remote: &net.TCPAddr{IP: net.ParseIP("ff02::1"), Zone: "eth0", Port: 9443}},
	} {
		if got := receiver.remoteAllowed(test.remote); got != test.allowed {
			t.Errorf("remoteAllowed(%s) with fe80::/10 allowed = %t, want %t", test.remote, got, test.allowed)
		}
	}
}
