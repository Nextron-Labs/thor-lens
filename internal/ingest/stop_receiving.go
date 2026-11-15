package ingest

import "github.com/rs/zerolog/log"

// StopReceipt stops receiving without sealing, at the operator's request, so
// that a session that a sender keeps connected can be sealed. It closes the
// listener, so a sender that connects again is refused, and every sender
// connection, and returns once their handlers have ended. As when the service
// stops, a frame that was still being read on one of them is discarded, and a
// frame read in full is stored. The session stays open: it can be sealed, and
// the next start of the service receives into it again. Receipt cannot be
// resumed in the same process.
//
// A receiver that does not receive, because it was stopped, sealed or failed,
// is left as it is.
func (r *Receiver) StopReceipt() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	listener := r.listener
	if listener == nil || r.state.Lifecycle != LifecycleOpen {
		r.mu.Unlock()
		return nil
	}
	r.listener = nil
	r.receiptStopped = true
	r.mu.Unlock()

	// As Close does, close shutdown before the connections: their handlers
	// then count what they see as the receiver's doing, frames waiting for
	// budget and senders waiting for a paused receipt stop waiting, and
	// Serve returns.
	r.shutdownOnce.Do(func() { close(r.shutdown) })
	_ = listener.Close()
	connections := r.activeConnections()
	r.closeConnections()
	r.connectionsWG.Wait()
	// Close logs what it ended itself; these were ended here.
	discarded := r.discardedFrames.Swap(0)
	r.interruptedConnections.Store(0)
	log.Warn().Str("case", r.cfg.CaseName).Int("connections", connections).Int64("discarded_frames", discarded).
		Msg("Network ingestion stopped receiving at the operator's request; the session stays open for sealing, and the next start of THOR Lens receives into it again")
	return nil
}
