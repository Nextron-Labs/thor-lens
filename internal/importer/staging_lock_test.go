package importer

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// stagingLockName is the lock that an import holds in its staging directory
// while it runs, so that the start-up sweep of a service keeps the staging of
// an import that is still running however long it has not written.
const stagingLockName = ".thorlens-staging.lock"

// The import holds the lock in its staging from the start, and the published
// case does not keep the lock file.
func TestRunHoldsTheStagingLockWhileItImports(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.jsonl")
	writeTreeFile(t, logPath, auditTrailLine+"\n")
	caseDir := filepath.Join(dir, "case")
	var mu sync.Mutex
	checked := map[ProgressPhase]bool{}
	_, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
		Progress: func(progress Progress) {
			if progress.Phase != ProgressPhaseProcessing && progress.Phase != ProgressPhasePersisting {
				return
			}
			stages, err := filepath.Glob(filepath.Join(dir, ".case.import-*"))
			if err != nil || len(stages) != 1 {
				t.Errorf("%s: staging directories = %v, %v; want one", progress.Phase, stages, err)
				return
			}
			held, err := filelock.Held(filepath.Join(stages[0], stagingLockName))
			if err != nil || !held {
				t.Errorf("%s: staging lock held = %v, error %v; want it held by the import", progress.Phase, held, err)
			}
			mu.Lock()
			checked[progress.Phase] = true
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !checked[ProgressPhaseProcessing] || !checked[ProgressPhasePersisting] {
		t.Fatalf("checked phases = %v, want processing and persisting", checked)
	}
	if _, err := os.Lstat(filepath.Join(caseDir, stagingLockName)); !os.IsNotExist(err) {
		t.Fatalf("the published case kept the staging lock file: %v", err)
	}
	requireDirEntries(t, dir, "case", "input.jsonl")
}
