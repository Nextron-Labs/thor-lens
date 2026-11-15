package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"
)

// manifestPublications counts renameManifest calls in this process. Each call
// adds one when it returns, after it has replaced the manifest file or failed
// to, so a new manifest is in place before the count announces it.
var manifestPublications atomic.Uint64

// CommittedGeneration returns a number that changes whenever a receiver in
// this process has published a manifest. A caller that reads it before
// CommittedCheckpoint and later reads the same number knows that no
// publication has returned in between, so it may keep that checkpoint instead
// of reading it again; the first read after a publication returns sees a new
// number. Changes to source spools by anything but the receiver go unnoticed.
func (r *Receiver) CommittedGeneration() uint64 {
	return manifestPublications.Load()
}

// CommittedCheckpoint reads the last atomically published receiver manifest
// and resolves its sources after the read. It never takes a Receiver lock and
// therefore cannot make network receipt wait for a live indexer. The returned
// byte counts are prefix limits, not claims about the current physical EOF.
func (r *Receiver) CommittedCheckpoint() (Checkpoint, error) {
	state, err := readCommittedManifest(r.sessionDir, r.cfg.CaseName)
	if err != nil {
		return Checkpoint{}, err
	}
	sources, err := r.trustedSourcesForManifest(state)
	if err != nil {
		return Checkpoint{}, err
	}
	return Checkpoint{
		Summary: summaryFromManifest(state, state.DeniedConnections, state.TransportErrors),
		Sources: sources,
	}, nil
}

func readCommittedManifest(sessionDir, caseName string) (manifest, error) {
	return readCommittedManifestFile(filepath.Join(sessionDir, manifestFileName), caseName, os.ReadFile, isTransientFileError, time.Sleep)
}

// readCommittedManifestFile reads the manifest at path with read, and the
// committed prefix of the scan log it names. This read runs without a
// receiver lock, so on Windows it can overlap saveManifest renaming a new
// manifest over the file, and inspecting or opening the file then fails with
// a sharing violation or access denied. Both steps retry the errors that
// transient accepts, as renameWithRetry does; elsewhere transient accepts none
// and each step runs once. A scan log is only ever written in place, never
// renamed over; when a compaction removed it after the manifest was read, the
// manifest is read again.
func readCommittedManifestFile(path, caseName string, read func(string) ([]byte, error), transient func(error) bool, sleep func(time.Duration)) (manifest, error) {
	for attempt := 1; ; attempt++ {
		state, err := readCommittedManifestHeader(path, caseName, read, transient, sleep)
		if err != nil {
			return manifest{}, err
		}
		if state.Version == manifestVersion {
			err = readScanLog(filepath.Dir(path), &state)
		}
		if err == nil {
			normalizeManifestAdditions(&state)
			return state, nil
		}
		if !errors.Is(err, os.ErrNotExist) || attempt == scanLogReadAttempts {
			return manifest{}, fmt.Errorf("read committed ingestion scan log")
		}
	}
}

// readCommittedManifestHeader reads the manifest at path, as
// readCommittedManifestFile does, without the scan log.
func readCommittedManifestHeader(path, caseName string, read func(string) ([]byte, error), transient func(error) bool, sleep func(time.Duration)) (manifest, error) {
	var info os.FileInfo
	err := retryTransient(func() (err error) {
		info, err = os.Lstat(path)
		return err
	}, transient, sleep)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return manifest{}, fmt.Errorf("inspect committed ingestion manifest")
	}
	var data []byte
	err = retryTransient(func() (err error) {
		data, err = read(path)
		return err
	}, transient, sleep)
	if err != nil {
		return manifest{}, fmt.Errorf("read committed ingestion manifest")
	}
	var state manifest
	if err := json.Unmarshal(data, &state); err != nil {
		return manifest{}, fmt.Errorf("decode committed ingestion manifest")
	}
	if (state.Version != manifestVersion && state.Version != manifestVersionSingleFile) ||
		state.CaseName != caseName || state.SessionID == "" {
		return manifest{}, fmt.Errorf("committed ingestion manifest identity is invalid")
	}
	if state.Health == "" {
		state.Health = HealthHealthy
	}
	return state, nil
}

func (r *Receiver) trustedSourcesForManifest(state manifest) ([]Source, error) {
	sources := make([]Source, 0, len(state.Sources)+1)
	appendSource := func(source *manifestSource) error {
		if source == nil || source.Bytes == 0 {
			return nil
		}
		path, err := r.sourcePath(source.RelativePath)
		if err != nil {
			return fmt.Errorf("resolve committed ingestion source")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() < source.Bytes {
			return fmt.Errorf("committed ingestion source is unavailable")
		}
		sources = append(sources, Source{SourceEvidence: source.SourceEvidence, Path: path})
		return nil
	}
	keys := make([]string, 0, len(state.Sources))
	for key := range state.Sources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := appendSource(state.Sources[key]); err != nil {
			return nil, err
		}
	}
	if err := appendSource(state.Diagnostic); err != nil {
		return nil, err
	}
	return sources, nil
}
