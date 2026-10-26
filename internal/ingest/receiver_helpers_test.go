package ingest

import (
	"os"
	"testing"
	"time"
)

// processFrame handles one frame without a connection. Production code always
// reads frames from a connection and calls processFrameFrom directly; tests use
// this shorthand to drive the receiver deterministically. Like receiveFrame, it
// holds processMu for reading.
func (r *Receiver) processFrame(frame []byte) {
	r.processMu.RLock()
	defer r.processMu.RUnlock()
	r.processFrameFrom(nil, frame)
}

// readSessionFile reads a file of a receive session that a running receiver
// may replace meanwhile, such as its manifest. Windows refuses to open a file
// while it is being renamed over, so the read retries the errors that
// readCommittedManifest retries.
func readSessionFile(t *testing.T, path string) []byte {
	t.Helper()
	var data []byte
	err := retryTransient(func() (err error) {
		data, err = os.ReadFile(path)
		return err
	}, isTransientFileError, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
