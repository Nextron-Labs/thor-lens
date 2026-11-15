//go:build windows

package importer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These tests run only on Windows, in the Windows job of the Go test
// workflow. os.Open shares a file for reading and writing but not for
// deletion, and while such a handle is open Windows refuses to replace the
// file. The server reads meta.json and the diagnostics report that way, and
// a virus scanner may open any file the live importer writes.

// holdLiveFileOpen opens path as os.Open does and closes it after hold.
func holdLiveFileOpen(t *testing.T, path string, hold time.Duration) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	timer := time.AfterFunc(hold, func() {
		_ = file.Close()
		close(closed)
	})
	// Windows cannot remove the test's directory while the handle is open.
	t.Cleanup(func() {
		if timer.Stop() {
			_ = file.Close()
			return
		}
		<-closed
	})
}

// The live importer replaces its state files and the diagnostics report by
// a rename, which waits while another handle holds the file open instead of
// failing the projection.
func TestLiveStateRenamesWaitForAnotherHandle(t *testing.T) {
	caseDir := t.TempDir()
	statePath := filepath.Join(caseDir, ".live", liveStateFileName)
	if err := writeAtomicJSON(statePath, map[string]int{"revision": 1}, 0o600); err != nil {
		t.Fatal(err)
	}
	holdLiveFileOpen(t, statePath, 200*time.Millisecond)
	if err := writeAtomicJSON(statePath, map[string]int{"revision": 2}, 0o600); err != nil {
		t.Fatalf("writeAtomicJSON while another handle holds the file open: %v", err)
	}
	var state map[string]int
	if err := json.Unmarshal(readLiveFile(t, statePath), &state); err != nil || state["revision"] != 2 {
		t.Fatalf("state = %v (%v), want revision 2", state, err)
	}

	if err := materializeLiveDiagnostics(caseDir, nil); err != nil {
		t.Fatal(err)
	}
	holdLiveFileOpen(t, filepath.Join(caseDir, importDiagnosticReportName), 200*time.Millisecond)
	if err := materializeLiveDiagnostics(caseDir, nil); err != nil {
		t.Fatalf("materializeLiveDiagnostics while another handle holds the report open: %v", err)
	}
}
