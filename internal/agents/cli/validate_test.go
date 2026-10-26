package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// validateHelperDirEnv switches TestValidateCommandHelperProcess from a no-op
// into the child process of runValidateCommand: runValidate ends the process
// with os.Exit, so its exit status can only be observed from outside.
const validateHelperDirEnv = "THORLENS_AGENTS_TEST_VALIDATE_DIR"

func TestValidateCommandHelperProcess(t *testing.T) {
	dir, ok := os.LookupEnv(validateHelperDirEnv)
	if !ok {
		t.Skip("child process of TestValidateScenarioDirExitStatus")
	}
	rootCmd.SetArgs([]string{"validate", "--scenario-dir", dir})
	if err := Execute(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// runValidateCommand runs "thorlens-agents validate --scenario-dir dir" in a
// child process and returns its exit status and output.
func runValidateCommand(t *testing.T, dir string) (exitCode int, stdout, stderr string) {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestValidateCommandHelperProcess$")
	command.Env = append(os.Environ(), validateHelperDirEnv+"="+dir)
	var out, errOut bytes.Buffer
	command.Stdout, command.Stderr = &out, &errOut
	var exitErr *exec.ExitError
	if err := command.Run(); errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("run validate command: %v", err)
	}
	return exitCode, out.String(), errOut.String()
}

func TestValidateScenarioDirExitStatus(t *testing.T) {
	const (
		validScenario   = "id: a\nname: A\nmission: m\n"
		invalidScenario = "name: Missing id\nmission: m\n"
	)
	tests := []struct {
		name        string
		files       map[string]string // relative to the scenario directory
		dir         string            // sub-path to pass instead of the directory itself
		wantExit    int
		wantStdout  string
		wantStderr  string
		wantNoFiles bool // whether "no scenario files found in <dir>" is printed
	}{
		{
			name:       "valid scenario",
			files:      map[string]string{"a.yaml": validScenario},
			wantStdout: "Valid scenarios (1)",
		},
		{
			name:       "invalid scenario",
			files:      map[string]string{"a.yaml": invalidScenario},
			wantExit:   2,
			wantStderr: "Validation errors",
		},
		{
			// No runner executes steps, so a step-only file must not pass.
			name: "step-only scenario",
			files: map[string]string{
				"a.yaml": "id: a\nname: A\nsteps:\n  - name: find\n    type: query\n    mcp_tool: search_events\n    output_var: events\n",
			},
			wantExit:   2,
			wantStderr: "step-based scenarios are not implemented; use a mission-based scenario",
		},
		{
			name:        "empty directory",
			wantExit:    2,
			wantNoFiles: true,
		},
		{
			name: "only skipped sub-directories and other files",
			files: map[string]string{
				"README.md":     "notes",
				"test-x/a.yaml": validScenario,
				".x/b.yaml":     validScenario,
			},
			wantExit:    2,
			wantNoFiles: true,
		},
		{
			name:        "missing directory",
			dir:         "missing",
			wantExit:    2,
			wantNoFiles: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range test.files {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(root, test.dir)

			exitCode, stdout, stderr := runValidateCommand(t, dir)
			if exitCode != test.wantExit {
				t.Errorf("exit status = %d, want %d\nstdout: %s\nstderr: %s", exitCode, test.wantExit, stdout, stderr)
			}
			if !strings.Contains(stdout, test.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, test.wantStdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, test.wantStderr)
			}
			noFiles := "no scenario files found in " + dir
			if got := strings.Contains(stderr, noFiles); got != test.wantNoFiles {
				t.Errorf("stderr contains %q = %t, want %t\nstderr: %s", noFiles, got, test.wantNoFiles, stderr)
			}
		})
	}
}
