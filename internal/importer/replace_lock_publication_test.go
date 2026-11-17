package importer

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// sharedCaseLockName is the lock that an MCP stdio session (serve
// --mcp-stdio) holds on its case.
const sharedCaseLockName = ".thorlens.shared.lock"

// The replacing import holds the case lock from before the import until the
// new case is in place. A service that opened the case between the release of
// the lock and the rename would go on writing its notes into the kept case.
// Windows refuses to rename a folder in which a file is open, so there the
// lock cannot stay open across the renames and the test does not apply: an
// opener that comes in between makes the rename fail instead.
func TestRunReplaceHoldsTheCaseLockUntilTheNewCaseIsInPlace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot rename a folder with an open lock file in it")
	}
	fx := newReplaceFixture(t)
	cfg := fx.config()
	called := false
	cfg.OnPreviousCaseKept = func(kept string) {
		called = true
		if _, err := timeline.LoadCaseMeta(fx.caseDir); err != nil {
			t.Errorf("the new case is not in place when the previous one is reported: %v", err)
		}
		held, err := filelock.Held(filepath.Join(kept, caseLockFileName))
		if err != nil || !held {
			t.Errorf("case lock of the kept case after both renames: held = %v, error %v; want it still held by the import", held, err)
		}
	}
	if _, err := Run(cfg); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}
	if !called {
		t.Fatal("the kept case was not reported")
	}
	// Run returns without it.
	kept := keptCaseDirs(t, fx.dir, "case")
	if len(kept) != 1 {
		t.Fatalf("kept cases = %v, want one", kept)
	}
	if held, err := filelock.Held(filepath.Join(kept[0], caseLockFileName)); err != nil || held {
		t.Fatalf("case lock after Run returned: held = %v, error %v; want it released", held, err)
	}
}

// An MCP stdio session holds the shared case lock while it has the case open.
// The replacing import must refuse the case before it imports anything, as it
// does for a service: the session would go on with the annotation store of
// the kept case. The test takes the lock as a stdio session that is already
// open would hold it.
func TestRunReplaceRefusesCaseOpenInStdioSession(t *testing.T) {
	fx := newReplaceFixture(t)
	holder, err := filelock.Acquire(filepath.Join(fx.caseDir, sharedCaseLockName))
	if err != nil {
		t.Fatalf("take the shared case lock: %v", err)
	}
	defer holder.Close()
	before := snapshotTree(t, fx.caseDir)

	importStarted := false
	_, err = runWithWriterFactory(fx.config(), func(string) (eventWriter, error) {
		importStarted = true
		return &stubEventWriter{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "MCP stdio") {
		t.Fatalf("replacing a case open in a stdio session: error = %v, want it to name the MCP stdio session", err)
	}
	if importStarted {
		t.Error("the import started before the shared case lock was checked")
	}
	requireSameTree(t, "case open in a stdio session", before, snapshotTree(t, fx.caseDir))
	requireDirEntries(t, fx.dir, "case", "input.jsonl")

	if err := holder.Close(); err != nil {
		t.Fatalf("release the shared case lock: %v", err)
	}
	if _, err := Run(fx.config()); err != nil {
		t.Fatalf("replacing the case after the session ended: %v", err)
	}
}
