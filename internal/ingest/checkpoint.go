package ingest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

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
	path := filepath.Join(sessionDir, manifestFileName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return manifest{}, fmt.Errorf("inspect committed ingestion manifest")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return manifest{}, fmt.Errorf("read committed ingestion manifest")
	}
	var state manifest
	if err := json.Unmarshal(data, &state); err != nil {
		return manifest{}, fmt.Errorf("decode committed ingestion manifest")
	}
	if state.Version != manifestVersion || state.CaseName != caseName || state.SessionID == "" {
		return manifest{}, fmt.Errorf("committed ingestion manifest identity is invalid")
	}
	normalizeManifestAdditions(&state)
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
		sources = append(sources, Source{
			Name: source.Name, Path: path, Hostname: source.Hostname, ScanID: source.ScanID,
			Records: source.Records, Bytes: source.Bytes, Diagnostics: source.Diagnostics, Fallback: source.Fallback,
		})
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
