package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// logTimestamp is the start of a log line: an RFC 3339 time in UTC with
// milliseconds.
var logTimestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// runThorlensStderr runs thorlens with args in dir with stderr redirected to a
// buffer, and returns that stderr as written, color codes included, and the
// exit code.
func runThorlensStderr(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], args...)
	command.Dir = dir
	command.Env = append(os.Environ(), runMainEnvironment+"=1")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	exitCode := 0
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run thorlens %q: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	return stderr.String(), exitCode
}

// logLines returns the lines of stderr that are log lines, not the error line
// that Execute prints.
func logLines(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		if line != "" && !strings.HasPrefix(line, "Error: ") {
			lines = append(lines, line)
		}
	}
	return lines
}

// A log redirected to a file is read days later: every line starts with the
// date and time in UTC to the millisecond, and carries no color codes, which
// only a terminal shows.
func TestLogLinesCarryUTCMillisecondsWithoutColorCodes(t *testing.T) {
	t.Parallel()
	stderr, exitCode := runThorlensStderr(t, evidenceDir(t), "import", "--log", "audit.jsonl", "--case", "demo")
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", exitCode, stderr)
	}
	if strings.Contains(stderr, "\x1b[") {
		t.Errorf("stderr is not a terminal but carries color codes:\n%q", stderr)
	}
	lines := logLines(stderr)
	if len(lines) == 0 {
		t.Fatal("import logged nothing")
	}
	for _, line := range lines {
		timestamp, rest, _ := strings.Cut(colorCodes.ReplaceAllString(line, ""), " ")
		if !logTimestamp.MatchString(timestamp) || !strings.HasPrefix(rest, "INF ") {
			t.Errorf("log line %q, want an RFC 3339 UTC time with milliseconds and the level", line)
		}
	}
}

// --log-format json writes one JSON object per line; --log-level drops the
// lines below it; --debug is --log-level debug and wins over a --log-level
// given with it.
func TestLogLevelAndFormatFlags(t *testing.T) {
	t.Parallel()
	const debugLine = "Debug logging enabled"
	for _, test := range []struct {
		name      string
		flags     []string
		json      bool
		wantInfo  bool
		wantDebug bool
	}{
		{name: "default", wantInfo: true},
		{name: "json", flags: []string{"--log-format", "json"}, json: true, wantInfo: true},
		{name: "warn", flags: []string{"--log-level", "warn"}},
		{name: "debug", flags: []string{"--log-level", "debug"}, wantInfo: true, wantDebug: true},
		{name: "debug flag", flags: []string{"--debug"}, wantInfo: true, wantDebug: true},
		{name: "debug flag wins", flags: []string{"--debug", "--log-level", "error"}, wantInfo: true, wantDebug: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			args := append(append([]string{}, test.flags...), "import", "--log", "audit.jsonl", "--case", "demo")
			stderr, exitCode := runThorlensStderr(t, evidenceDir(t), args...)
			if exitCode != 0 {
				t.Fatalf("thorlens %q: exit code = %d, want 0; stderr:\n%s", args, exitCode, stderr)
			}
			var info, debug bool
			for _, line := range logLines(stderr) {
				var level, message string
				if test.json {
					var record map[string]any
					if err := json.Unmarshal([]byte(line), &record); err != nil {
						t.Fatalf("log line %q is not JSON: %v", line, err)
					}
					timestamp, _ := record["time"].(string)
					if !logTimestamp.MatchString(timestamp) {
						t.Errorf("log line %q: time = %q, want an RFC 3339 UTC time with milliseconds", line, timestamp)
					}
					level, _ = record["level"].(string)
					message, _ = record["message"].(string)
				} else {
					fields := strings.Fields(line)
					if len(fields) < 3 {
						t.Fatalf("log line %q has no level and message", line)
					}
					level, message = map[string]string{"DBG": "debug", "INF": "info", "WRN": "warn", "ERR": "error"}[fields[1]], strings.Join(fields[2:], " ")
				}
				info = info || level == "info"
				debug = debug || (level == "debug" && strings.HasPrefix(message, debugLine))
			}
			if info != test.wantInfo || debug != test.wantDebug {
				t.Errorf("thorlens %q logged info lines %v and %q %v, want %v and %v; stderr:\n%s",
					args, info, debugLine, debug, test.wantInfo, test.wantDebug, stderr)
			}
		})
	}
}

// A level or format that does not exist is a mistake in the command line.
func TestUnknownLogLevelOrFormatExitsTwo(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--log-level", "verbose"}, `Error: invalid --log-level "verbose": use debug, info, warn or error`},
		{[]string{"--log-format", "xml"}, `Error: invalid --log-format "xml": use console or json`},
	} {
		t.Run(test.flags[0], func(t *testing.T) {
			t.Parallel()
			args := append(append([]string{}, test.flags...), "import", "--log", "audit.jsonl", "--case", "demo")
			stderr, exitCode := runThorlensStderr(t, evidenceDir(t), args...)
			if exitCode != 2 || !strings.Contains(stderr, test.want) {
				t.Errorf("thorlens %q = exit %d, stderr:\n%s\nwant exit 2 and %q", args, exitCode, stderr, test.want)
			}
		})
	}
}
