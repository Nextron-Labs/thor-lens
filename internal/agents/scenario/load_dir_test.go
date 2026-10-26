package scenario

import (
	"path/filepath"
	"strings"
	"testing"
)

// LoadDir walks like ValidateScenarioDir and also returns each valid file's
// parsed scenario, so a caller need not read the file again.
func TestLoadDirReturnsParsedScenarios(t *testing.T) {
	root := t.TempDir()
	writeScenarioFile(t, filepath.Join(root, "a.yaml"), validScenarioYAML)
	writeScenarioFile(t, filepath.Join(root, "custom", "b.yml"), "id: b\nname: B\nmission: m\n")
	writeScenarioFile(t, filepath.Join(root, "broken.yaml"), invalidScenarioYAML)

	scenarios, errs := LoadDir(root)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "broken.yaml") {
		t.Fatalf("errors = %v, want exactly one error for broken.yaml", errs)
	}
	want := map[string]string{"a.yaml": "a", "custom/b.yml": "b"}
	if len(scenarios) != len(want) {
		t.Fatalf("scenarios = %+v, want %d", scenarios, len(want))
	}
	for _, loaded := range scenarios {
		path := relativeToRoot(t, root, []string{loaded.Path})[0]
		if loaded.Scenario == nil || loaded.Scenario.ID != want[path] {
			t.Errorf("%s: scenario = %+v, want id %q", path, loaded.Scenario, want[path])
		}
	}

	valid, validateErrs := ValidateScenarioDir(root)
	if got := relativeToRoot(t, root, valid); len(got) != 2 || got[0] != "a.yaml" || got[1] != "custom/b.yml" ||
		len(validateErrs) != 1 {
		t.Fatalf("ValidateScenarioDir() = %v, %v; want the paths of LoadDir's scenarios and its error", got, validateErrs)
	}
}
