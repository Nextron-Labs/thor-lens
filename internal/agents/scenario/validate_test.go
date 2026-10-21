package scenario

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const validScenarioYAML = "id: a\nname: A\nmission: m\n"

// invalidScenarioYAML has no id, so any directory walk that reads it reports an
// error.
const invalidScenarioYAML = "name: Missing id\nmission: m\n"

func writeScenarioFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// relativeToRoot makes discovered paths comparable whether the walk root was
// absolute, ".", "./" or "..".
func relativeToRoot(t *testing.T, root string, files []string) []string {
	t.Helper()
	relative := make([]string, 0, len(files))
	for _, file := range files {
		rel, err := filepath.Rel(root, file)
		if err != nil {
			t.Fatal(err)
		}
		relative = append(relative, filepath.ToSlash(rel))
	}
	return relative
}

func TestValidateScenarioDirScansItsRootWhateverItIsCalled(t *testing.T) {
	tests := []struct {
		name string
		dir  string // directory that holds a.yaml
		root string // argument for ValidateScenarioDir; empty means the absolute path of dir
		cwd  string // directory (relative to dir) to change into before walking a relative root
	}{
		{name: "plain name", dir: "scenarios"},
		{name: "test- prefix", dir: "test-scenarios"},
		{name: "hidden", dir: ".scenarios"},
		{name: "dot", dir: "scenarios", root: ".", cwd: "."},
		{name: "dot slash", dir: "scenarios", root: "./", cwd: "."},
		{name: "parent", dir: "scenarios", root: "..", cwd: "nested"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), test.dir)
			writeScenarioFile(t, filepath.Join(dir, "a.yaml"), validScenarioYAML)
			root := test.root
			if root == "" {
				root = dir
			} else {
				cwd := filepath.Join(dir, test.cwd)
				if err := os.MkdirAll(cwd, 0o755); err != nil {
					t.Fatal(err)
				}
				t.Chdir(cwd)
			}

			valid, errs := ValidateScenarioDir(root)
			if len(errs) != 0 {
				t.Fatalf("ValidateScenarioDir(%q) errors = %v, want none", root, errs)
			}
			if got, want := relativeToRoot(t, root, valid), []string{"a.yaml"}; !slices.Equal(got, want) {
				t.Fatalf("ValidateScenarioDir(%q) valid files = %v, want %v", root, got, want)
			}
		})
	}
}

func TestValidateScenarioDirSkipsHiddenAndTestSubdirectories(t *testing.T) {
	root := t.TempDir()
	writeScenarioFile(t, filepath.Join(root, "a.yaml"), validScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, "custom", "b.yml"), validScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, "broken.yaml"), invalidScenarioYAML)
	// Skipped trees hold files that would be reported as errors if they were read.
	writeScenarioFile(t, filepath.Join(root, "test-x", "c.yaml"), invalidScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, ".x", "d.yaml"), invalidScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, "custom", "test-nested", "e.yaml"), invalidScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, "custom", ".nested", "f.yaml"), invalidScenarioYAML)

	valid, errs := ValidateScenarioDir(root)
	if got, want := relativeToRoot(t, root, valid), []string{"a.yaml", "custom/b.yml"}; !slices.Equal(got, want) {
		t.Fatalf("valid files = %v, want %v", got, want)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "broken.yaml") {
		t.Fatalf("errors = %v, want exactly one error for broken.yaml", errs)
	}
}

func TestValidateScenarioDirMissingDirectoryYieldsNothing(t *testing.T) {
	valid, errs := ValidateScenarioDir(filepath.Join(t.TempDir(), "missing"))
	if len(valid) != 0 || len(errs) != 0 {
		t.Fatalf("missing directory: valid = %v, errors = %v, want neither", valid, errs)
	}
}
