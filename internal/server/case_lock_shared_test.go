package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// An MCP stdio session shares its lock with other sessions and with a web
// service that has the case open, as before; only a replacing import, which
// holds the shared lock exclusively, keeps it out.
func TestStdioSessionLockIsSharedWithAllButAReplacingImport(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	service, err := lockCase(caseDir)
	if err != nil || service == nil {
		t.Fatalf("lockCase() = %v, %v; want the service's lock", service, err)
	}
	defer service.Close()

	first, err := lockCaseShared(caseDir)
	if err != nil || first == nil {
		t.Fatalf("lockCaseShared() next to a service = %v, %v; want a lock", first, err)
	}
	second, err := lockCaseShared(caseDir)
	if err != nil || second == nil {
		t.Fatalf("second lockCaseShared() = %v, %v; want a lock", second, err)
	}
	_ = first.Close()
	_ = second.Close()

	replacing, err := filelock.Acquire(filepath.Join(caseDir, sharedCaseLockFileName))
	if err != nil {
		t.Fatalf("take the shared case lock as import --replace does: %v", err)
	}
	defer replacing.Close()
	lock, err := lockCaseShared(caseDir)
	if lock != nil {
		_ = lock.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "import --replace") {
		t.Fatalf("lockCaseShared() during a replacing import: error = %v, want it to name import --replace", err)
	}
}

// A directory that is not a case gets no lock file, as with lockCase.
func TestStdioSessionLockLeavesADirectoryWithoutMetaAlone(t *testing.T) {
	dir := t.TempDir()
	lock, err := lockCaseShared(dir)
	if lock != nil || err != nil {
		t.Fatalf("lockCaseShared() of a directory without meta.json = %v, %v; want nil, nil", lock, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, sharedCaseLockFileName)); !os.IsNotExist(err) {
		t.Fatalf("lockCaseShared() wrote a lock file into a directory without meta.json: %v", err)
	}
}
