package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// caseLockIsFree reports whether another process could take the case lock now.
func caseLockIsFree(t *testing.T, caseDir string) bool {
	t.Helper()
	lock, err := filelock.Acquire(filepath.Join(caseDir, caseLockFileName))
	switch {
	case err == nil:
		_ = lock.Close()
		return true
	case errors.Is(err, filelock.ErrLocked):
		return false
	default:
		t.Fatalf("probe the case lock: %v", err)
		return false
	}
}

func TestCaseLockFollowsTheRuntimeThroughDeactivationAndReactivation(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	host := newCaseLockTestHost(t, caseDir)
	if !caseLockIsFree(t, caseDir) {
		t.Fatal("the case lock is held before the case was opened")
	}

	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	if caseLockIsFree(t, caseDir) {
		t.Fatal("an open case does not hold the case lock")
	}
	// Refusing a second activation must not give up the lock of the case that is open.
	if err := host.activateCase(caseDir); err == nil || !strings.Contains(err.Error(), "a case is already active") {
		t.Fatalf("second activateCase() on the same service: error = %v, want the already-active error", err)
	}
	if caseLockIsFree(t, caseDir) {
		t.Fatal("a refused activation released the lock of the open case")
	}

	if !host.deactivateCase(false) {
		t.Fatal("deactivateCase() found no case")
	}
	if !caseLockIsFree(t, caseDir) {
		t.Fatal("a deactivated case still holds the case lock")
	}

	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("reactivating the case in the same process: %v", err)
	}
	if caseLockIsFree(t, caseDir) {
		t.Fatal("the reactivated case does not hold the case lock")
	}
	host.Close()
	if !caseLockIsFree(t, caseDir) {
		t.Fatal("closing the service left the case lock held")
	}
}

func TestCaseLockIsPerCase(t *testing.T) {
	firstDir := newCaseWithRunningRun(t)
	secondDir := newCaseWithRunningRun(t)
	first := newCaseLockTestHost(t, firstDir)
	second := newCaseLockTestHost(t, secondDir)

	if err := first.activateCase(firstDir); err != nil {
		t.Fatalf("open first case: %v", err)
	}
	if err := second.activateCase(secondDir); err != nil {
		t.Fatalf("open a second case beside the first: %v", err)
	}

	// A service that has closed its own case still cannot take one that another
	// service has open, and its own case is free again.
	if !first.deactivateCase(false) {
		t.Fatal("first deactivateCase() found no case")
	}
	if err := first.activateCase(secondDir); err == nil || !strings.Contains(err.Error(), "already open by another THOR Lens process") {
		t.Fatalf("opening the second service's case from the first: error = %v", err)
	}
	if !caseLockIsFree(t, firstDir) {
		t.Fatal("the first case is still locked after its service closed it")
	}
}

// TestMCPStdioOpensTheCaseBesideAServiceThatHoldsIt mirrors what run() does for
// --mcp-stdio: it opens the query engine, the annotation store and the MCP
// handler on the case directory and never goes through activateCase. A client
// that starts it while a service has the case open must work, and it must not
// touch the service's runs.
func TestMCPStdioOpensTheCaseBesideAServiceThatHoldsIt(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	openCaseWithRunInFlight(t, caseDir)

	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("open the query engine beside a service: %v", err)
	}
	defer query.Close()
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("open the annotation store beside a service: %v", err)
	}
	defer annotations.Close()
	handler, err := mcp.NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatalf("create the MCP handler beside a service: %v", err)
	}
	defer handler.Close()

	if got := runStatus(t, caseDir, "run-first"); got != "running" {
		t.Fatalf("run-first status = %q, want running: stdio mode reconciled the service's run", got)
	}
	if caseLockIsFree(t, caseDir) {
		t.Fatal("the service lost its case lock")
	}
}

func TestFailedActivationReleasesTheCaseLock(t *testing.T) {
	caseDir := filepath.Join(t.TempDir(), "broken")
	if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	host := newCaseLockTestHost(t, caseDir)

	err := host.activateCase(caseDir)

	if err == nil || !strings.Contains(err.Error(), "load case metadata") {
		t.Fatalf("activateCase() error = %v, want the metadata error", err)
	}
	if host.runtime != nil {
		t.Fatal("a failed activation left a runtime behind")
	}
	if !caseLockIsFree(t, caseDir) {
		t.Fatal("a failed activation left the case lock held")
	}
}

// TestActivatingADirectoryThatIsNotACaseTouchesNothing pins that the lock file,
// which lives inside the case directory, is only created for a case. Opening
// something that is not a case must leave the directory as it was and fail with
// the error newCaseRuntime gives, as it did before the lock existed.
func TestActivatingADirectoryThatIsNotACaseTouchesNothing(t *testing.T) {
	root := t.TempDir()
	withFiles := filepath.Join(root, "has-other-files")
	if err := os.Mkdir(withFiles, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(withFiles, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing")

	for name, dir := range map[string]string{
		"directory with other files": withFiles,
		"empty directory":            empty,
		"missing directory":          missing,
	} {
		t.Run(name, func(t *testing.T) {
			host := newCaseLockTestHost(t, dir)
			_, loadErr := timeline.LoadCaseMeta(dir)
			want := fmt.Sprintf("open case %s: load case metadata: %v", filepath.Base(dir), loadErr)
			before := directoryEntries(t, dir)

			err := host.activateCase(dir)

			if err == nil || err.Error() != want {
				t.Errorf("activateCase() error = %v, want %q", err, want)
			}
			if host.runtime != nil {
				t.Error("activating something that is not a case left a runtime behind")
			}
			if after := directoryEntries(t, dir); !slices.Equal(before, after) {
				t.Errorf("directory entries changed from %v to %v", before, after)
			}
		})
	}
}

// directoryEntries lists the names in dir, or nothing if it does not exist.
func directoryEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
