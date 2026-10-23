package importer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// A service that has a case open holds the case lock (.thorlens.lock, see
// lockCase in internal/server). import --replace must find that out before it
// imports anything, not after a long import, and must leave the open case
// alone.
func TestRunReplaceRefusesCaseOpenInAnotherProcess(t *testing.T) {
	fx := newReplaceFixture(t)
	holder, err := filelock.Acquire(filepath.Join(fx.caseDir, ".thorlens.lock"))
	if err != nil {
		t.Fatalf("take the case lock: %v", err)
	}
	defer holder.Close()
	before := snapshotTree(t, fx.caseDir)

	importStarted := false
	_, err = runWithWriterFactory(fx.config(), func(string) (eventWriter, error) {
		importStarted = true
		return &stubEventWriter{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "open in another THOR Lens process") {
		t.Fatalf("replacing an open case: error = %v, want it to say the case is open in another THOR Lens process", err)
	}
	if importStarted {
		t.Error("the import started before the case lock was checked")
	}
	requireSameTree(t, "open case after the refused replacement", before, snapshotTree(t, fx.caseDir))
	requireAnalystWork(t, fx.caseDir)
	requireDirEntries(t, fx.dir, "case", "input.jsonl")

	// Once the other process has let go of the case, it can be replaced.
	if err := holder.Close(); err != nil {
		t.Fatalf("release the case lock: %v", err)
	}
	if _, err := Run(fx.config()); err != nil {
		t.Fatalf("replacing the case after it was closed: %v", err)
	}
	if kept := keptCaseDirs(t, fx.dir, "case"); len(kept) != 1 {
		t.Fatalf("kept previous cases = %v, want one", kept)
	}
}
