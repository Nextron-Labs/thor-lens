package server

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/importer"
)

// stagingLockName is the lock that an import or a browser upload holds in its
// staging directory while it runs.
const stagingLockName = ".thorlens-staging.lock"

// An import or upload that was suspended (a laptop asleep, a stopped process)
// can leave its staging unwritten for longer than a day while it still runs.
// It holds the lock in its staging all that time, and the start-up sweep keeps
// staging whose lock is held, however old it is. Staging whose lock is free,
// or that has no lock file, is removed after a day as before.
func TestSweepKeepsLockedStagingHoweverOld(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	old := time.Now().Add(-48 * time.Hour)
	locked := []string{".held.import-11", ".uploads/upload-12"}
	free := []string{".released.import-13", ".uploads/upload-14", ".unlocked.import-15"}
	for _, name := range append(append([]string{}, locked...), free...) {
		writeStagingFixture(t, filepath.Join(casesDir, name))
	}
	for _, name := range locked {
		lock, err := filelock.Acquire(filepath.Join(casesDir, name, stagingLockName))
		if err != nil {
			t.Fatalf("lock %s: %v", name, err)
		}
		t.Cleanup(func() { _ = lock.Close() })
	}
	// A lock file whose holder has gone, as a killed import leaves it.
	for _, name := range free[:2] {
		lock, err := filelock.Acquire(filepath.Join(casesDir, name, stagingLockName))
		if err != nil {
			t.Fatalf("lock %s: %v", name, err)
		}
		_ = lock.Close()
	}
	for _, name := range append(append([]string{}, locked...), free...) {
		setTreeTimes(t, filepath.Join(casesDir, name), old)
	}

	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: 0})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)

	for _, name := range locked {
		if _, err := os.Stat(filepath.Join(casesDir, name, "events", "part.parquet")); err != nil {
			t.Errorf("staging %s, whose lock is held, was removed: %v", name, err)
		}
	}
	for _, name := range free {
		if _, err := os.Lstat(filepath.Join(casesDir, name)); !os.IsNotExist(err) {
			t.Errorf("staging %s, whose lock is free, was kept: stat error = %v", name, err)
		}
	}
}

// A browser upload holds the lock in its staging directory from its first
// file until its import has finished.
func TestBrowserUploadHoldsItsStagingLockWhileItImports(t *testing.T) {
	host, handler := newSetupTestHost(t)
	run := host.runImporter
	var checked, held atomic.Bool
	host.runImporter = func(cfg importer.Config) (*importer.Result, error) {
		isHeld, err := filelock.Held(filepath.Join(filepath.Dir(cfg.LogPaths[0]), stagingLockName))
		held.Store(isHeld && err == nil)
		checked.Store(true)
		return run(cfg)
	}

	job := waitForSetupImport(t, handler, startSetupImport(t, handler, "locked-upload").ID)
	if job.Status != "completed" {
		t.Fatalf("import = %#v, want completed", job)
	}
	if !checked.Load() {
		t.Fatal("the importer did not run")
	}
	if !held.Load() {
		t.Fatal("the upload's staging lock was not held while its import ran")
	}
	// The job removes the upload once its import has finished, which may be
	// after the job reports it.
	deadline := time.Now().Add(testWaitTimeout)
	for {
		uploads, err := filepath.Glob(filepath.Join(host.casesDir, uploadStagingDir, "upload-*"))
		if err == nil && len(uploads) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("uploads after the import = %v, %v; want none", uploads, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
