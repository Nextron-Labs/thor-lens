package ingest

import (
	"net"
	"net/netip"
	"time"

	"github.com/rs/zerolog/log"
)

// The causes of a degraded session health that no scan carries. A rejected
// frame is charged to the scans of its connection (see chargeRejectionLocked);
// these are left to the session, for the analyst to acknowledge (see
// AcknowledgeHealth).
const (
	// A record that names no host or scan.
	healthCauseUnidentifiedRecords = "unidentified_records"
	// A record of a scan past a scan limit.
	healthCauseRefusedRecords = "refused_records"
	// Receipt stopped after a storage failure and continued in a later run.
	healthCauseReceiptInterrupted = "receipt_interrupted"
	// A rejected frame that recovery found in the diagnostics, or a spool
	// tail that recovery could not attribute.
	healthCauseRecoveredRejections = "recovered_rejections"
	// A rejected frame of a connection whose scans the session does not list.
	healthCauseRejectedFrames = "rejected_frames"
)

// addHealthCause degrades the session health for cause.
func (m *manifest) addHealthCause(cause string) {
	if m.HealthCauses == nil {
		m.HealthCauses = make(map[string]int64)
	}
	m.HealthCauses[cause]++
	m.Health = maxHealth(m.Health, HealthDegraded)
}

// remoteIP returns the IP address of a sender, without the zone that names
// the interface of a link-local sender, and IPv4 for an IPv4-mapped one.
func remoteIP(remote net.Addr) (netip.Addr, bool) {
	if remote == nil {
		return netip.Addr{}, false
	}
	host, _, err := net.SplitHostPort(remote.String())
	if err != nil {
		return netip.Addr{}, false
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return address.WithZone("").Unmap(), true
}

// peerAddress is the address the receiver records for a sender, or "".
// The port is left out: a sender that reconnects is the same sender.
func peerAddress(remote net.Addr) string {
	if address, ok := remoteIP(remote); ok {
		return address.String()
	}
	return ""
}

// recordPeerLocked records the sender of a record of the scan key that
// connection carried. The caller holds r.mu.
func (r *Receiver) recordPeerLocked(connection net.Conn, key string) {
	scan := r.state.Scans[key]
	if scan == nil || connection == nil {
		return
	}
	peer := ""
	r.connectionsMu.Lock()
	if state := r.connections[connection]; state != nil {
		if !state.peerRead {
			state.peer, state.peerRead = peerAddress(connection.RemoteAddr()), true
		}
		peer = state.peer
	}
	r.connectionsMu.Unlock()
	if peer == "" {
		return
	}
	if scan.FirstPeer == "" {
		scan.FirstPeer = peer
	} else if peer != scan.FirstPeer {
		scan.SeveralPeers = true
	}
	scan.LastPeer = peer
}

// chargeRejectionLocked charges a frame the receiver rejected on connection
// to the scans the connection carried: the frame may hold their evidence, so
// none of them is eligible for population statistics any more (see
// summaryFromManifest), while every other scan is. A frame on a connection
// that carried no scan, such as a port probe, is noise: it is counted in
// UnattributedFrames and changes no scan. A nil connection charges nothing:
// its caller has. The caller holds r.mu.
func (r *Receiver) chargeRejectionLocked(connection net.Conn) {
	if connection == nil {
		return
	}
	r.connectionsMu.Lock()
	var keys []string
	if state := r.connections[connection]; state != nil {
		keys = make([]string, 0, len(state.scanKeys))
		for key := range state.scanKeys {
			keys = append(keys, key)
		}
	}
	r.connectionsMu.Unlock()
	if len(keys) == 0 {
		r.state.UnattributedFrames++
		return
	}
	charged := false
	for _, key := range keys {
		if scan := r.state.Scans[key]; scan != nil {
			scan.RejectedFrames++
			r.dirtyKeys[key] = struct{}{}
			charged = true
		}
	}
	if !charged {
		// The connection's scans have no record the session counts: their
		// first records were refused or not stored, or they were removed.
		r.state.addHealthCause(healthCauseRejectedFrames)
	}
}

// transportChangedLocked reports whether the transport counters changed
// since the last checkpoint took them (see checkpointTransportLocked).
func (r *Receiver) transportChangedLocked() bool {
	return r.state.DeniedConnections != r.deniedConnections.Load() ||
		r.state.TransportErrors != r.transportErrors.Load()
}

const (
	connectionLogInterval = time.Minute
	connectionLogBurst    = 20
)

// connectionLog paces the log lines of one kind of sender connection, accepted
// or denied: at most connectionLogBurst a minute. It counts the connections it
// leaves out and names their number in its next line. Serve owns it.
type connectionLog struct {
	windowStart time.Time
	logged      int
	unlogged    int
}

// next reports whether a connection at now gets a log line, and how many
// connections went unlogged before it.
func (l *connectionLog) next(now time.Time) (bool, int) {
	if now.Sub(l.windowStart) >= connectionLogInterval {
		l.windowStart = now
		l.logged = 0
	}
	if l.logged >= connectionLogBurst {
		l.unlogged++
		return false, 0
	}
	l.logged++
	unlogged := l.unlogged
	l.unlogged = 0
	return true, unlogged
}

// logConnection logs a sender connection that Serve accepted or denied, with
// its address, as connections allows.
func (r *Receiver) logConnection(connections *connectionLog, remote net.Addr, accepted bool) {
	ok, unlogged := connections.next(time.Now())
	if !ok {
		return
	}
	address := peerAddress(remote)
	if address == "" && remote != nil {
		address = remote.String()
	}
	if accepted {
		log.Info().Str("case", r.cfg.CaseName).Str("sender", address).Int("unlogged_before", unlogged).
			Msg("Network ingestion accepted a sender connection")
		return
	}
	log.Warn().Str("case", r.cfg.CaseName).Str("sender", address).Int("unlogged_before", unlogged).
		Msg("Network ingestion denied a sender connection from outside the allowed networks")
}
