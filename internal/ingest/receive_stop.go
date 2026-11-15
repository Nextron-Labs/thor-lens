package ingest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

// receiveStopFileName is the stop marker: a file in the session directory
// that holds the public error of a receive failure that the manifest could not
// record. Open moves it into the manifest and removes it.
const receiveStopFileName = "receive-failed"

// recordReceiveStopLocked records on disk that receipt stopped, without
// checkpointing anything received after the last checkpoint: it re-reads the
// manifest on disk, marks it receive_failed with the public error and writes
// it back. A restart then replays the spool tails from the same checkpoint and
// resumes the session as degraded. If the manifest cannot be read or written,
// it writes the stop marker instead. stopUnrecorded is set when neither is on
// disk.
func (r *Receiver) recordReceiveStopLocked() {
	committed, err := readCommittedManifest(r.sessionDir, r.cfg.CaseName)
	if err == nil {
		markReceiveStopped(&committed, r.state.Error)
		err = saveManifestHeader(r.sessionDir, committed)
	}
	if err == nil {
		r.stopUnrecorded = false
		return
	}
	markerErr := writeReceiveStopMarker(r.sessionDir, r.state.Error)
	r.stopUnrecorded = markerErr != nil
	if r.stopUnrecorded {
		log.Error().Err(errors.Join(err, markerErr)).Str("case", r.cfg.CaseName).
			Msg("Network ingestion could not record that receiving stopped; until it can, a restart reports the session as of its last checkpoint")
	}
}

// markReceiveStopped records a receive failure on state, as failLocked does
// in memory. A state that records a stop already keeps its first reason, and
// a seal that the finalizer took over is left to Open.
func markReceiveStopped(state *manifest, message string) {
	switch state.Lifecycle {
	case LifecycleReceiveFailed, LifecycleFinalizing, LifecyclePublished:
		return
	}
	state.Lifecycle = LifecycleReceiveFailed
	state.Health = HealthFailed
	state.Error = message
}

// writeReceiveStopMarker creates the stop marker. It needs neither a copy of
// the manifest nor a rename, so it can succeed where a checkpoint fails, on a
// full disk for example. The marker counts once it exists, even if its message
// cannot be written; one that exists already records a stop too.
func writeReceiveStopMarker(sessionDir, message string) error {
	path := filepath.Join(sessionDir, receiveStopFileName)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, _ = file.WriteString(message + "\n")
	_ = file.Sync()
	_ = file.Close()
	_ = syncDirectory(sessionDir)
	return nil
}

// adoptReceiveStopMarker moves the stop marker of an earlier run into state
// and the manifest on disk, and then removes the marker, so the rest of Open
// sees the stop as if failLocked had recorded it on the manifest. A crash
// before the removal moves it again; the stop is recorded once either way.
func adoptReceiveStopMarker(sessionDir string, state *manifest) error {
	path := filepath.Join(sessionDir, receiveStopFileName)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect receive stop marker: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("receive stop marker is not a protected regular file")
	}
	markReceiveStopped(state, readReceiveStopMessage(path))
	if err := saveManifestHeader(sessionDir, *state); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove receive stop marker: %w", err)
	}
	if err := syncDirectory(sessionDir); err != nil {
		return fmt.Errorf("sync ingestion session directory: %w", err)
	}
	return nil
}

// readReceiveStopMessage returns the first line of the stop marker, or a
// generic reason when the marker holds none.
func readReceiveStopMessage(path string) string {
	const generic = "receiving stopped in an earlier run"
	file, err := os.Open(path)
	if err != nil {
		return generic
	}
	defer file.Close()
	line, err := bufio.NewReader(io.LimitReader(file, 512)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return generic
	}
	if message := strings.TrimSpace(line); message != "" {
		return message
	}
	return generic
}
