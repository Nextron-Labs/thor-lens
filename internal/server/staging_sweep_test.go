package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestSweepRemovesStaleStaging pins the start-up sweep of staging that an
// interrupted service or importer left in the cases directory: browser uploads
// (.uploads/upload-*), case imports (.<case>.import-*) and case removals
// (.thorlens-removing-*). Staging written to recently may belong to another
// process that shares the cases directory and is kept, as is every hidden
// directory that is not staging.
func TestSweepRemovesStaleStaging(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	now := time.Now()
	old := now.Add(-48 * time.Hour)

	stale := []string{
		".uploads/upload-3163910496",
		".slow.import-1805923777",
		".thorlens-removing-0123456789abcdef01234567",
	}
	fresh := []string{
		".uploads/upload-550120836",
		".fresh.import-42",
		".thorlens-removing-89abcdef0123456789abcdef",
	}
	notStaging := []string{
		"case-a",
		".replaced-case-a-20260101T000000Z",
		".replaced-x.import-5-20260101T000000Z",
		".case-a.live-77",
		".case-a.import-",
		".uploads/notes",
	}
	for _, name := range append(append(append([]string{}, stale...), fresh...), notStaging...) {
		writeStagingFixture(t, filepath.Join(casesDir, name))
	}
	// An import whose directories are old but which wrote a file a moment ago is
	// still running.
	busy := filepath.Join(casesDir, ".busy.import-7")
	writeStagingFixture(t, busy)

	for _, name := range append(append([]string{}, stale...), notStaging...) {
		setTreeTimes(t, filepath.Join(casesDir, name), old)
	}
	for _, name := range fresh {
		setTreeTimes(t, filepath.Join(casesDir, name), now)
	}
	setTreeTimes(t, busy, old)
	if err := os.Chtimes(filepath.Join(busy, "events", "part.parquet"), now, now); err != nil {
		t.Fatal(err)
	}

	// A staging-named link to a directory outside the cases directory is not
	// staging this service created and must not be followed.
	outside := filepath.Join(t.TempDir(), "outside")
	writeStagingFixture(t, outside)
	setTreeTimes(t, outside, old)
	link := filepath.Join(casesDir, ".linked.import-9")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
	}

	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: 0})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)

	for _, name := range stale {
		if _, err := os.Lstat(filepath.Join(casesDir, name)); !os.IsNotExist(err) {
			t.Errorf("stale staging %s was not removed: stat error = %v", name, err)
		}
	}
	for _, name := range append(append(append([]string{}, fresh...), notStaging...), ".busy.import-7", ".uploads") {
		if _, err := os.Lstat(filepath.Join(casesDir, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "events", "part.parquet")); err != nil {
		t.Errorf("the sweep followed a link out of the cases directory: %v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Lstat(link); err != nil {
			t.Errorf("staging-named link was removed: %v", err)
		}
	}
}

// writeStagingFixture creates dir with a nested file, the shape of an upload
// or a partly written import.
func writeStagingFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "events"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events", "part.parquet"), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setTreeTimes sets the access and modification times of root and everything
// below it.
func setTreeTimes(t *testing.T, root string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Chtimes(path, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}
