package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
)

const replaceTestAuditLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07.123456789Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

func TestImportCommandDefinesDiscardPrevious(t *testing.T) {
	flag := importCmd.Flags().Lookup("discard-previous")
	if flag == nil {
		t.Fatal("import has no --discard-previous flag")
	}
	if flag.DefValue != "false" {
		t.Errorf("--discard-previous default = %q, want false: --replace keeps the previous case", flag.DefValue)
	}
	for _, text := range []string{importCmd.Flags().Lookup("replace").Usage, flag.Usage, importCmd.Long} {
		if !strings.Contains(text, "previous case") {
			t.Errorf("help text does not say what happens to the previous case: %q", text)
		}
	}
	if !strings.Contains(importCmd.Long, ".replaced-") || !strings.Contains(importCmd.Long, "--discard-previous") {
		t.Errorf("import help does not name the kept directory and --discard-previous:\n%s", importCmd.Long)
	}
}

func TestPrintPreviousCaseKeptNamesDirectoryAndHowToCleanUp(t *testing.T) {
	var output bytes.Buffer
	printPreviousCaseKept(&output, filepath.Join("cases", ".replaced-demo-20261022T101500Z"))

	text := output.String()
	for _, want := range []string{
		"Previous case kept:",
		filepath.Join("cases", ".replaced-demo-20261022T101500Z"),
		"delete it when you no longer need them",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("summary does not contain %q:\n%s", want, text)
		}
	}
	if lines := strings.Count(strings.TrimSpace(text), "\n") + 1; lines != 2 {
		t.Errorf("kept-case note has %d lines, want the path and a one-line hint:\n%s", lines, text)
	}

	output.Reset()
	printPreviousCaseKept(&output, "")
	if output.Len() != 0 {
		t.Errorf("nothing was kept, but the summary says:\n%s", output.String())
	}
}

// runImportCommand runs the import command with the current flag variables and
// returns what it printed to stdout and stderr.
func runImportCommand(t *testing.T) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	importCmd.SetOut(&out)
	importCmd.SetErr(&errOut)
	t.Cleanup(func() {
		importCmd.SetOut(nil)
		importCmd.SetErr(nil)
	})
	err = runImport(importCmd, nil)
	return out.String(), errOut.String(), err
}

func TestRunImportReplaceKeepsOrDiscardsPreviousCase(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(replaceTestAuditLine+"\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	caseDir := filepath.Join(casesDir, "demo")
	importLogPaths = []string{logPath}
	importLogDir = ""
	importCase = "demo"
	importCasesDir = casesDir
	importWorkers = 1
	importLogTimezone = "UTC"
	importReplace = false
	importDiscardPrevious = false
	mark := func(label string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(caseDir, "annotations.sqlite"), []byte(label), 0o644); err != nil {
			t.Fatalf("write notes marker: %v", err)
		}
	}
	hiddenDirs := func() []string {
		t.Helper()
		kept, err := filepath.Glob(filepath.Join(casesDir, ".replaced-demo-*"))
		if err != nil {
			t.Fatalf("glob kept cases: %v", err)
		}
		return kept
	}

	// A first import creates the case; the analyst's notes arrive later.
	if _, _, err := runImportCommand(t); err != nil {
		t.Fatalf("first import: %v", err)
	}
	mark("first notes")

	// Without --replace an existing case is rejected and nothing changes.
	if _, _, err := runImportCommand(t); err == nil || !strings.Contains(err.Error(), "use --replace") {
		t.Fatalf("import over an existing case: error = %v, want the --replace hint", err)
	}
	if len(hiddenDirs()) != 0 {
		t.Fatalf("a rejected import left %v", hiddenDirs())
	}

	// --replace keeps the previous case and says where.
	importReplace = true
	stdout, stderr, err := runImportCommand(t)
	if err != nil {
		t.Fatalf("import --replace: %v", err)
	}
	kept := hiddenDirs()
	if len(kept) != 1 {
		t.Fatalf("hidden .replaced-demo-* directories after --replace = %v, want one", kept)
	}
	if data, err := os.ReadFile(filepath.Join(kept[0], "annotations.sqlite")); err != nil || string(data) != "first notes" {
		t.Errorf("kept case notes = %q, error %v; want the first notes", data, err)
	}
	if _, err := os.Stat(filepath.Join(caseDir, "annotations.sqlite")); !os.IsNotExist(err) {
		t.Errorf("the new case already has notes: %v", err)
	}
	summary := stdout + stderr
	for _, want := range []string{"IMPORT COMPLETED", "Output:", "Previous case kept:", kept[0]} {
		if !strings.Contains(summary, want) {
			t.Errorf("--replace summary does not contain %q:\n%s", want, summary)
		}
	}
	if strings.Index(summary, "Previous case kept:") < strings.Index(summary, "Output:") {
		t.Errorf("the kept-case note must follow the summary:\n%s", summary)
	}

	// --replace --discard-previous deletes the previous case instead.
	mark("second notes")
	importDiscardPrevious = true
	stdout, stderr, err = runImportCommand(t)
	if err != nil {
		t.Fatalf("import --replace --discard-previous: %v", err)
	}
	if got := hiddenDirs(); len(got) != 1 || got[0] != kept[0] {
		t.Errorf("hidden directories after --discard-previous = %v, want only the one kept earlier", got)
	}
	if strings.Contains(stdout+stderr, "Previous case kept") {
		t.Errorf("--discard-previous summary mentions a kept case:\n%s%s", stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(caseDir, "annotations.sqlite")); !os.IsNotExist(err) {
		t.Errorf("the new case already has notes: %v", err)
	}
	// The kept directory is not touched by later imports.
	if data, err := os.ReadFile(filepath.Join(kept[0], "annotations.sqlite")); err != nil || string(data) != "first notes" {
		t.Errorf("earlier kept case notes = %q, error %v; want the first notes", data, err)
	}
}

func TestRunImportRejectsDiscardPreviousWithoutReplace(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(replaceTestAuditLine+"\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	casesDir := filepath.Join(dir, "cases")
	importLogPaths = []string{logPath}
	importLogDir = ""
	importCase = "demo"
	importCasesDir = casesDir
	importWorkers = 1
	importReplace = false
	importDiscardPrevious = true

	_, _, err := runImportCommand(t)
	if err == nil || !strings.Contains(err.Error(), "--discard-previous requires --replace") {
		t.Fatalf("runImport() error = %v, want --discard-previous requires --replace", err)
	}
	if _, statErr := os.Stat(casesDir); !os.IsNotExist(statErr) {
		t.Errorf("a rejected command still created %s: %v", casesDir, statErr)
	}
}

// A case that an older version created under a name that Windows refuses can
// still be replaced: the Windows rules apply only to a case that the import
// creates.
func TestRunImportReplacesCaseWhoseNameWindowsRefuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create the case directory")
	}
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(replaceTestAuditLine+"\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "a:b", CaseDir: filepath.Join(casesDir, "a:b"),
		Workers: 1, LogTimezone: "UTC",
	}); err != nil {
		t.Fatalf("create the existing case: %v", err)
	}
	importLogPaths = []string{logPath}
	importLogDir = ""
	importCase = "a:b"
	importCasesDir = casesDir
	importWorkers = 1
	importLogTimezone = "UTC"
	importReplace = false
	importDiscardPrevious = false

	if _, _, err := runImportCommand(t); err == nil || !strings.Contains(err.Error(), "use --replace") {
		t.Fatalf("import over the existing case: error = %v, want the --replace hint", err)
	}
	importReplace = true
	importDiscardPrevious = true
	if _, _, err := runImportCommand(t); err != nil {
		t.Fatalf("import --replace of the existing case: %v", err)
	}
}
