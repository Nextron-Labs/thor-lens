package ingest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// ErrNoReceiveSession means that a case has no receive session: it was
// imported from files, or its session was deleted.
var ErrNoReceiveSession = errors.New("the case has no receive session")

// unidentifiedLogName names the log of the records that named no host or no
// scan ID.
const unidentifiedLogName = "unidentified-records.jsonl"

// ReceivedLog is the THOR log of one received scan as the receiver stored it:
// one JSON record per line, each as its sender wrote it, without transport
// framing, Syslog prefix or insignificant space.
type ReceivedLog struct {
	// ScanRef is the scan's reference in the snapshot. It is empty for the
	// log of the records that named no host or no scan ID.
	ScanRef  string
	Hostname string
	ScanID   string
	// FileName is a file name for the log that is unique among the logs of
	// its session: "<host>_<scan ID>.jsonl".
	FileName string
	// Records and Bytes are what the last checkpoint committed. The spool may
	// hold more while receipt is active; Open reads only the committed bytes.
	Records int64
	Bytes   int64

	path string
}

// ReceivedLogs lists the THOR logs in the receive session of caseName below
// casesDir, sorted by host and scan ID. It reads the last committed manifest,
// takes no session lock and writes nothing, so it works while a receiver has
// the session open, in this process or another, and after the case was
// sealed. A removed scan has no log.
func ReceivedLogs(casesDir, caseName string) ([]ReceivedLog, error) {
	if err := timeline.ValidateCaseName(caseName); err != nil {
		return nil, err
	}
	sessionDir := filepath.Join(casesDir, ".incoming", caseName)
	if _, err := os.Lstat(filepath.Join(sessionDir, manifestFileName)); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoReceiveSession
	}
	state, err := readCommittedManifest(sessionDir, caseName)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(state.Sources))
	for key, source := range state.Sources {
		if source != nil && source.Bytes > 0 {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(left, right int) bool {
		a, b := state.Sources[keys[left]], state.Sources[keys[right]]
		if a.Hostname != b.Hostname {
			return a.Hostname < b.Hostname
		}
		if a.ScanID != b.ScanID {
			return a.ScanID < b.ScanID
		}
		return keys[left] < keys[right]
	})
	logs := make([]ReceivedLog, 0, len(keys))
	taken := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		source := state.Sources[key]
		path, err := sessionSourcePath(sessionDir, source.RelativePath)
		if err != nil {
			return nil, fmt.Errorf("resolve received log: %w", err)
		}
		received := ReceivedLog{
			Hostname: source.Hostname, ScanID: source.ScanID,
			Records: source.Records, Bytes: source.Bytes, path: path,
		}
		base := unidentifiedLogName
		if scan := state.Scans[key]; scan != nil {
			received.ScanRef = scan.ScanRef
			base = safeSourceComponent(source.Hostname) + "_" + safeSourceComponent(source.ScanID) + ".jsonl"
		}
		received.FileName = uniqueLogName(base, taken)
		logs = append(logs, received)
	}
	return logs, nil
}

// uniqueLogName returns base, or base with a counter before its extension
// when taken already holds the name, and adds what it returns to taken. Names
// are compared without case, as Windows and macOS compare file names.
func uniqueLogName(base string, taken map[string]struct{}) string {
	name := base
	stem := strings.TrimSuffix(base, ".jsonl")
	for counter := 2; ; counter++ {
		folded := strings.ToLower(name)
		if _, used := taken[folded]; !used {
			taken[folded] = struct{}{}
			return name
		}
		name = stem + "_" + strconv.Itoa(counter) + ".jsonl"
	}
}

// Open returns the committed records of the log. The reader ends after Bytes
// bytes, which is the end of a record, even while the receiver appends to the
// spool. A scan that was removed since ReceivedLogs listed it fails with an
// error that wraps os.ErrNotExist.
func (l ReceivedLog) Open() (io.ReadCloser, error) {
	info, err := os.Lstat(l.path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < l.Bytes {
		return nil, errors.New("received log does not match its checkpoint")
	}
	file, err := os.Open(l.path)
	if err != nil {
		return nil, err
	}
	return committedLog{Reader: io.NewSectionReader(file, 0, l.Bytes), Closer: file}, nil
}

type committedLog struct {
	io.Reader
	io.Closer
}
