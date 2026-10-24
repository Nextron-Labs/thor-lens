//go:build windows

package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// These tests run only on Windows, in the Windows job of the Go test
// workflow. os.Open shares a file for reading and writing but not for
// deletion, and while such a handle is open Windows refuses to replace,
// rename or remove the file. The live projector reads the manifest that way
// after every checkpoint, and a virus scanner may open any file the receiver
// writes.

const otherHandleHold = 200 * time.Millisecond

// holdOpen opens path as os.Open does and closes it after hold.
func holdOpen(t *testing.T, path string, hold time.Duration) {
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

// The premise of the tests below: a rename over, a rename of, and a removal
// of a file that another handle holds open fail at once.
func TestWindowsRefusesToReplaceOrRemoveAFileThatIsHeldOpen(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	target := write("target")
	replacement := write("replacement")
	holdOpen(t, target, time.Minute)
	for _, operation := range []struct {
		name string
		run  func() error
	}{
		{"replace", func() error { return os.Rename(replacement, target) }},
		{"rename", func() error { return os.Rename(target, filepath.Join(dir, "moved")) }},
		{"remove", func() error { return os.Remove(target) }},
	} {
		err := operation.run()
		if err == nil {
			t.Errorf("%s succeeded while another handle held the file open", operation.name)
			continue
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Errorf("%s error = %v, want access denied or a sharing violation", operation.name, err)
		}
	}
}

func TestWindowsSharingConflictsAreTransient(t *testing.T) {
	for _, test := range []struct {
		err  error
		want bool
	}{
		{&os.LinkError{Op: "rename", Old: "old", New: "new", Err: windows.ERROR_ACCESS_DENIED}, true},
		{&os.LinkError{Op: "rename", Old: "old", New: "new", Err: windows.ERROR_SHARING_VIOLATION}, true},
		{&os.PathError{Op: "remove", Path: "path", Err: windows.ERROR_SHARING_VIOLATION}, true},
		{&os.PathError{Op: "remove", Path: "path", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		{&os.LinkError{Op: "rename", Old: "old", New: "new", Err: windows.ERROR_DISK_FULL}, false},
	} {
		if got := isTransientFileError(test.err); got != test.want {
			t.Errorf("isTransientFileError(%v) = %t, want %t", test.err, got, test.want)
		}
	}
}

func TestCheckpointWaitsForAnotherHandleOnTheManifest(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "held-manifest", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.stopFlushLoop()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)))

	holdOpen(t, filepath.Join(receiver.sessionDir, manifestFileName), otherHandleHold)
	receiver.mu.Lock()
	err = receiver.flushLocked()
	receiver.mu.Unlock()
	if err != nil {
		t.Fatalf("checkpoint while another handle held the manifest open: %v", err)
	}
	if disk := readManifest(t, receiver.sessionDir); disk.Records != 1 || len(disk.Sources) != 1 {
		t.Errorf("manifest after the checkpoint lists %d records and %d sources, want 1 and 1", disk.Records, len(disk.Sources))
	}
}

func TestDiscardWaitsForAnotherHandleOnTheRemovedSpool(t *testing.T) {
	receiver, err := Open(Config{CasesDir: t.TempDir(), CaseName: "held-spool", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer receiver.Close()
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-A", "scan-a", "started", `{}`)))
	receiver.processFrame([]byte(v3Record("THOR message", "Info", "Startup", "HOST-B", "scan-b", "started", `{}`)))
	removal, err := removeScan(receiver, scanRefByID(t, receiver.Snapshot(), "scan-a"))
	if err != nil {
		t.Fatalf("removeScan: %v", err)
	}

	holdOpen(t, removal.Source.Path, otherHandleHold)
	if err := receiver.DiscardRemovedScanSource(removal.ScanRef); err != nil {
		t.Fatalf("discard while another handle held the spool open: %v", err)
	}
	if _, err := os.Lstat(removal.Source.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("discarded spool stat error = %v, want it gone", err)
	}
}

func TestRecoverySetsATornSpoolAsideThatAnotherHandleHolds(t *testing.T) {
	captureLogs(t)
	cfg := Config{CasesDir: t.TempDir(), CaseName: "held-torn-spool", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	receiver.stopFlushLoop()
	first := v3Record("THOR message", "Info", "Startup", "HOST-D", "scan-d", "started", `{}`)
	receiver.processFrame([]byte(first))
	spool := spoolOf(t, receiver, "HOST-D", "scan-d")
	crash(t, receiver)
	torn := first[:30]
	if err := os.WriteFile(spool, []byte(torn), 0o600); err != nil {
		t.Fatal(err)
	}

	holdOpen(t, spool, otherHandleHold)
	recovered, err := Open(cfg)
	if err != nil {
		t.Fatalf("recovery while another handle held the torn spool open: %v", err)
	}
	defer recovered.Close()
	if _, err := os.Lstat(spool); err == nil {
		t.Errorf("the torn spool is still in place")
	}
	aside, err := filepath.Glob(spool + ".*")
	if err != nil || len(aside) != 1 || !strings.Contains(filepath.Base(aside[0]), ".cut-") {
		t.Fatalf("set-aside files = %v, %v; want one", aside, err)
	}
	if contents, err := os.ReadFile(aside[0]); err != nil || string(contents) != torn {
		t.Errorf("set-aside bytes = %q, %v; want the torn bytes", contents, err)
	}
}
