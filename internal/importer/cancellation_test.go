package importer

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// readerProgressLines is how often the reading loop of importFile logs
// "Progress": every 50000 lines it has read. The tests below use that log to
// tell how far the reader got.
const readerProgressLines = 50000

// writeReaderProgressInput writes an audit trail of readerProgressLines small
// records to dir and returns its path. A reader that reads all of it logs
// "Progress" once. Each record goes through the parse workers and the
// collector, so the reader can never be more than the channel buffers (a few
// hundred lines) ahead of the collector.
func writeReaderProgressInput(t *testing.T, dir string) string {
	t.Helper()
	const record = `{"id":"file:a","object":{"type":"file","path":"a"},"timestamps":{}}` + "\n"
	path := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(path, bytes.Repeat([]byte(record), readerProgressLines), 0o644); err != nil {
		t.Fatalf("write input: %v", err)
	}
	return path
}

// captureImportLog sends the global logger to a buffer until the test ends.
// The importer logs only from the goroutine that calls Run.
func captureImportLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	previous := log.Logger
	log.Logger = zerolog.New(logs)
	t.Cleanup(func() { log.Logger = previous })
	return logs
}

func readAllOfTheInput(logs *bytes.Buffer) bool {
	return strings.Contains(logs.String(), `"message":"Progress"`)
}

// requireNothingStaged fails if parent holds the case, its staging or a kept
// previous case.
func requireNothingStaged(t *testing.T, parent, caseName string) {
	t.Helper()
	for _, pattern := range []string{caseName, "." + caseName + ".import-*", ".replaced-" + caseName + "-*"} {
		matches, err := filepath.Glob(filepath.Join(parent, pattern))
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		if len(matches) != 0 {
			t.Errorf("left behind: %v", matches)
		}
	}
}

// A failed event write fails the import, so every line read after it is read
// and parsed for nothing. The reader has to stop as soon as the collector has
// failed instead of reading the rest of the input.
func TestRunStopsReadingAfterEventWriteFailure(t *testing.T) {
	dir := t.TempDir()
	logPath := writeReaderProgressInput(t, dir)
	logs := captureImportLog(t)
	config := func(caseName string) Config {
		caseDir := filepath.Join(dir, caseName)
		return Config{
			LogPaths:  []string{logPath},
			CaseName:  caseName,
			CaseDir:   caseDir,
			EventsDir: filepath.Join(caseDir, "events"),
			Workers:   1,
		}
	}

	// Control: an import that writes every event reads the whole input, and
	// the reader logs its progress on the way.
	if _, err := runWithWriterFactory(config("control"), func(string) (eventWriter, error) {
		return &stubEventWriter{}, nil
	}); err != nil {
		t.Fatalf("control import: %v", err)
	}
	if !readAllOfTheInput(logs) {
		t.Fatalf("the control import read the whole input without logging its progress; the measure does not work:\n%s", logs.String())
	}

	logs.Reset()
	_, err := runWithWriterFactory(config("write-failure"), func(string) (eventWriter, error) {
		return &stubEventWriter{writeErr: errors.New("injected write failure")}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("runWithWriterFactory() error = %v, want the injected write failure", err)
	}
	if readAllOfTheInput(logs) {
		t.Errorf("the reader read all %d lines after the first event write failed", readerProgressLines)
	}
	requireNothingStaged(t, dir, "write-failure")
}
