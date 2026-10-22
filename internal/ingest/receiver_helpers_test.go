package ingest

// processFrame handles one frame without a connection. Production code always
// reads frames from a connection and calls processFrameFrom directly; tests use
// this shorthand to drive the receiver deterministically.
func (r *Receiver) processFrame(frame []byte) {
	r.processFrameFrom(nil, frame)
}
