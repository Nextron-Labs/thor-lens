package importer

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

var updateSourceNamesGolden = flag.Bool("update-source-names-golden", false, "rewrite testdata/source_names_golden.json from the current output")

const sourceNamesGoldenFile = "testdata/source_names_golden.json"

// sourceNamesGoldenImport is what an import stores that depends on the names of
// its inputs: meta.json's source_files and each event's ID, source_file and
// source_line.
type sourceNamesGoldenImport struct {
	Name        string                   `json:"name"`
	Inputs      []string                 `json:"inputs"`
	SourceFiles []string                 `json:"source_files"`
	Events      []sourceNamesGoldenEvent `json:"events"`
}

type sourceNamesGoldenEvent struct {
	EventID    string `json:"event_id"`
	SourceFile string `json:"source_file"`
	SourceLine int64  `json:"source_line"`
}

// TestSourceNamesOfDistinctlyNamedInputsAreGolden pins the event IDs and
// source names of a single input, plain and Gzip-compressed, and of inputs
// whose file names differ, also next to two inputs that share a file name.
// Each import runs with the inputs typed relative to two working directories
// and as absolute paths, which must not change anything. Events of inputs that
// share a file name are left out. Rewrite the file with
// -update-source-names-golden only for an intended change of event IDs, which
// detaches the notes of every case imported before it.
func TestSourceNamesOfDistinctlyNamedInputsAreGolden(t *testing.T) {
	goldenPath, err := filepath.Abs(sourceNamesGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	evidence := filepath.Join(dir, "evidence")
	content := auditTrailLine + "\n" + flatThorLogLine + "\nnot a THOR record\n"
	other := strings.Replace(flatThorLogLine, `"HOST1"`, `"HOST2"`, 1) + "\n"
	writeSourceNamesInput(t, evidence, "single/audit.jsonl", content)
	writeSourceNamesInput(t, evidence, "host1/scan.jsonl", flatThorLogLine+"\n")
	writeSourceNamesInput(t, evidence, "host2/other.jsonl", other)
	writeSourceNamesInput(t, evidence, "a/shared.jsonl", flatThorLogLine+"\n")
	writeSourceNamesInput(t, evidence, "b/shared.jsonl", other)
	writeSourceNamesInput(t, evidence, "c/unique.jsonl", content)
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	writeSourceNamesInput(t, evidence, "single-gzip/audit.jsonl.gz", compressed.String())

	imports := []struct {
		name   string
		inputs []string
		// keep selects the events and source files that the golden holds.
		keep func(sourceFile string) bool
	}{
		{name: "single", inputs: []string{"single/audit.jsonl"}},
		{name: "single-gzip", inputs: []string{"single-gzip/audit.jsonl.gz"}},
		{name: "distinct-names", inputs: []string{"host1/scan.jsonl", "host2/other.jsonl"}},
		{
			name:   "distinct-name-next-to-shared-names",
			inputs: []string{"a/shared.jsonl", "b/shared.jsonl", "c/unique.jsonl"},
			keep:   func(sourceFile string) bool { return sourceFile == "unique.jsonl" },
		},
	}
	var got []sourceNamesGoldenImport
	for _, spec := range imports {
		var results []sourceNamesGoldenImport
		for _, typed := range []struct {
			workDir string
			path    func(input string) string
		}{
			{workDir: dir, path: func(input string) string { return filepath.Join("evidence", filepath.FromSlash(input)) }},
			{workDir: evidence, path: func(input string) string { return "." + string(filepath.Separator) + filepath.FromSlash(input) }},
			{workDir: dir, path: func(input string) string { return filepath.Join(evidence, filepath.FromSlash(input)) }},
		} {
			t.Chdir(typed.workDir)
			paths := make([]string, 0, len(spec.inputs))
			for _, input := range spec.inputs {
				paths = append(paths, typed.path(input))
			}
			caseDir := filepath.Join(dir, "cases", fmt.Sprintf("%s-%d", spec.name, len(results)+1))
			results = append(results, importSourceNames(t, spec.name, spec.inputs, paths, caseDir, spec.keep))
		}
		for _, result := range results[1:] {
			if !reflect.DeepEqual(result, results[0]) {
				t.Fatalf("%s: the names and IDs depend on how the paths were typed:\n%+v\n%+v", spec.name, results[0], result)
			}
		}
		got = append(got, results[0])
	}

	encoded, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if *updateSourceNamesGolden {
		if err := os.WriteFile(goldenPath, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-source-names-golden): %v", sourceNamesGoldenFile, err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(encoded, want) {
		t.Fatalf("source names and event IDs differ from %s; rewrite it with -update-source-names-golden only for an intended change:\n%s", sourceNamesGoldenFile, encoded)
	}
}

func writeSourceNamesInput(t *testing.T, evidence, name, content string) {
	t.Helper()
	path := filepath.Join(evidence, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// importSourceNames imports paths into caseDir with one worker and returns
// what the golden holds of the case, for the events and source files that keep
// selects (all when keep is nil), sorted by source and line.
func importSourceNames(t *testing.T, name string, inputs, paths []string, caseDir string, keep func(string) bool) sourceNamesGoldenImport {
	t.Helper()
	writer := &stubEventWriter{}
	if _, err := runWithWriterFactory(Config{
		LogPaths: paths, CaseName: "source-names", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
	}, func(string) (eventWriter, error) { return writer, nil }); err != nil {
		t.Fatalf("%s: import %v: %v", name, paths, err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("%s: load meta.json: %v", name, err)
	}
	result := sourceNamesGoldenImport{Name: name, Inputs: inputs, SourceFiles: []string{}, Events: []sourceNamesGoldenEvent{}}
	for _, sourceFile := range meta.SourceFiles {
		if keep == nil || keep(sourceFile) {
			result.SourceFiles = append(result.SourceFiles, sourceFile)
		}
	}
	for _, event := range writer.events {
		if keep == nil || keep(event.SourceFile) {
			result.Events = append(result.Events, sourceNamesGoldenEvent{
				EventID: event.EventID, SourceFile: event.SourceFile, SourceLine: event.SourceLine,
			})
		}
	}
	sort.Slice(result.Events, func(i, j int) bool {
		a, b := result.Events[i], result.Events[j]
		if a.SourceFile != b.SourceFile {
			return a.SourceFile < b.SourceFile
		}
		if a.SourceLine != b.SourceLine {
			return a.SourceLine < b.SourceLine
		}
		return a.EventID < b.EventID
	})
	return result
}
