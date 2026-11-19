package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/version"
)

// runMainEnvironment makes the test binary run main() with its arguments
// instead of the tests, so that a test sees what thorlens-agents prints and
// its exit code.
const runMainEnvironment = "THORLENS_AGENTS_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnvironment) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runAgents runs thorlens-agents with args in an empty directory and returns
// what it printed and its exit code.
func runAgents(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], args...)
	command.Dir = t.TempDir()
	command.Env = append(os.Environ(), runMainEnvironment+"=1")
	var out, errOut bytes.Buffer
	command.Stdout, command.Stderr = &out, &errOut
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run thorlens-agents %q: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), exitCode
}

// main exits as thorlens does: 0 when the command succeeds, 1 when it fails,
// such as validate finding a scenario that does not validate, and 2 when the
// command line is wrong.
func TestMainExitStatus(t *testing.T) {
	invalid := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(invalid, []byte("name: Missing id\nmission: m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name       string
		args       []string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"--version"}, wantStdout: "thorlens-agents version " + version.Version + "\n"},
		{name: "unknown command", args: []string{"no-such-command"}, wantExit: 2,
			wantStderr: `Error: unknown command "no-such-command" for "thorlens-agents"`},
		{name: "unknown flag", args: []string{"validate", "--no-such-flag"}, wantExit: 2,
			wantStderr: "Error: unknown flag: --no-such-flag"},
		{name: "invalid scenario", args: []string{"validate", "--scenario", invalid}, wantExit: 1,
			wantStderr: "❌ Validation failed: scenario validation failed: scenario id is required"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, exitCode := runAgents(t, test.args...)

			if exitCode != test.wantExit {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", exitCode, test.wantExit, stdout, stderr)
			}
			if test.wantStdout != "" && stdout != test.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout, test.wantStdout)
			}
			if !strings.Contains(stderr, test.wantStderr) || (test.wantStderr == "" && stderr != "") {
				t.Errorf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}
