package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// A failed checkpoint stops the receiver. Once the fault clears, neither the
// periodic flush, a seal retry nor Close may write the failed receiver's
// in-memory state: the last good manifest stays the recovery boundary, and
// reopening replays the spool tail from it. The stop itself is recorded on
// that manifest once it can be written again, at the latest when the receiver
// stops, so the reopened session is not healthy. The log names the underlying
// error while the public error stays redacted.
func TestPersistenceFailureKeepsLastCheckpointAndLogsCause(t *testing.T) {
	for _, test := range []struct {
		name string
		// keepFlushLoop leaves the periodic checkpoint running after the
		// failure. Otherwise it is stopped once the fault cleared, so after
		// that only action could write.
		keepFlushLoop bool
		action        func(*testing.T, *Receiver)
	}{
		{
			name: "flush loop", keepFlushLoop: true,
			action: func(*testing.T, *Receiver) { time.Sleep(5 * checkpointInterval) },
		},
		{
			name: "seal retry",
			action: func(t *testing.T, receiver *Receiver) {
				if err := receiver.Finalize(context.Background(), true); err == nil {
					t.Error("Finalize after a persistence failure succeeded")
				}
			},
		},
		{
			name: "close",
			action: func(t *testing.T, receiver *Receiver) {
				if err := receiver.Close(); err != nil {
					t.Errorf("Close after a persistence failure = %v", err)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			cfg := Config{
				CasesDir: t.TempDir(), CaseName: "persist-failure", ListenAddress: "127.0.0.1:0",
				Finalize: func(context.Context, FinalizeRequest) error { return nil },
			}
			receiver, err := Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer receiver.Close()
			receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "one", `{}`)))
			receiver.mu.Lock()
			err = receiver.flushLocked()
			receiver.mu.Unlock()
			if err != nil {
				t.Fatalf("checkpoint first record: %v", err)
			}

			// The manifest is replaced through a temporary file in the session
			// directory. A read-only session directory therefore fails the next
			// checkpoint, as ENOSPC or EIO would, while the spool stays writable.
			restore := makeReadOnly(t, receiver.sessionDir)
			receiver.processFrame([]byte(v3Record("THOR assessment", "Info", "Files", "HOST", "scan", "two", `{}`)))
			failed := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
				return snapshot.Lifecycle == LifecycleReceiveFailed
			})
			restore()
			if !test.keepFlushLoop {
				receiver.stopFlushLoop()
			}
			test.action(t, receiver)
			_ = receiver.Close()

			if disk := readManifest(t, receiver.sessionDir); disk.Records != 1 || disk.Lifecycle != LifecycleReceiveFailed ||
				disk.Error != "could not checkpoint received THOR records" {
				t.Errorf("manifest after the fault cleared: records=%d lifecycle=%s error=%q, want the last checkpoint (records=1) with the stop",
					disk.Records, disk.Lifecycle, disk.Error)
			}
			if failed.Error != "could not checkpoint received THOR records" {
				t.Errorf("public error = %q, want the redacted call-site text", failed.Error)
			}
			if entry := logs.find("could not checkpoint received THOR records"); entry == nil {
				t.Errorf("no log entry for the failed checkpoint; logs:\n%s", logs)
			} else if cause, _ := entry["error"].(string); entry["level"] != "error" ||
				!strings.Contains(cause, "permission denied") || !strings.Contains(cause, receiver.sessionDir) {
				t.Errorf("logged failure = %v, want level error and the underlying error with its path", entry)
			}
			// The read-only directory took neither the stop nor the stop marker
			// until the fault cleared.
			if entry := logs.find("could not record that receiving stopped"); entry == nil || entry["level"] != "error" {
				t.Errorf("logged unrecorded stop = %v, want level error; logs:\n%s", entry, logs)
			}

			// Reopening replays the spool tail after the last checkpoint.
			recovered, err := Open(cfg)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer recovered.Close()
			if snapshot := recovered.Snapshot(); snapshot.Records != 2 || snapshot.Lifecycle != LifecycleOpen || snapshot.Health != HealthDegraded {
				t.Errorf("reopened receiver: records=%d lifecycle=%s health=%s, want records=2 lifecycle=open health=degraded",
					snapshot.Records, snapshot.Lifecycle, snapshot.Health)
			}
		})
	}
}

// The spool open helpers return the path with the error, as os.OpenFile does,
// so a logged failure says which spool could not be opened.
func TestNoFollowOpenErrorsNameThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "source.jsonl")
	for name, open := range map[string]func(string, os.FileMode) (*os.File, error){
		"append": openAppendNoFollow, "write": openWriteNoFollow,
	} {
		file, err := open(path, 0o600)
		if err == nil {
			_ = file.Close()
			t.Fatalf("%s: opened a file in a missing directory", name)
		}
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) || pathErr.Path != path || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: error = %#v (%v), want an *os.PathError for %s that is os.ErrNotExist", name, err, err, path)
		}
	}
}

// makeReadOnly removes write permission from dir and returns a function that
// restores it. It skips the test where permissions are not enforced (root).
func makeReadOnly(t *testing.T, dir string) func() {
	t.Helper()
	restore := func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("restore permissions: %v", err)
		}
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if probe, err := os.CreateTemp(dir, "probe-*"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		restore()
		t.Skip("directory permissions are not enforced for this user")
	}
	return restore
}

// readManifest decodes the manifest in sessionDir as it is on disk, which a
// running receiver may be replacing (see readSessionFile), with the sources
// and scans of the scan log it names.
func readManifest(t *testing.T, sessionDir string) manifest {
	t.Helper()
	data := readSessionFile(t, filepath.Join(sessionDir, manifestFileName))
	var state manifest
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Version == manifestVersion {
		if err := readScanLog(sessionDir, &state); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

// logBuffer collects zerolog JSON lines written by receiver goroutines.
type logBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// find returns the first entry whose message contains text.
func (b *logBuffer) find(text string) map[string]any {
	for _, line := range strings.Split(b.String(), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		if message, _ := entry["message"].(string); strings.Contains(message, text) {
			return entry
		}
	}
	return nil
}

// captureLogs redirects the global logger for one test. Call it before Open
// and close every receiver before the test ends: the restore must not race a
// receiver goroutine that logs.
func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	logs := &logBuffer{}
	previous := log.Logger
	log.Logger = zerolog.New(logs)
	t.Cleanup(func() { log.Logger = previous })
	return logs
}
