package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// These tests pin what list, validate --scenario and evaluate print and the
// exit status they end with. Like the run tests they run the real command in
// a child process (see runCLI).

// writeScenarioTree writes files, named by slash-separated paths relative to
// a new directory, and returns the directory.
func writeScenarioTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Every scenario that validates is mission-based, so list shows no step count:
// it was 0 for each of them.
func TestListPrintsTheScenariosOfADirectory(t *testing.T) {
	dir := writeScenarioTree(t, map[string]string{
		"built-in/alpha.yaml":     "version: \"2\"\nid: alpha\nname: Alpha\ndescription: First scenario\nmission: m\n",
		"beta.yml":                "id: beta\nname: Beta\nmission: m\n",
		"broken.yaml":             "name: Missing id\nmission: m\n",
		"notes.txt":               "id: notes\nname: Notes\nmission: m\n",
		"test-fixtures/skip.yaml": "id: [unclosed\n",
		".hidden/also-skip.yaml":  "id: [unclosed\n",
		"custom/nested/gam.yaml":  "id: gamma\nname: Gamma\nversion: \"1\"\nmission: m\n",
	})

	stdout, stderr, exitCode := runCLI(t, "list", "--scenario-dir", dir)

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	want := "⚠️  Validation errors:\n" +
		"   " + filepath.Join(dir, "broken.yaml") + ": scenario validation failed: scenario id is required\n" +
		"\n" +
		"Found 3 scenario(s) in " + dir + ":\n\n" +
		"📄 " + filepath.Join(dir, "beta.yml") + "\n" +
		"   Name: Beta\n\n" +
		"📄 " + filepath.Join(dir, "built-in", "alpha.yaml") + "\n" +
		"   Name: Alpha\n" +
		"   Description: First scenario\n" +
		"   Version: 2\n\n" +
		"📄 " + filepath.Join(dir, "custom", "nested", "gam.yaml") + "\n" +
		"   Name: Gamma\n" +
		"   Version: 1\n\n"
	if stdout != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
}

// list reports a directory without valid scenarios, empty or with invalid
// files only, and still succeeds: it is not a check (validate is).
func TestListWithoutValidScenarios(t *testing.T) {
	empty := t.TempDir()
	invalidOnly := writeScenarioTree(t, map[string]string{"broken.yaml": "name: Missing id\nmission: m\n"})
	for _, test := range []struct {
		name, dir, wantStdout string
	}{
		{"empty directory", empty, "No valid scenarios found in " + empty + "\n"},
		{"invalid files only", invalidOnly, "⚠️  Validation errors:\n" +
			"   " + filepath.Join(invalidOnly, "broken.yaml") + ": scenario validation failed: scenario id is required\n\n" +
			"No valid scenarios found in " + invalidOnly + "\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, "list", "--scenario-dir", test.dir)

			if exitCode != 0 || stdout != test.wantStdout || stderr != "" {
				t.Errorf("exit code %d, stdout %q, stderr %q; want 0, %q and no stderr", exitCode, stdout, stderr, test.wantStdout)
			}
		})
	}
}

// A --scenario-dir that does not exist is an error, as it is for validate,
// not a directory without scenarios: a mistyped path in a script must not
// pass.
func TestListRefusesAMissingScenarioDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")

	stdout, stderr, exitCode := runCLI(t, "list", "--scenario-dir", missing)

	if want := "Error: scenario directory does not exist: " + missing + "\n"; exitCode != 1 || stdout != "" || stderr != want {
		t.Errorf("exit code %d, stdout %q, stderr %q; want 1, nothing and %q", exitCode, stdout, stderr, want)
	}
}

// validate --scenario checks one file: success prints a confirmation, a file
// that cannot be run ends with exit status 1 and the reason on stderr.
func TestValidateScenarioFile(t *testing.T) {
	dir := writeScenarioTree(t, map[string]string{
		"valid.yaml":   "id: a\nname: A\nmission: m\n",
		"invalid.yaml": "name: Missing id\nmission: m\n",
		"broken.yaml":  "id: [unclosed\n",
		"steps.yaml":   "id: a\nname: A\nsteps:\n  - name: find\n    type: query\n    mcp_tool: search_events\n    output_var: events\n",
		"valid.txt":    "id: a\nname: A\nmission: m\n",
	})
	for _, test := range []struct {
		name       string
		file       string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{name: "valid scenario", file: "valid.yaml", wantStdout: "✅ Scenario '" + filepath.Join(dir, "valid.yaml") + "' is valid\n"},
		{name: "invalid scenario", file: "invalid.yaml", wantExit: 1,
			wantStderr: "❌ Validation failed: scenario validation failed: scenario id is required\n"},
		{name: "scenario that does not parse", file: "broken.yaml", wantExit: 1,
			wantStderr: "❌ Validation failed: failed to load scenario: failed to parse scenario YAML: "},
		{name: "step-only scenario", file: "steps.yaml", wantExit: 1,
			wantStderr: "❌ Validation failed: scenario validation failed: step-based scenarios are not implemented; use a mission-based scenario\n"},
		{name: "file without a YAML extension", file: "valid.txt", wantExit: 1,
			wantStderr: "❌ Validation failed: scenario file must have .yaml or .yml extension\n"},
		{name: "missing file", file: "missing.yaml", wantExit: 1,
			wantStderr: "❌ Validation failed: failed to load scenario: failed to read scenario file: "},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, "validate", "--scenario", filepath.Join(dir, test.file))

			if exitCode != test.wantExit {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", exitCode, test.wantExit, stdout, stderr)
			}
			if stdout != test.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout, test.wantStdout)
			}
			if (test.wantStderr == "" && stderr != "") || !strings.HasPrefix(stderr, test.wantStderr) {
				t.Errorf("stderr = %q, want it to start with %q", stderr, test.wantStderr)
			}
			if strings.Contains(stderr, "Usage:") {
				t.Errorf("usage printed for a scenario that does not validate:\n%s", stderr)
			}
		})
	}
}

// minimalGroundTruth is a ground truth with one target, which a run passes
// when its linked recall reaches minimumRecall.
func minimalGroundTruth(minimumRecall string) string {
	return `version: 1
case_source: case.jsonl.gz
seed_objects:
  - object_id: seed
    label: seed
targets:
  - object_id: target
    group: chain
    label: target
    expected_relation: same process chain
    acceptable_seed_object_ids: [seed]
evaluation:
  success_criteria:
    minimum_target_recall: ` + minimumRecall + "\n"
}

// evaluate prints the report of a run as JSON; --require-success turns a
// report that did not pass into exit status 1.
func TestEvaluatePrintsTheReportAndItsOutcome(t *testing.T) {
	strict := writeTestFile(t, "strict.yaml", minimalGroundTruth("0.5"))
	lenient := writeTestFile(t, "lenient.yaml", minimalGroundTruth("0"))
	for _, test := range []struct {
		name        string
		groundTruth string
		extraArgs   []string
		wantExit    int
		wantPassed  bool
		wantReasons []string
		wantStderr  string
	}{
		{name: "run below the criteria", groundTruth: strict, wantPassed: false,
			wantReasons: []string{"linked recall 0.000 is below 0.500"}},
		{name: "run below the criteria, success required", groundTruth: strict, extraArgs: []string{"--require-success"},
			wantExit: 1, wantPassed: false, wantReasons: []string{"linked recall 0.000 is below 0.500"},
			wantStderr: "Error: agent run did not meet the ground-truth success criteria\n"},
		{name: "run that meets the criteria, success required", groundTruth: lenient, extraArgs: []string{"--require-success"},
			wantPassed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A case whose run annotated nothing.
			args := append([]string{"evaluate", "--case", newEvaluationCase(t, "run-1"), "--run-id", "run-1", "--ground-truth", test.groundTruth}, test.extraArgs...)
			stdout, stderr, exitCode := runCLI(t, args...)

			if exitCode != test.wantExit || stderr != test.wantStderr {
				t.Fatalf("exit code %d, stderr %q; want %d, %q\nstdout:\n%s", exitCode, stderr, test.wantExit, test.wantStderr, stdout)
			}
			var report struct {
				Targets         int      `json:"targets"`
				LinkedHits      int      `json:"linked_hits"`
				MissedObjectIDs []string `json:"missed_object_ids"`
				Passed          bool     `json:"passed"`
				FailureReasons  []string `json:"failure_reasons"`
			}
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("stdout is not one JSON report: %v\n%s", err, stdout)
			}
			if report.Targets != 1 || report.LinkedHits != 0 || strings.Join(report.MissedObjectIDs, ",") != "target" {
				t.Errorf("report = %+v, want one missed target", report)
			}
			if report.Passed != test.wantPassed || strings.Join(report.FailureReasons, "|") != strings.Join(test.wantReasons, "|") {
				t.Errorf("report passed %v, reasons %q; want %v, %q", report.Passed, report.FailureReasons, test.wantPassed, test.wantReasons)
			}
		})
	}
}

// newEvaluationCase returns a case directory with a record of runID, a run
// that annotated nothing.
func newEvaluationCase(t *testing.T, runID string) string {
	t.Helper()
	caseDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	runs, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	if err := runs.CreateRunWithScenarioID(runID, "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	return caseDir
}

// Missing flags are command-line mistakes (exit status 2, usage follows); a
// ground truth that cannot be loaded, a directory that is not a case and a run
// the case does not have are runtime errors (exit status 1, no usage). An
// empty flag value is a mistake too, but the flags were valid, so cobra's
// usage is not printed after it. thorlens exits in the same way.
func TestEvaluateAndListErrors(t *testing.T) {
	invalidTruth := writeTestFile(t, "invalid.yaml", "version: 1\ncase_source: c\ndescripton: typo\n")
	truth := writeTestFile(t, "truth.yaml", minimalGroundTruth("0"))
	caseDir := newEvaluationCase(t, "run-1")
	notACase := t.TempDir()
	for _, test := range []struct {
		name      string
		args      []string
		wantExit  int
		wantErr   string
		wantUsage bool
	}{
		{name: "list without a directory", args: []string{"list"}, wantExit: 2,
			wantErr: `required flag(s) "scenario-dir" not set`, wantUsage: true},
		{name: "list with an empty directory", args: []string{"list", "--scenario-dir", ""}, wantExit: 2,
			wantErr: "Error: --scenario-dir is required"},
		{name: "evaluate without flags", args: []string{"evaluate"}, wantExit: 2,
			wantErr: `required flag(s) "case", "ground-truth", "run-id" not set`, wantUsage: true},
		{name: "evaluate with a missing ground truth", wantExit: 1, args: []string{"evaluate", "--case", t.TempDir(), "--run-id", "run-1",
			"--ground-truth", filepath.Join(t.TempDir(), "missing.yaml")}, wantErr: "Error: read ground truth: "},
		{name: "evaluate with an invalid ground truth", wantExit: 1, args: []string{"evaluate", "--case", t.TempDir(), "--run-id", "run-1",
			"--ground-truth", invalidTruth}, wantErr: "Error: parse ground truth: "},
		{name: "evaluate a directory that is not a case", wantExit: 1, args: []string{"evaluate", "--case", notACase, "--run-id", "run-1",
			"--ground-truth", truth}, wantErr: "Error: " + notACase + " is not a THOR Lens case: "},
		{name: "evaluate a run the case does not have", wantExit: 1, args: []string{"evaluate", "--case", caseDir, "--run-id", "run-2",
			"--ground-truth", truth}, wantErr: "Error: agent run run-2 not found in case " + caseDir + ": it has no run record and no annotations\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, test.args...)

			if exitCode != test.wantExit {
				t.Errorf("exit code = %d, want %d", exitCode, test.wantExit)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Errorf("stderr does not contain %q:\n%s", test.wantErr, stderr)
			}
			if got := strings.Contains(stderr, "Usage:"); got != test.wantUsage {
				t.Errorf("usage printed = %v, want %v:\n%s", got, test.wantUsage, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing", stdout)
			}
		})
	}
}
