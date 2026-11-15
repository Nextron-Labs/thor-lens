package ingest

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"
)

// The scan log holds the sources, scans and removed scans of a receive session
// (manifest version 2). Each line is one identity's whole state, and the last
// line of an identity wins. A group checkpoint appends the identities that
// changed since the previous one, so what it writes does not grow with the
// scans that changed no more. The manifest names the log and its committed
// length; readers read only that prefix, and a crash leaves at most an
// unread tail that the next write overwrites.
//
// When the log has grown to twice what its last compaction wrote, plus
// scanLogSlack, a checkpoint compacts it: it writes every identity once to a
// new log with a random name, and the next manifest names that log. Every
// full save (saveManifest) compacts too. A name is never used twice, so a log
// that a published manifest names is never written below its committed
// length; old logs are removed once no published manifest can name them.
const (
	scanLogPrefix = "manifest-scans-"
	scanLogSuffix = ".jsonl"
	scanLogSlack  = 1 << 20
	// scanLogReadAttempts bounds how often a reader that holds no receiver
	// lock reads the manifest again because a compaction removed the log
	// that the manifest it read named.
	scanLogReadAttempts = 3
)

// manifestScanLog names the scan log of a version-2 manifest. Bytes is the
// committed length and Base the length of the log's first write, which held
// every identity.
type manifestScanLog struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
	Base  int64  `json:"base"`
}

// scanLogEntry is one line of the scan log: the state of the identity Key.
// A part that is missing is absent from the state.
type scanLogEntry struct {
	Key     string               `json:"key"`
	Source  *manifestSource      `json:"source,omitempty"`
	Scan    *manifestScan        `json:"scan,omitempty"`
	Removed *manifestRemovedScan `json:"removed,omitempty"`
}

// scanLogWrite is data to write at offset of the scan log file.
type scanLogWrite struct {
	file   string
	offset int64
	data   []byte
}

func newScanLogName() (string, error) {
	var value [8]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return scanLogPrefix + hex.EncodeToString(value[:]) + scanLogSuffix, nil
}

// validScanLogName reports whether name is one that newScanLogName returns.
func validScanLogName(name string) bool {
	middle, ok := strings.CutPrefix(name, scanLogPrefix)
	if !ok {
		return false
	}
	middle, ok = strings.CutSuffix(middle, scanLogSuffix)
	if !ok || len(middle) != 16 {
		return false
	}
	_, err := hex.DecodeString(middle)
	return err == nil
}

// scanLogKeys returns every identity of state, sorted.
func scanLogKeys(state manifest) []string {
	keys := make([]string, 0, len(state.Sources)+len(state.RemovedScans))
	seen := make(map[string]struct{}, cap(keys))
	add := func(key string) {
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	for key := range state.Sources {
		add(key)
	}
	for key := range state.Scans {
		add(key)
	}
	for key := range state.RemovedScans {
		add(key)
	}
	sort.Strings(keys)
	return keys
}

// encodeScanLogEntries encodes the state of each identity in keys as one line.
func encodeScanLogEntries(state manifest, keys []string) ([]byte, error) {
	var buffer bytes.Buffer
	for _, key := range keys {
		entry := scanLogEntry{Key: key, Source: state.Sources[key], Scan: state.Scans[key], Removed: state.RemovedScans[key]}
		encoded, err := json.Marshal(entry)
		if err != nil {
			return nil, fmt.Errorf("encode ingestion scan log: %w", err)
		}
		buffer.Write(encoded)
		buffer.WriteByte('\n')
	}
	return buffer.Bytes(), nil
}

// planScanLogWrite returns the write that adds the identities in keys to the
// scan log of state and advances state.ScanLog past it, or, when the log is
// due for compaction, the write that starts a new log with every identity.
// retired is the log that a compaction replaced.
func planScanLogWrite(state *manifest, keys []string) (write scanLogWrite, retired string, err error) {
	if current := state.ScanLog; current != nil && current.File != "" {
		data, err := encodeScanLogEntries(*state, keys)
		if err != nil {
			return scanLogWrite{}, "", err
		}
		if current.Bytes+int64(len(data)) <= 2*current.Base+scanLogSlack {
			write = scanLogWrite{file: current.File, offset: current.Bytes, data: data}
			current.Bytes += int64(len(data))
			return write, "", nil
		}
	}
	return compactScanLog(state)
}

// compactScanLog returns the write that starts a new scan log with every
// identity of state, and points state.ScanLog, in place, at that log.
func compactScanLog(state *manifest) (write scanLogWrite, retired string, err error) {
	name, err := newScanLogName()
	if err != nil {
		return scanLogWrite{}, "", fmt.Errorf("name ingestion scan log: %w", err)
	}
	data, err := encodeScanLogEntries(*state, scanLogKeys(*state))
	if err != nil {
		return scanLogWrite{}, "", err
	}
	if state.ScanLog == nil {
		state.ScanLog = &manifestScanLog{}
	}
	retired = state.ScanLog.File
	*state.ScanLog = manifestScanLog{File: name, Bytes: int64(len(data)), Base: int64(len(data))}
	return scanLogWrite{file: name, offset: 0, data: data}, retired, nil
}

// writeScanLog writes each write at its offset, a write at offset 0 into a
// new log, syncs each log and, when it created one, the session directory.
// A write is idempotent: the same bytes land at the same offset again.
func writeScanLog(sessionDir string, writes []scanLogWrite) error {
	written := make(map[string]struct{})
	created := false
	for _, write := range writes {
		if !validScanLogName(write.file) {
			return errors.New("invalid ingestion scan log name")
		}
		path := filepath.Join(sessionDir, write.file)
		var file *os.File
		var err error
		if write.offset == 0 {
			file, err = openCreateNoFollow(path, 0o600)
			created = true
		} else {
			file, err = openWriteNoFollow(path, 0o600)
		}
		if err != nil {
			return fmt.Errorf("open ingestion scan log: %w", err)
		}
		_, writeErr := file.WriteAt(write.data, write.offset)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			return fmt.Errorf("write ingestion scan log: %w", errors.Join(writeErr, closeErr))
		}
		written[path] = struct{}{}
	}
	for path := range written {
		file, err := openWriteNoFollow(path, 0o600)
		if err != nil {
			return fmt.Errorf("open ingestion scan log: %w", err)
		}
		syncErr := file.Sync()
		closeErr := file.Close()
		if syncErr != nil || closeErr != nil {
			return fmt.Errorf("sync ingestion scan log: %w", errors.Join(syncErr, closeErr))
		}
	}
	if created {
		if err := syncDirectory(sessionDir); err != nil {
			return fmt.Errorf("sync ingestion session directory: %w", err)
		}
	}
	return nil
}

// readScanLog fills the sources, scans and removed scans of state from the
// committed prefix of the scan log it names. An error wraps os.ErrNotExist
// when the log is missing.
func readScanLog(sessionDir string, state *manifest) error {
	if state.ScanLog == nil || !validScanLogName(state.ScanLog.File) || state.ScanLog.Bytes < 0 {
		return errors.New("ingestion manifest names no valid scan log")
	}
	path := filepath.Join(sessionDir, state.ScanLog.File)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("ingestion scan log is not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if int64(len(data)) < state.ScanLog.Bytes {
		return errors.New("ingestion scan log is shorter than its manifest")
	}
	data = data[:state.ScanLog.Bytes]
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return errors.New("ingestion scan log does not end with a whole line")
	}
	state.Sources = make(map[string]*manifestSource)
	state.Scans = make(map[string]*manifestScan)
	state.RemovedScans = make(map[string]*manifestRemovedScan)
	for line := range bytes.Lines(data) {
		var entry scanLogEntry
		if err := json.Unmarshal(line, &entry); err != nil || entry.Key == "" {
			return errors.New("decode ingestion scan log")
		}
		setOrDelete(state.Sources, entry.Key, entry.Source)
		setOrDelete(state.Scans, entry.Key, entry.Scan)
		setOrDelete(state.RemovedScans, entry.Key, entry.Removed)
	}
	return nil
}

func setOrDelete[T any](target map[string]*T, key string, value *T) {
	if value == nil {
		delete(target, key)
		return
	}
	target[key] = value
}

// removeScanLogs removes the scan logs in sessionDir that keep does not name.
// A log that cannot be removed, on Windows because a reader holds it open,
// stays until a later sweep.
func removeScanLogs(sessionDir string, keep ...string) {
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !validScanLogName(name) || !entry.Type().IsRegular() || slices.Contains(keep, name) {
			continue
		}
		if err := os.Remove(filepath.Join(sessionDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Debug().Err(err).Str("scan_log", name).Msg("Network ingestion keeps an old scan log for a later sweep")
		}
	}
}
