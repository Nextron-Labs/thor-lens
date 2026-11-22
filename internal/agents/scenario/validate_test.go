package scenario

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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

func TestBuiltInScenariosValidate(t *testing.T) {
	root := filepath.Join("..", "..", "..", "scenarios")
	valid, errs := ValidateScenarioDir(root)
	for _, err := range errs {
		t.Errorf("invalid built-in scenario: %v", err)
	}
	want := []string{
		"built-in/event-investigation.yaml",
		"built-in/highlights-rabbit-hole-investigation.yaml",
		"built-in/multi-host-outlier-triage.yaml",
		"built-in/persistence-sweep.yaml",
		"built-in/score-shadow-correlation.yaml",
		"built-in/top-score-neighborhood.yaml",
	}
	if got := relativeToRoot(t, root, valid); !slices.Equal(got, want) {
		t.Fatalf("valid scenarios = %v, want %v", got, want)
	}
}

// TestDocumentedYAMLExamplesValidate keeps the scenario documentation and the
// schema in step: every yaml example in the two scenario docs must pass the
// strict parser and Validate. An example that shows only part of a scenario is
// completed with whichever of id, name and mission it lacks.
func TestDocumentedYAMLExamplesValidate(t *testing.T) {
	example := regexp.MustCompile("(?s)```yaml\r?\n(.*?)```")
	for _, doc := range []string{
		filepath.Join("..", "..", "..", "scenarios", "README.md"),
		filepath.Join("..", "..", "..", "docs", "agents", "scenarios.md"),
	} {
		content, err := os.ReadFile(doc)
		if err != nil {
			t.Fatalf("ReadFile(%s) error = %v", doc, err)
		}
		matches := example.FindAllStringSubmatch(string(content), -1)
		if len(matches) == 0 {
			t.Fatalf("%s has no yaml examples; does the test still match its code fences?", doc)
		}
		for i, match := range matches {
			t.Run(fmt.Sprintf("%s example %d", filepath.Base(doc), i+1), func(t *testing.T) {
				body := match[1]
				if !hasTopLevelKey(body, "id") {
					for _, key := range []string{"id", "name", "mission"} {
						if !hasTopLevelKey(body, key) {
							body = key + ": documented example\n" + body
						}
					}
				}
				parsed, err := ParseScenario([]byte(body))
				if err != nil {
					t.Fatalf("ParseScenario() error = %v\n%s", err, body)
				}
				if err := parsed.Validate(); err != nil {
					t.Fatalf("Validate() error = %v\n%s", err, body)
				}
			})
		}
	}
}

// limits.max_todos is the run's discovery cap. The strict parser accepts it,
// and the scenario list carries it to the Agent Management overview.
func TestScenarioLimitsAcceptMaxTodos(t *testing.T) {
	parsed, err := ParseScenario([]byte(validScenarioYAML + "limits:\n  max_total_actions: 10\n  max_todos: 2500\n"))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	if err := parsed.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	encoded, err := json.Marshal(parsed.Limits)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if !strings.Contains(string(encoded), `"max_todos":2500`) {
		t.Fatalf("limits encode as %s, want max_todos 2500", encoded)
	}
}

func hasTopLevelKey(yamlText, key string) bool {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:`).MatchString(yamlText)
}
