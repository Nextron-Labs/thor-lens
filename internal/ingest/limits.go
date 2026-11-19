package ingest

import (
	"errors"
	"fmt"
	"net"

	"github.com/rs/zerolog/log"
)

// DefaultMaxDiagnosticBytes bounds the diagnostic spool: room for a dozen
// frames of the largest default size, or thousands of small ones.
const DefaultMaxDiagnosticBytes = 64 << 20

// errDiagnosticsFull is appendDiagnostic's answer to a frame that would take
// the diagnostic spool past its limit.
var errDiagnosticsFull = errors.New("receiver diagnostics reached their limit")

// errNoSpace marks a spool append that failed because the disk is full and
// left the spool as it was, so that receipt can continue once there is room.
var errNoSpace = errors.New("the disk is full")

// validateLimits applies the defaults of the limits on what senders store
// and checks their ranges.
func validateLimits(cfg *Config) error {
	if cfg.MaxDiagnosticBytes == 0 {
		cfg.MaxDiagnosticBytes = DefaultMaxDiagnosticBytes
	}
	if cfg.MaxDiagnosticBytes < 0 {
		return fmt.Errorf("maximum diagnostic bytes must not be negative")
	}
	if cfg.MaxScans == 0 {
		cfg.MaxScans = DefaultMaxScans
	}
	if cfg.MaxScans < 1 || cfg.MaxScans > MaximumScans {
		return fmt.Errorf("maximum scans must be between 1 and %d", MaximumScans)
	}
	if cfg.MaxScansPerConnection == 0 {
		cfg.MaxScansPerConnection = min(DefaultMaxScansPerConnection, cfg.MaxScans)
	}
	if cfg.MaxScansPerConnection < 1 || cfg.MaxScansPerConnection > cfg.MaxScans {
		return fmt.Errorf("maximum scans per connection must be between 1 and the maximum scans (%d)", cfg.MaxScans)
	}
	if cfg.MaxSessionBytes < 0 || cfg.MinFreeBytes < 0 {
		return fmt.Errorf("the session byte limit and the free space to leave must not be negative")
	}
	if cfg.MinFreeBytes > 0 && cfg.FreeSpace == nil {
		return fmt.Errorf("the free space to leave needs a way to read the free space")
	}
	return nil
}

// limitsLocked returns the limits for a snapshot. The caller holds r.mu.
func (r *Receiver) limitsLocked() Limits {
	return Limits{
		MaxScans: r.cfg.MaxScans, MaxScansPerConnection: r.cfg.MaxScansPerConnection,
		MaxDiagnosticBytes: r.cfg.MaxDiagnosticBytes,
		MaxSessionBytes:    r.cfg.MaxSessionBytes, MinFreeBytes: r.cfg.MinFreeBytes,
		RefusedRecords: r.state.RefusedRecords, UnstoredDiagnostics: r.state.UnstoredDiagnostics,
		Paused: r.spacePause != nil, PauseReason: r.spaceReason,
	}
}

// Receipt pauses while the session holds its byte limit, while the volume of
// the session has less than the free space to leave, or after a write found
// the disk full. A paused receiver holds every frame: a sender's connection
// stays open and its next frame waits, unread, until there is room again, so
// that nothing a sender sends is lost to the pause. checkSpace, which the
// flush loop runs at every tick, resumes receipt once there is.

// waitForSpace returns once receipt is not paused, or false when the receiver
// stops first. A connection's handler calls it before it reads a frame.
func (r *Receiver) waitForSpace() bool {
	for {
		r.mu.RLock()
		paused := r.spacePause
		r.mu.RUnlock()
		if paused == nil {
			return true
		}
		select {
		case <-paused:
		case <-r.shutdown:
			r.recordInterruptedConnection(false)
			return false
		}
	}
}

// checkSpace pauses or resumes receipt for space, from the session's bytes and
// the free space of its volume.
func (r *Receiver) checkSpace() {
	r.mu.RLock()
	need := r.cfg.MinFreeBytes
	if r.diskFull {
		// Room for the frames that may be in progress at once.
		need = max(need, int64(r.cfg.MaxInFlightFrames)*int64(r.cfg.MaxRecordBytes))
	}
	idle := need == 0 && r.cfg.MaxSessionBytes == 0 && r.spacePause == nil
	r.mu.RUnlock()
	if idle {
		return
	}
	checkFree := need > 0 && r.cfg.FreeSpace != nil
	var free uint64
	var freeErr error
	if checkFree {
		free, freeErr = r.cfg.FreeSpace(r.sessionDir)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Lifecycle != LifecycleOpen {
		return
	}
	switch {
	case r.cfg.MaxSessionBytes > 0 && r.state.Bytes >= r.cfg.MaxSessionBytes:
		r.pauseForSpaceLocked(sessionLimitReason(r.cfg.MaxSessionBytes))
	case checkFree && freeErr != nil:
		// Without the free space the pause is kept, or not started.
		log.Debug().Err(freeErr).Str("case", r.cfg.CaseName).Msg("Network ingestion could not read the free disk space")
	case checkFree && free < uint64(need):
		reason := fmt.Sprintf("less than %s are free on the disk of the cases directory", byteCount(need))
		if r.diskFull {
			reason = "the disk of the cases directory is full"
		}
		r.pauseForSpaceLocked(reason)
	default:
		r.resumeForSpaceLocked()
	}
}

func sessionLimitReason(limit int64) string {
	return fmt.Sprintf("the session reached its limit of %s stored", byteCount(limit))
}

// byteCount writes a limit in MiB, the unit of the serve flags, when it is a
// whole number of them.
func byteCount(value int64) string {
	if value >= 1<<20 && value%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", value>>20)
	}
	return fmt.Sprintf("%d bytes", value)
}

// checkSessionBytesLocked pauses receipt once a record took the session to its
// byte limit, before its sender's next frame.
func (r *Receiver) checkSessionBytesLocked() {
	if r.cfg.MaxSessionBytes > 0 && r.state.Bytes >= r.cfg.MaxSessionBytes {
		r.pauseForSpaceLocked(sessionLimitReason(r.cfg.MaxSessionBytes))
	}
}

// noSpaceLocked pauses receipt after a write found the disk full, and reports
// whether checkSpace can tell when there is room again. Without FreeSpace it
// cannot, and the caller stops receipt as for any other write failure.
func (r *Receiver) noSpaceLocked() bool {
	if r.cfg.FreeSpace == nil {
		return false
	}
	r.diskFull = true
	r.pauseForSpaceLocked("the disk of the cases directory is full")
	return true
}

func (r *Receiver) pauseForSpaceLocked(reason string) {
	if r.spacePause == nil {
		r.spacePause = make(chan struct{})
		log.Warn().Str("case", r.cfg.CaseName).Str("reason", reason).
			Msg("Network ingestion paused receipt; senders wait until there is room again")
	}
	r.spaceReason = reason
}

func (r *Receiver) resumeForSpaceLocked() {
	r.diskFull = false
	if r.spacePause == nil {
		return
	}
	close(r.spacePause)
	r.spacePause = nil
	r.spaceReason = ""
	log.Info().Str("case", r.cfg.CaseName).Msg("Network ingestion resumed receipt")
}

// scanLimitRefusalLocked returns why a record of the scan key on connection
// is refused, or "" when it is not: the connection carries as many other
// scans as it may, or the scan would be one more than the session may hold.
// A record of a scan the session holds, or that the connection carried, is
// always taken. The connection of a Thunderstorm service has no limit of its
// own: it carries the collections of every host that submits files, as its
// normal load, and only the session limit bounds them. The caller holds r.mu.
func (r *Receiver) scanLimitRefusalLocked(connection net.Conn, key string) string {
	if connection != nil {
		r.connectionsMu.Lock()
		state := r.connections[connection]
		full := false
		if state != nil {
			_, carried := state.scanKeys[key]
			full = !carried && !state.thunderstorm && len(state.scanKeys) >= r.cfg.MaxScansPerConnection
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
		// A refused scan is missing from the session, not from the scans of
		// its connection: the session carries the cause.
		r.state.addHealthCause(healthCauseRefusedRecords)
		r.markDirtyLocked(nil)
	}
	r.mu.Unlock()
	r.recordDiagnosticFrame(nil, frame, reason)
}
