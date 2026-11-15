package ingest

import (
	"sort"
	"time"
)

// maxNamedIdleHosts bounds the hosts an ActiveConnectionsError names.
const maxNamedIdleHosts = 5

// beginFrame and endFrame mark the frame that a connection carries. A
// connection without one has a nil state only in tests that drive a handler
// without registering its connection.
func (c *connectionState) beginFrame() {
	if c != nil {
		c.lastFrame.Store(time.Now().UnixNano())
		c.inFrame.Store(true)
	}
}

func (c *connectionState) endFrame() {
	if c != nil {
		c.lastFrame.Store(time.Now().UnixNano())
		c.inFrame.Store(false)
	}
}

// idle reports whether the connection has carried no frame for age: none is
// being read or processed, and the latest ended, or the connection was taken,
// age or longer before now. A sender that stops in the middle of a frame is
// not idle; the frame timeout ends its connection.
func (c *connectionState) idle(now time.Time, age time.Duration) bool {
	return !c.inFrame.Load() && now.Sub(time.Unix(0, c.lastFrame.Load())) >= age
}

// idleConnections counts the idle sender connections.
func (r *Receiver) idleConnections(now time.Time) int {
	r.connectionsMu.Lock()
	defer r.connectionsMu.Unlock()
	idle := 0
	for _, connection := range r.connections {
		if connection.idle(now, r.cfg.IdleConnectionAge) {
			idle++
		}
	}
	return idle
}

// activeConnectionsErrorLocked returns the ActiveConnectionsError a seal is
// refused with while sender connections are open, or nil while none is. The
// caller holds r.mu, which keeps senders from connecting and the scans from
// changing.
func (r *Receiver) activeConnectionsErrorLocked(now time.Time) error {
	r.connectionsMu.Lock()
	defer r.connectionsMu.Unlock()
	if len(r.connections) == 0 {
		return nil
	}
	refusal := &ActiveConnectionsError{Connections: len(r.connections), IdleAge: r.cfg.IdleConnectionAge}
	hosts := make(map[string]struct{})
	for _, connection := range r.connections {
		if !connection.idle(now, r.cfg.IdleConnectionAge) {
			continue
		}
		refusal.Idle++
		for key := range connection.scanKeys {
			if scan := r.state.Scans[key]; scan != nil && scan.Hostname != "" {
				hosts[scan.Hostname] = struct{}{}
			}
		}
	}
	for host := range hosts {
		refusal.IdleHosts = append(refusal.IdleHosts, host)
	}
	sort.Strings(refusal.IdleHosts)
	if len(refusal.IdleHosts) > maxNamedIdleHosts {
		refusal.IdleHosts = refusal.IdleHosts[:maxNamedIdleHosts]
	}
	return refusal
}
