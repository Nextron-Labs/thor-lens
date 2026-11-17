package logging

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var timestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// A console line starts with the time in UTC to the millisecond and carries no
// color codes when it goes to a buffer or a file, which are not terminals.
func TestConsoleLinesOffATerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var buffer bytes.Buffer
	before := time.Now().UTC().Truncate(time.Millisecond)
	console, toFile := New(&buffer, false), New(file, false)
	console.Info().Str("case", "demo").Msg("Case activated")
	toFile.Warn().Msg("Low disk space")
	after := time.Now().UTC()

	written, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{buffer.String(), string(written)} {
		if strings.Contains(line, "\x1b[") {
			t.Errorf("line %q carries color codes", line)
		}
		stamp, rest, _ := strings.Cut(line, " ")
		at, err := time.Parse(TimeFormat, stamp)
		if !timestamp.MatchString(stamp) || err != nil || at.Before(before) || at.After(after) {
			t.Errorf("line %q starts with %q, want the time now in UTC with milliseconds", line, stamp)
		}
		if rest != "INF Case activated case=demo\n" && rest != "WRN Low disk space\n" {
			t.Errorf("line %q, want the level, message and fields after the time", line)
		}
	}
}

// A JSON line has the time in the same format under "time".
func TestJSONLines(t *testing.T) {
	var buffer bytes.Buffer
	logger := New(&buffer, true)
	logger.Info().Str("case", "demo").Msg("Case activated")

	var line map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &line); err != nil {
		t.Fatalf("line %q: %v", buffer.String(), err)
	}
	stamp, _ := line["time"].(string)
	if !timestamp.MatchString(stamp) || line["level"] != "info" || line["message"] != "Case activated" || line["case"] != "demo" {
		t.Errorf("line = %v, want time, level, message and fields", line)
	}
}
