package importer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// replaceFixture is an existing case that holds real analyst work, next to the
// log that is imported over it.
type replaceFixture struct {
	dir     string
	caseDir string
	logPath string
}

// newReplaceFixture writes <dir>/case with evidence files, metadata, and the
// two SQLite stores that THOR Lens keeps beside the evidence: annotations.sqlite
// (a tag, a comment, and a bookmark on event-1) and agent_status.sqlite (one
// agent run). Both stores are closed, as they are after a served case ends.
func newReplaceFixture(t *testing.T) replaceFixture {
	t.Helper()
	dir := t.TempDir()
	fx := replaceFixture{
		dir:     dir,
		caseDir: filepath.Join(dir, "case"),
		logPath: filepath.Join(dir, "input.jsonl"),
	}
	if err := os.WriteFile(fx.logPath, []byte(auditTrailLine+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture log: %v", err)
	}
	partition := filepath.Join(fx.caseDir, "events", "date=2026-01-08")
	if err := os.MkdirAll(partition, 0o755); err != nil {
		t.Fatalf("create previous case: %v", err)
	}
	if err := os.WriteFile(filepath.Join(partition, "part-0000.parquet"), []byte("previous events"), 0o644); err != nil {
		t.Fatalf("write previous events: %v", err)
	}
	if err := (&timeline.CaseMeta{CaseName: "case", TimelineRows: 1}).Save(fx.caseDir); err != nil {
		t.Fatalf("write previous metadata: %v", err)
	}

	annotations, err := storage.NewAnnotationsStore(fx.caseDir)
	if err != nil {
		t.Fatalf("open previous annotations: %v", err)
	}
	if err := annotations.AddTag("event-1", "important", "human"); err != nil {
		t.Fatalf("add tag: %v", err)
	}
	if err := annotations.AddComment("event-1", "days of analyst notes"); err != nil {
		t.Fatalf("add comment: %v", err)
	}
	if err := annotations.SetBookmark("event-1", "pivot"); err != nil {
		t.Fatalf("add bookmark: %v", err)
	}
	if err := annotations.Close(); err != nil {
		t.Fatalf("close previous annotations: %v", err)
	}

	runs, err := status.NewStatusStore(fx.caseDir)
	if err != nil {
		t.Fatalf("open previous agent status: %v", err)
	}
	if err := runs.CreateRun("run-1", "Previous scenario", "scenarios/previous.yaml", false); err != nil {
		t.Fatalf("create agent run: %v", err)
	}
	if err := runs.Close(); err != nil {
		t.Fatalf("close previous agent status: %v", err)
	}
	return fx
}

// config imports the fixture log over the fixture case with --replace.
func (fx replaceFixture) config() Config {
	return Config{
		LogPaths:  []string{fx.logPath},
		CaseName:  "case",
		CaseDir:   fx.caseDir,
		EventsDir: filepath.Join(fx.caseDir, "events"),
		Workers:   1,
		Replace:   true,
	}
}

// requireAnalystWork opens the stores in caseDir and fails unless the tag,
// comment, bookmark, and agent run written by newReplaceFixture are all there.
func requireAnalystWork(t *testing.T, caseDir string) {
	t.Helper()
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("open annotations in %s: %v", caseDir, err)
	}
	defer annotations.Close()
	tags, err := annotations.GetTags("event-1")
	if err != nil || len(tags) != 1 || tags[0].Name != "important" {
		t.Errorf("tags in %s = %#v, error %v; want the tag \"important\"", caseDir, tags, err)
	}
	comments, err := annotations.GetComments("event-1")
	if err != nil || len(comments) != 1 || comments[0].Comment != "days of analyst notes" {
		t.Errorf("comments in %s = %#v, error %v; want the analyst comment", caseDir, comments, err)
	}
	event, err := annotations.GetEventAnnotations("event-1")
	if err != nil || len(event.Bookmarks) != 1 || event.Bookmarks[0].Label != "pivot" {
		t.Errorf("annotations in %s = %#v, error %v; want the bookmark \"pivot\"", caseDir, event, err)
	}

	runs, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("open agent status in %s: %v", caseDir, err)
	}
	defer runs.Close()
	if run, err := runs.GetRun("run-1"); err != nil || run == nil || run.ScenarioName != "Previous scenario" {
		t.Errorf("agent run in %s = %#v, error %v; want run-1", caseDir, run, err)
	}
}

// snapshotTree returns every file below root (relative path to content) and
// every directory (relative path to "<dir>"), to compare before and after. The
// case lock files at root are left out: a replacing import takes the case
// locks, as a service and an MCP stdio session do when they open the case, and
// the lock files stay. Windows does not let a test read a lock file that
// another handle holds.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			snapshot[relative] = "<dir>"
			return nil
		}
		if relative == caseLockFileName || relative == sharedCaseLockName {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[relative] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func requireSameTree(t *testing.T, label string, want, got map[string]string) {
	t.Helper()
	for path, content := range want {
		gotContent, ok := got[path]
		switch {
		case !ok:
			t.Errorf("%s: %s is missing", label, path)
		case gotContent != content:
			t.Errorf("%s: %s changed", label, path)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s: unexpected %s", label, path)
		}
	}
}

// requireDirEntries fails unless dir holds exactly the named entries.
func requireDirEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("entries of %s = %q, want %q", dir, got, want)
	}
}

// keptCaseDirs lists the hidden siblings in parent that keep a previous case
// of the given name.
func keptCaseDirs(t *testing.T, parent, caseName string) []string {
	t.Helper()
	kept, err := filepath.Glob(filepath.Join(parent, ".replaced-"+caseName+"-*"))
	if err != nil {
		t.Fatalf("glob kept cases: %v", err)
	}
	return kept
}

// statIdentity stats path for a later os.SameFile and keeps the identity of
// the file that path names now. On Windows os.Stat keeps only the path and
// reads the identity when os.SameFile first compares the result, which would
// compare whatever the path names by then.
func statIdentity(t *testing.T, path string) (os.FileInfo, error) {
	t.Helper()
	info, err := os.Stat(path)
	if err == nil {
		_ = os.SameFile(info, info)
	}
	return info, err
}

func TestRunReplaceKeepsPreviousCaseDirectory(t *testing.T) {
	fx := newReplaceFixture(t)
	before := snapshotTree(t, fx.caseDir)
	beforeInfo, err := statIdentity(t, fx.caseDir)
	if err != nil {
		t.Fatalf("stat previous case: %v", err)
	}

	if _, err := Run(fx.config()); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}

	// The new case took the name.
	meta, err := timeline.LoadCaseMeta(fx.caseDir)
	if err != nil || meta.TimelineRows != 1 || meta.InputLines != 1 {
		t.Fatalf("replacement metadata = %#v, error %v; want the fresh import", meta, err)
	}
	for _, store := range []string{"annotations.sqlite", "agent_status.sqlite"} {
		if _, err := os.Lstat(filepath.Join(fx.caseDir, store)); !os.IsNotExist(err) {
			t.Errorf("replacement case already has %s: %v", store, err)
		}
	}

	// The previous case is a hidden sibling, moved and not copied, with every
	// file intact.
	kept := keptCaseDirs(t, fx.dir, "case")
	if len(kept) != 1 {
		t.Fatalf("hidden .replaced-case-* siblings = %v, want exactly one", kept)
	}
	keptInfo, err := os.Stat(kept[0])
	if err != nil {
		t.Fatalf("stat kept case: %v", err)
	}
	if !os.SameFile(beforeInfo, keptInfo) {
		t.Errorf("%s is not the previous case directory itself; it was copied", kept[0])
	}
	requireSameTree(t, "kept case", before, snapshotTree(t, kept[0]))
	requireAnalystWork(t, kept[0])

	// No staging or backup directory is left behind.
	requireDirEntries(t, fx.dir, "case", "input.jsonl", filepath.Base(kept[0]))
}

func TestRunReplaceKeepsEveryPreviousCase(t *testing.T) {
	fx := newReplaceFixture(t)
	mark := func(generation int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(fx.caseDir, "generation"), []byte(strconv.Itoa(generation)), 0o644); err != nil {
			t.Fatalf("mark generation %d: %v", generation, err)
		}
	}
	mark(0)
	for generation := 1; generation <= 3; generation++ {
		if _, err := Run(fx.config()); err != nil {
			t.Fatalf("Run(replace) #%d error = %v", generation, err)
		}
		mark(generation)
	}

	// Each replacement kept the case it replaced, so none overwrote another.
	kept := keptCaseDirs(t, fx.dir, "case")
	if len(kept) != 3 {
		t.Fatalf("hidden .replaced-case-* siblings = %v, want three", kept)
	}
	generations := make(map[string]bool)
	for _, dir := range kept {
		data, err := os.ReadFile(filepath.Join(dir, "generation"))
		if err != nil {
			t.Fatalf("read generation marker in %s: %v", dir, err)
		}
		generations[string(data)] = true
	}
	for _, want := range []string{"0", "1", "2"} {
		if !generations[want] {
			t.Errorf("no kept case holds generation %s; kept generations = %v", want, generations)
		}
	}
}

func TestRunReplaceLeavesPreviousCaseUntouchedWhenImportFails(t *testing.T) {
	fx := newReplaceFixture(t)
	before := snapshotTree(t, fx.caseDir)
	beforeInfo, err := statIdentity(t, fx.caseDir)
	if err != nil {
		t.Fatalf("stat previous case: %v", err)
	}

	_, err = runWithWriterFactory(fx.config(), func(string) (eventWriter, error) {
		return &stubEventWriter{writeErr: errors.New("injected write failure")}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("runWithWriterFactory() error = %v, want injected write failure", err)
	}

	afterInfo, statErr := os.Stat(fx.caseDir)
	if statErr != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("previous case directory was replaced or moved: %v", statErr)
	}
	requireSameTree(t, "previous case", before, snapshotTree(t, fx.caseDir))
	requireDirEntries(t, fx.dir, "case", "input.jsonl")
}

func TestRunReplaceRestoresPreviousCaseWhenPublishFails(t *testing.T) {
	fx := newReplaceFixture(t)
	before := snapshotTree(t, fx.caseDir)
	beforeInfo, err := statIdentity(t, fx.caseDir)
	if err != nil {
		t.Fatalf("stat previous case: %v", err)
	}

	cfg := fx.config()
	cfg.Progress = func(progress Progress) {
		if progress.Phase != ProgressPhasePublishing {
			return
		}
		// The import itself succeeded. Make the last step fail by removing the
		// staged case before it can be moved into place.
		stages, err := filepath.Glob(filepath.Join(fx.dir, ".case.import-*"))
		if err != nil || len(stages) != 1 {
			t.Errorf("staging directories = %v, error %v; want exactly one", stages, err)
			return
		}
		if err := os.RemoveAll(stages[0]); err != nil {
			t.Errorf("remove staged case: %v", err)
		}
	}
	_, err = Run(cfg)
	if err == nil || !strings.Contains(err.Error(), "publish replacement") {
		t.Fatalf("Run() error = %v, want a publish failure", err)
	}

	afterInfo, statErr := os.Stat(fx.caseDir)
	if statErr != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("previous case was not restored to its place: %v", statErr)
	}
	requireSameTree(t, "restored case", before, snapshotTree(t, fx.caseDir))
	requireDirEntries(t, fx.dir, "case", "input.jsonl")
}

func TestRunReplaceWithoutExistingCaseKeepsNothing(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture log: %v", err)
	}
	caseDir := filepath.Join(dir, "case")

	if _, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, Replace: true,
	}); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}
	requireDirEntries(t, dir, "case", "input.jsonl")
}
