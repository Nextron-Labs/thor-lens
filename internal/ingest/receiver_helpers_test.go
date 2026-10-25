package ingest

// processFrame handles one frame without a connection. Production code always
// reads frames from a connection and calls processFrameFrom directly; tests use
// this shorthand to drive the receiver deterministically. Like receiveFrame, it
// holds processMu for reading.
func (r *Receiver) processFrame(frame []byte) {
	r.processMu.RLock()
	defer r.processMu.RUnlock()
	r.processFrameFrom(nil, frame)
}
