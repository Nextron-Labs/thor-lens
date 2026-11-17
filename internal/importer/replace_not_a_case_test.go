package importer

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// import --replace renames away, and --discard-previous deletes, only a THOR
// Lens case: a directory with meta.json and an events folder. Whatever else is
// at the case path, such as a folder of evidence that has the case's name, is
// refused with or without the flags, before anything is imported, and stays
// exactly as it was. The refusal names the path and does not suggest
// --replace, which would not help.
func TestRunNeverReplacesWhatIsNotACase(t *testing.T) {
	shapes := []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{name: "folder with a file", write: func(t *testing.T, path string) {
			writeTreeFile(t, filepath.Join(path, "notes.txt"), "evidence notes")
		}},
		{name: "folder with meta.json only", write: func(t *testing.T, path string) {
			writeTreeFile(t, filepath.Join(path, "meta.json"), `{"case_name":"case"}`)
		}},
		{name: "folder with events only", write: func(t *testing.T, path string) {
			writeTreeFile(t, filepath.Join(path, "events", "date=2026-01-08", "part-0000.parquet"), "partial events")
		}},
		{name: "file", write: func(t *testing.T, path string) {
			writeTreeFile(t, path, "a file named like the case")
		}},
	}
	flags := []struct {
		name             string
		replace, discard bool
	}{
		{name: "no flag"},
		{name: "--replace", replace: true},
		{name: "--replace --discard-previous", replace: true, discard: true},
	}
	for _, shape := range shapes {
		for _, flag := range flags {
			t.Run(shape.name+"/"+flag.name, func(t *testing.T) {
				dir := t.TempDir()
				caseDir := filepath.Join(dir, "case")
				shape.write(t, caseDir)
				logPath := filepath.Join(dir, "input.jsonl")
				writeTreeFile(t, logPath, auditTrailLine+"\n")
				before := snapshotTree(t, caseDir)

				_, err := Run(Config{
					LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
					EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
					Replace: flag.replace, DiscardPrevious: flag.discard,
				})
				if err == nil {
					t.Fatal("Run() replaced something that is not a case")
				}
				if !strings.Contains(err.Error(), caseDir) {
					t.Errorf("error = %q, want it to name %s", err, caseDir)
				}
				// The temporary directory is named after the test.
				if strings.Contains(strings.ReplaceAll(err.Error(), caseDir, "<case>"), "--replace") {
					t.Errorf("error = %q suggests --replace for something that is not a case", err)
				}
				requireSameTree(t, shape.name, before, snapshotTree(t, caseDir))
				requireDirEntries(t, dir, "case", "input.jsonl")
			})
		}
	}
}

// A link at the case path is not a case either, even when it points to one:
// the replacement would move the link and leave the case it names in place.
func TestRunNeverReplacesALinkToACase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	fx := newReplaceFixture(t)
	link := filepath.Join(fx.dir, "linked")
	if err := os.Symlink(fx.caseDir, link); err != nil {
		t.Fatal(err)
	}
	cfg := fx.config()
	cfg.CaseName, cfg.CaseDir, cfg.EventsDir = "linked", link, filepath.Join(link, "events")
	before := snapshotTree(t, fx.caseDir)

	_, err := Run(cfg)
	if err == nil || !strings.Contains(err.Error(), link) || strings.Contains(strings.ReplaceAll(err.Error(), link, "<link>"), "--replace") {
		t.Fatalf("Run(replace) of a link to a case: error = %v, want a refusal that names %s and does not suggest --replace", err, link)
	}
	if target, readErr := os.Readlink(link); readErr != nil || target != fx.caseDir {
		t.Fatalf("link = %q, %v; want it unchanged", target, readErr)
	}
	requireSameTree(t, "linked case", before, snapshotTree(t, fx.caseDir))
	requireDirEntries(t, fx.dir, "case", "input.jsonl", "linked")
}

// A THOR Lens case at the case path is refused without --replace, and only
// then is the flag suggested.
func TestRunSuggestsReplaceOnlyForACase(t *testing.T) {
	fx := newReplaceFixture(t)
	cfg := fx.config()
	cfg.Replace = false
	_, err := Run(cfg)
	if err == nil || !strings.Contains(err.Error(), fx.caseDir) || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("Run() over an existing case: error = %v, want it to name the case and suggest --replace", err)
	}
	requireAnalystWork(t, fx.caseDir)
}

func writeTreeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
