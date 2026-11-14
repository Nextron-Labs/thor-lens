package ingest

import (
	"fmt"
	"net"
)

// validateLimits applies the defaults of the limits on what senders store
// and checks their ranges.
func validateLimits(cfg *Config) error {
	if cfg.MaxScans == 0 {
		cfg.MaxScans = defaultMaxScans
	}
	if cfg.MaxScans < 1 || cfg.MaxScans > maximumScans {
		return fmt.Errorf("maximum scans must be between 1 and %d", maximumScans)
	}
	if cfg.MaxScansPerConnection == 0 {
		cfg.MaxScansPerConnection = min(defaultMaxScansPerConnection, cfg.MaxScans)
	}
	if cfg.MaxScansPerConnection < 1 || cfg.MaxScansPerConnection > cfg.MaxScans {
		return fmt.Errorf("maximum scans per connection must be between 1 and the maximum scans (%d)", cfg.MaxScans)
	}
	return nil
}

// limitsLocked returns the limits for a snapshot. The caller holds r.mu.
func (r *Receiver) limitsLocked() Limits {
	return Limits{
		MaxScans: r.cfg.MaxScans, MaxScansPerConnection: r.cfg.MaxScansPerConnection,
		RefusedRecords: r.state.RefusedRecords,
	}
}

// scanLimitRefusalLocked returns why a record of the scan key on connection
// is refused, or "" when it is not: the connection carries as many other
// scans as it may, or the scan would be one more than the session may hold.
// A record of a scan the session holds, or that the connection carried, is
// always taken. The caller holds r.mu.
func (r *Receiver) scanLimitRefusalLocked(connection net.Conn, key string) string {
	if connection != nil {
		r.connectionsMu.Lock()
		state := r.connections[connection]
		full := false
		if state != nil {
			_, carried := state.scanKeys[key]
			full = !carried && len(state.scanKeys) >= r.cfg.MaxScansPerConnection
		}
		r.connectionsMu.Unlock()
		if full {
			return fmt.Sprintf("record refused: its connection reached the scan limit of %d scans per connection", r.cfg.MaxScansPerConnection)
		}
	}
	if r.state.Scans[key] != nil || r.newSources[key] != nil {
		return ""
	}
	held := len(r.state.Scans)
	for pending := range r.newSources {
		if pending != "ambiguous" && r.state.Scans[pending] == nil {
			held++
		}
	}
	if held >= r.cfg.MaxScans {
		return fmt.Sprintf("record refused: the session reached the scan limit of %d scans", r.cfg.MaxScans)
	}
	return ""
}

// refuseRecord keeps a record that a scan limit refused as a receiver
// diagnostic, with the reason, and counts it.
func (r *Receiver) refuseRecord(frame []byte, reason string) {
	r.mu.Lock()
	if r.state.Lifecycle == LifecycleOpen {
		r.state.RefusedRecords++
		r.markDirtyLocked(nil)
	}
	r.mu.Unlock()
	r.recordDiagnosticFrame(frame, reason)
}
