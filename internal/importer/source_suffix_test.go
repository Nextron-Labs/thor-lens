package importer

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// Inputs that share a file name are told apart by the shortest suffix of
// their cleaned absolute paths that differs, in forward slashes. How the
// paths were typed, and the working directory, change nothing, and no stored
// name holds an absolute local path. Notes on such a case therefore survive a
// re-import from another directory.
func TestSameNamedInputsGetTheSameIDsHoweverTheirPathsAreTyped(t *testing.T) {
	dir := t.TempDir()
	evidence := filepath.Join(dir, "evidence")
	writeTreeFile(t, filepath.Join(evidence, "hostA", "thor.jsonl"), auditTrailLine+"\n"+flatThorLogLine+"\nnot a THOR record\n")
	writeTreeFile(t, filepath.Join(evidence, "hostB", "thor.jsonl"), strings.Replace(flatThorLogLine, `"HOST1"`, `"HOST2"`, 1)+"\n")

	ways := []struct {
		name    string
		workDir string
		paths   []string
	}{
		{name: "relative to the parent", workDir: dir, paths: []string{
			filepath.Join("evidence", "hostA", "thor.jsonl"), filepath.Join("evidence", "hostB", "thor.jsonl"),
		}},
		{name: "relative to the evidence", workDir: evidence, paths: []string{
			"." + string(filepath.Separator) + filepath.Join("hostA", "thor.jsonl"), filepath.Join("hostB", "thor.jsonl"),
		}},
		{name: "absolute", workDir: dir, paths: []string{
			filepath.Join(evidence, "hostA", "thor.jsonl"), filepath.Join(evidence, "hostB", "thor.jsonl"),
		}},
	}
	var first *sourceNamesGoldenImport
	for index, way := range ways {
		t.Chdir(way.workDir)
		caseDir := filepath.Join(dir, "cases", strings.ReplaceAll(way.name, " ", "-"))
		got := importSourceNames(t, way.name, nil, way.paths, caseDir, nil)
		if want := []string{"hostA/thor.jsonl", "hostB/thor.jsonl"}; !reflect.DeepEqual(got.SourceFiles, want) {
			t.Errorf("%s: meta.json source_files = %q, want %q", way.name, got.SourceFiles, want)
		}
		for _, event := range got.Events {
			if event.SourceFile != "hostA/thor.jsonl" && event.SourceFile != "hostB/thor.jsonl" {
				t.Errorf("%s: event %s has source_file %q, want hostA/thor.jsonl or hostB/thor.jsonl", way.name, event.EventID, event.SourceFile)
			}
		}
		if len(got.Events) != 4 {
			t.Fatalf("%s: %d events, want 4", way.name, len(got.Events))
		}
		got.Name = ""
		if index == 0 {
			first = &got
			continue
		}
		if !reflect.DeepEqual(got, *first) {
			t.Errorf("%s: events differ from the import with paths %s:\n%+v\n%+v", way.name, ways[0].name, got.Events, first.Events)
		}
	}
}

// The suffix is chosen for each input: as short as tells it apart from every
// other input that shares its file name. An input whose name is its own keeps
// the bare file name, as do single inputs. Compression suffixes do not count
// for the event ID, as for a single input, but source_file keeps them.
func TestSameNamedInputsAreNamedByTheShortestDistinguishingSuffix(t *testing.T) {
	type name struct{ identity, provenance string }
	cases := []struct {
		label  string
		inputs []string
		want   []name
	}{
		{
			label:  "two folders",
			inputs: []string{"ev/a/x.jsonl", "ev/b/x.jsonl"},
			want:   []name{{"a/x.jsonl", "a/x.jsonl"}, {"b/x.jsonl", "b/x.jsonl"}},
		},
		{
			label:  "each as deep as it needs",
			inputs: []string{"ev/e/a/x.jsonl", "ev/e/b/x.jsonl", "ev/f/b/x.jsonl"},
			want:   []name{{"a/x.jsonl", "a/x.jsonl"}, {"e/b/x.jsonl", "e/b/x.jsonl"}, {"f/b/x.jsonl", "f/b/x.jsonl"}},
		},
		{
			label:  "folders that differ further up",
			inputs: []string{"ev/one/logs/x.jsonl", "ev/two/logs/x.jsonl"},
			want:   []name{{"one/logs/x.jsonl", "one/logs/x.jsonl"}, {"two/logs/x.jsonl", "two/logs/x.jsonl"}},
		},
		{
			label:  "a compressed copy",
			inputs: []string{"ev/a/x.jsonl", "ev/b/x.jsonl.gz"},
			want:   []name{{"a/x.jsonl", "a/x.jsonl"}, {"b/x.jsonl", "b/x.jsonl.gz"}},
		},
		{
			label:  "a distinct name next to them",
			inputs: []string{"ev/a/x.jsonl", "ev/b/x.jsonl", "ev/c/y.jsonl.zst"},
			want:   []name{{"a/x.jsonl", "a/x.jsonl"}, {"b/x.jsonl", "b/x.jsonl"}, {"y.jsonl", "y.jsonl.zst"}},
		},
		{
			label:  "the same file twice",
			inputs: []string{"ev/a/x.jsonl", "ev/a/x.jsonl"},
			want:   []name{{"x.jsonl", "x.jsonl"}, {"x.jsonl#input-2", "x.jsonl#input-2"}},
		},
		{
			label:  "a path that ends like another",
			inputs: []string{"ev/a/x.jsonl", "ev/z/a/x.jsonl"},
			want:   []name{{"ev/a/x.jsonl", "ev/a/x.jsonl"}, {"z/a/x.jsonl", "z/a/x.jsonl"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			paths := make([]string, 0, len(tc.inputs))
			for _, input := range tc.inputs {
				paths = append(paths, filepath.Join(root, filepath.FromSlash(input)))
			}
			got := describeInputSources(paths)
			if len(got) != len(tc.want) {
				t.Fatalf("describeInputSources() returned %d names, want %d", len(got), len(tc.want))
			}
			for index, want := range tc.want {
				if got[index].identity != want.identity || got[index].provenance != want.provenance {
					t.Errorf("input %s: identity %q, source_file %q; want %q, %q",
						tc.inputs[index], got[index].identity, got[index].provenance, want.identity, want.provenance)
				}
			}
		})
	}
}

// The IDs of same-named inputs are what docs/importing.md promises: a re-import of
// the same files under the same case name gives the same IDs, so carried-over
// notes match.
func TestSameNamedInputsKeepTheirIDsAcrossReimports(t *testing.T) {
	dir := t.TempDir()
	evidence := filepath.Join(dir, "evidence")
	writeTreeFile(t, filepath.Join(evidence, "hostA", "thor.jsonl"), auditTrailLine+"\n")
	writeTreeFile(t, filepath.Join(evidence, "hostB", "thor.jsonl"), flatThorLogLine+"\n")
	moved := filepath.Join(dir, "copied", "to", "elsewhere")
	writeTreeFile(t, filepath.Join(moved, "hostA", "thor.jsonl"), auditTrailLine+"\n")
	writeTreeFile(t, filepath.Join(moved, "hostB", "thor.jsonl"), flatThorLogLine+"\n")

	original := importSourceNames(t, "original", nil, []string{
		filepath.Join(evidence, "hostA", "thor.jsonl"), filepath.Join(evidence, "hostB", "thor.jsonl"),
	}, filepath.Join(dir, "cases", "original"), nil)
	copied := importSourceNames(t, "copied", nil, []string{
		filepath.Join(moved, "hostA", "thor.jsonl"), filepath.Join(moved, "hostB", "thor.jsonl"),
	}, filepath.Join(dir, "cases", "copied"), nil)
	if !reflect.DeepEqual(original.Events, copied.Events) {
		t.Fatalf("the same files copied to another folder got other IDs or names:\n%+v\n%+v", original.Events, copied.Events)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(dir, "cases", "copied"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(meta.SourceFile, dir) || strings.Contains(strings.Join(meta.SourceFiles, ","), filepath.ToSlash(dir)) {
		t.Fatalf("meta.json stores a local path: source_file %q, source_files %q", meta.SourceFile, meta.SourceFiles)
	}
}
