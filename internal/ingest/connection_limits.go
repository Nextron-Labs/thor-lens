package ingest

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// sourceAddress names the sender of a connection for the per-source
// connection limit: its IP address without the port, an IPv4 address in IPv6
// form as IPv4. A peer that names no IP address is named as it is.
func sourceAddress(remote net.Addr) string {
	if remote == nil {
		return ""
	}
	if address, err := netip.ParseAddrPort(remote.String()); err == nil {
		return address.Addr().Unmap().String()
	}
	return remote.String()
}

// refusalWarnings limits the warnings about refused sender connections to one
// per key and minute. It forgets the keys every minute, so it holds at most
// the keys refused within one minute.
type refusalWarnings struct {
	mu      sync.Mutex
	started time.Time
	warned  map[string]struct{}
}

// due reports whether a refusal under key is to be logged now.
func (w *refusalWarnings) due(key string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.warned == nil || now.Sub(w.started) >= acceptWarningInterval {
		w.started, w.warned = now, make(map[string]struct{})
	}
	if _, warned := w.warned[key]; warned {
		return false
	}
	w.warned[key] = struct{}{}
	return true
}

// warnRefusedConnection logs that a connection from source was refused,
// because the source held its share of connections (perSource) or the
// receiver held all it takes. The first is logged once a minute per source
// address, the second once a minute: the counters count every refusal.
func (r *Receiver) warnRefusedConnection(source string, perSource bool) {
	now := time.Now()
	if perSource {
		if r.sourceLimitWarnings.due(source, now) {
			log.Warn().Str("case", r.cfg.CaseName).Str("source", source).
				Int("max_connections_per_source", r.cfg.MaxConnectionsPerSource).
				Int64("source_limit_refusals", r.sourceLimitRefusals.Load()).
				Msg("Network ingestion refused a THOR sender connection: its source address already holds the connections one source may hold")
		}
		return
	}
	if r.connectionLimitWarnings.due("", now) {
		log.Warn().Str("case", r.cfg.CaseName).Str("source", source).
			Int("max_connections", r.cfg.MaxConnections).
			Msg("Network ingestion refused a THOR sender connection: the receiver already holds the connections it takes")
	}
}

// releaseSourceLocked gives up a connection of source. The caller holds
// connectionsMu.
func (r *Receiver) releaseSourceLocked(source string) {
	if r.sourceConnections[source] <= 1 {
		delete(r.sourceConnections, source)
		return
	}
	r.sourceConnections[source]--
}
