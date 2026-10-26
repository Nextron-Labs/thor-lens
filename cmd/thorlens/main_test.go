package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// runMainEnvironment makes the test binary run main() with its arguments
// instead of the tests, so that a test sees what thorlens prints and its exit
// code.
const runMainEnvironment = "THORLENS_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnvironment) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const testAuditLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07.123456789Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

type commandResult struct {
	stdout   string
	stderr   string
	exitCode int
}

var colorCodes = regexp.MustCompile("\x1b\\[[0-9;]*m")

// runThorlens runs thorlens with args in dir and returns what it printed, without
// the log's color codes, and its exit code.
func runThorlens(t *testing.T, dir string, args ...string) commandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], args...)
	command.Dir = dir
	command.Env = append(os.Environ(), runMainEnvironment+"=1")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	exitCode := 0
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run thorlens %q: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	return commandResult{
		stdout:   colorCodes.ReplaceAllString(stdout.String(), ""),
		stderr:   colorCodes.ReplaceAllString(stderr.String(), ""),
		exitCode: exitCode,
	}
}

// evidenceDir returns a directory with the THOR audit logs audit.jsonl and
// other.jsonl, one record each.
func evidenceDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"audit.jsonl", "other.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(testAuditLine+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// errorLines returns the lines of stderr that report an error.
func errorLines(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "Error: ") || strings.Contains(line, "Command failed") {
			lines = append(lines, line)
		}
	}
	return lines
}

// reportProblems fails the test with problems and what thorlens printed.
func reportProblems(t *testing.T, problems []string, result commandResult) {
	t.Helper()
	if len(problems) == 0 {
		return
	}
	t.Errorf("%s\nexit code %d, stdout:\n%s\nstderr:\n%s",
		strings.Join(problems, "\n"), result.exitCode, indent(result.stdout), indent(result.stderr))
}

func indent(text string) string {
	if text == "" {
		return "    (nothing)"
	}
	return "    " + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n    ")
}

// A command that fails prints its error once, as one line and without the
// usage, and exits 1.
func TestFailedCommandPrintsItsErrorOnce(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		setup [][]string
		args  []string
		want  string
	}{
		{
			name: "missing log file",
			args: []string{"import", "--log", "missing.jsonl", "--case", "demo"},
			want: "Error: log file not found: missing.jsonl",
		},
		{
			name:  "existing case",
			setup: [][]string{{"import", "--log", "audit.jsonl", "--case", "demo"}},
			args:  []string{"import", "--log", "audit.jsonl", "--case", "demo"},
			want:  "Error: import failed: case already exists: " + filepath.Join("cases", "demo") + " (use --replace to replace it)",
		},
		{
			name: "missing case to serve",
			args: []string{"serve", "--case", "./cases/nonexistent"},
			want: "Error: case not found: ./cases/nonexistent (missing meta.json)",
		},
		{
			name: "comma-separated log files",
			args: []string{"import", "--log", "audit.jsonl,other.jsonl", "--case", "demo"},
			want: "Error: log file not found: audit.jsonl,other.jsonl (--log takes one path; repeat --log for each file)",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := evidenceDir(t)
			for _, args := range test.setup {
				if result := runThorlens(t, dir, args...); result.exitCode != 0 {
					t.Fatalf("setup %q: exit %d\n%s", args, result.exitCode, result.stderr)
				}
			}
			result := runThorlens(t, dir, test.args...)
			var problems []string
			if result.exitCode != 1 {
				problems = append(problems, fmt.Sprintf("exit code = %d, want 1", result.exitCode))
			}
			if got := errorLines(result.stderr); len(got) != 1 || got[0] != test.want {
				problems = append(problems, fmt.Sprintf("error lines = %q, want only %q", got, test.want))
			}
			if !strings.HasSuffix(result.stderr, test.want+"\n") {
				problems = append(problems, "stderr does not end with the error")
			}
			if strings.Contains(result.stderr, "Usage:") {
				problems = append(problems, "a failed command printed its usage")
			}
			if result.stdout != "" {
				problems = append(problems, fmt.Sprintf("stdout = %q, want nothing", result.stdout))
			}
			reportProblems(t, problems, result)
		})
	}
}

// A mistake in the command line exits 2. An unknown command or flag, a flag
// value of the wrong type, a missing required flag and an unexpected argument
// are followed by the usage of the command; an invalid value or combination
// that thorlens finds is reported in one line.
func TestCommandLineMistakeExitsTwo(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		args []string
		// want is the first line of stderr, or all of it when usage is empty.
		want string
		// usage is the start of the usage that must follow the error.
		usage string
	}{
		{
			name:  "unknown flag",
			args:  []string{"import", "--lgo", "audit.jsonl", "--case", "demo"},
			want:  "Error: unknown flag: --lgo",
			usage: "Usage:\n  thorlens import [flags]\n",
		},
		{
			name:  "missing required flag",
			args:  []string{"import", "--log", "audit.jsonl"},
			want:  `Error: required flag(s) "case" not set`,
			usage: "Usage:\n  thorlens import [flags]\n",
		},
		{
			name:  "malformed flag value",
			args:  []string{"serve", "--port", "abc"},
			want:  `Error: invalid argument "abc" for "-p, --port" flag: strconv.ParseInt: parsing "abc": invalid syntax`,
			usage: "Usage:\n  thorlens serve [flags]\n",
		},
		{
			name:  "log file as an argument",
			args:  []string{"import", "audit.jsonl", "--case", "demo"},
			want:  `Error: unexpected argument "audit.jsonl": pass each log file with its own --log, or use --log-dir`,
			usage: "Usage:\n  thorlens import [flags]\n",
		},
		{
			name:  "unquoted glob after --log",
			args:  []string{"import", "--log", "audit.jsonl", "other.jsonl", "--case", "demo"},
			want:  `Error: unexpected argument "other.jsonl": pass each log file with its own --log, or use --log-dir`,
			usage: "Usage:\n  thorlens import [flags]\n",
		},
		{
			name:  "case path as an argument to serve",
			args:  []string{"serve", "extra", "--case", "./cases/nonexistent"},
			want:  `Error: unexpected argument "extra": open a case with --case`,
			usage: "Usage:\n  thorlens serve [flags]\n",
		},
		{
			name:  "unknown command",
			args:  []string{"serv"},
			want:  `Error: unknown command "serv" for "thorlens"`,
			usage: "\nDid you mean this?\n\tserve\n\nUsage:\n  thorlens [command]\n",
		},
		{
			name: "no log files",
			args: []string{"import", "--case", "demo"},
			want: "Error: no log files specified; use --log or --log-dir",
		},
		{
			name: "invalid case name",
			args: []string{"import", "--log", "audit.jsonl", "--case", "../escape"},
			want: "Error: invalid --case: case name must not be a relative or hidden path",
		},
		{
			name: "no workers",
			args: []string{"import", "--log", "audit.jsonl", "--case", "demo", "--workers", "0"},
			want: "Error: --workers must be between 1 and 64",
		},
		{
			name: "too many workers",
			args: []string{"import", "--log", "audit.jsonl", "--case", "demo", "--workers", "65"},
			want: "Error: --workers must be between 1 and 64",
		},
		{
			name: "new case with a Windows device name",
			args: []string{"import", "--log", "audit.jsonl", "--case", "CON"},
			want: `Error: invalid --case: case name "CON" is a device name reserved by Windows`,
		},
		{
			name: "new case with a character Windows refuses",
			args: []string{"import", "--log", "audit.jsonl", "--case", "a:b"},
			want: `Error: invalid --case: case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)`,
		},
		{
			name: "new case with a trailing period",
			args: []string{"import", "--log", "audit.jsonl", "--case", "report."},
			want: "Error: invalid --case: case name must not end with a period (Windows removes it from folder names)",
		},
		{
			name: "discard without replace",
			args: []string{"import", "--log", "audit.jsonl", "--case", "demo", "--discard-previous"},
			want: "Error: --discard-previous requires --replace",
		},
		{
			name: "unknown log timezone",
			args: []string{"import", "--log", "audit.jsonl", "--case", "demo", "--log-timezone", "Mars/Olympus"},
			want: `Error: invalid --log-timezone: load log timezone "Mars/Olympus": unknown time zone Mars/Olympus`,
		},
		{
			name: "stdio MCP without a case",
			args: []string{"serve", "--mcp-stdio"},
			want: "Error: --case is required when --mcp-stdio is used",
		},
		{
			name: "receiver option without a receiver",
			args: []string{"serve", "--ingest-tls-cert", "receiver.crt"},
			want: "Error: --ingest-listen is required when network ingestion options are used",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := evidenceDir(t)
			result := runThorlens(t, dir, test.args...)
			var problems []string
			if result.exitCode != 2 {
				problems = append(problems, fmt.Sprintf("exit code = %d, want 2", result.exitCode))
			}
			if test.usage == "" {
				if result.stderr != test.want+"\n" {
					problems = append(problems, fmt.Sprintf("stderr is not only %q", test.want))
				}
			} else {
				first, rest, _ := strings.Cut(result.stderr, "\n")
				if first != test.want || !strings.HasPrefix(rest, test.usage) {
					problems = append(problems, fmt.Sprintf("stderr does not start with %q and then %q", test.want, test.usage))
				}
				if got := errorLines(result.stderr); len(got) != 1 {
					problems = append(problems, fmt.Sprintf("error lines = %q, want one", got))
				}
			}
			if result.stdout != "" {
				problems = append(problems, fmt.Sprintf("stdout = %q, want nothing", result.stdout))
			}
			if _, err := os.Stat(filepath.Join(dir, "cases")); !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, fmt.Sprintf("a rejected command line created the cases directory: %v", err))
			}
			reportProblems(t, problems, result)
		})
	}
}

func TestHelpVersionAndImportExitZero(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "version", args: []string{"--version"}, want: "thorlens version "},
		{name: "no command", args: nil, want: "Available Commands:"},
		{name: "import help", args: []string{"import", "--help"}, want: "Usage:\n  thorlens import [flags]\n"},
		{name: "import", args: []string{"import", "--log", "audit.jsonl", "--case", "demo"}, want: "IMPORT COMPLETED SUCCESSFULLY"},
		{name: "import with the most workers", args: []string{"import", "--log", "audit.jsonl", "--case", "demo", "--workers", "64"}, want: "IMPORT COMPLETED SUCCESSFULLY"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := runThorlens(t, evidenceDir(t), test.args...)
			var problems []string
			if result.exitCode != 0 {
				problems = append(problems, fmt.Sprintf("exit code = %d, want 0", result.exitCode))
			}
			if !strings.Contains(result.stdout, test.want) {
				problems = append(problems, fmt.Sprintf("stdout does not contain %q", test.want))
			}
			if got := errorLines(result.stderr); len(got) != 0 {
				problems = append(problems, fmt.Sprintf("error lines = %q, want none", got))
			}
			reportProblems(t, problems, result)
		})
	}
}

// --log takes its value as one path, so a log file name may contain a comma.
func TestImportTakesALogPathWithAComma(t *testing.T) {
	t.Parallel()
	dir := evidenceDir(t)
	if err := os.WriteFile(filepath.Join(dir, "scan,1.jsonl"), []byte(testAuditLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := runThorlens(t, dir, "import", "--log", "scan,1.jsonl", "--case", "comma")
	var problems []string
	if result.exitCode != 0 {
		problems = append(problems, fmt.Sprintf("exit code = %d, want 0", result.exitCode))
	}
	if !strings.Contains(result.stdout, "Files processed:                1\n") || !strings.Contains(result.stdout, " scan,1.jsonl ") {
		problems = append(problems, "the summary does not list scan,1.jsonl as the one file processed")
	}
	reportProblems(t, problems, result)
}

// The import log gives the duration with its unit, like the summary does.
func TestImportLogsItsDurationWithAUnit(t *testing.T) {
	t.Parallel()
	result := runThorlens(t, evidenceDir(t), "import", "--log", "audit.jsonl", "--case", "demo")
	if result.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", result.exitCode, result.stderr)
	}
	complete := regexp.MustCompile(`Import complete .*\bduration=(\S+)`).FindStringSubmatch(result.stderr)
	if complete == nil {
		t.Fatalf("no Import complete line with a duration:\n%s", result.stderr)
	}
	if _, err := time.ParseDuration(complete[1]); err != nil {
		t.Errorf("Import complete logs duration=%s, want a duration with its unit", complete[1])
	}
}
