package importer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/timeline"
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
// The importer logs only from the goroutine that calls Run, except for the
// panics that its parse workers and collector recover.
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

// cancellingWriter cancels the import at its first event write, as a signal
// that arrives while the import reads does. Its writes succeed.
type cancellingWriter struct {
	stubEventWriter
	cancel context.CancelFunc
}

func (w *cancellingWriter) Write(event timeline.Event) error {
	w.cancel()
	return w.stubEventWriter.Write(event)
}

func TestRunStopsReadingAndRemovesStagingWhenCancelled(t *testing.T) {
	dir := t.TempDir()
	logPath := writeReaderProgressInput(t, dir)
	logs := captureImportLog(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	caseDir := filepath.Join(dir, "case")

	_, err := runWithWriterFactory(Config{
		LogPaths:  []string{logPath},
		CaseName:  "case",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
		Context:   ctx,
	}, func(string) (eventWriter, error) {
		return &cancellingWriter{cancel: cancel}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runWithWriterFactory() error = %v, want the import cancelled", err)
	}
	if readAllOfTheInput(logs) {
		t.Errorf("the reader read all %d lines after the import was cancelled", readerProgressLines)
	}
	requireNothingStaged(t, dir, "case")
}

func TestRunWithCancelledContextImportsNothing(t *testing.T) {
	fx := newReplaceFixture(t)
	before := snapshotTree(t, fx.caseDir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := fx.config()
	cfg.Context = ctx

	importStarted := false
	_, err := runWithWriterFactory(cfg, func(string) (eventWriter, error) {
		importStarted = true
		return &stubEventWriter{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runWithWriterFactory() error = %v, want the import cancelled", err)
	}
	if importStarted {
		t.Error("a cancelled import started")
	}
	requireSameTree(t, "previous case", before, snapshotTree(t, fx.caseDir))
	requireDirEntries(t, fx.dir, "case", "input.jsonl")
}

// A replacement cancelled while it imports leaves the previous case where and
// as it was, and lets go of the case lock.
func TestRunCancelledReplacementLeavesPreviousCaseUntouched(t *testing.T) {
	fx := newReplaceFixture(t)
	before := snapshotTree(t, fx.caseDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := fx.config()
	cfg.Context = ctx

	_, err := runWithWriterFactory(cfg, func(string) (eventWriter, error) {
		return &cancellingWriter{cancel: cancel}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runWithWriterFactory() error = %v, want the import cancelled", err)
	}
	requireSameTree(t, "previous case", before, snapshotTree(t, fx.caseDir))
	requireAnalystWork(t, fx.caseDir)
	requireDirEntries(t, fx.dir, "case", "input.jsonl")
	lock, err := filelock.Acquire(filepath.Join(fx.caseDir, caseLockFileName))
	if err != nil {
		t.Fatalf("the cancelled replacement still holds the case lock: %v", err)
	}
	_ = lock.Close()
}

// Syncing a staged case takes seconds, as long as the rest of a small import.
// A cancel does not wait for it to finish.
func TestSyncStagedCaseStopsWhenCancelled(t *testing.T) {
	stageDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stageDir, "meta.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := syncStagedCase(ctx, stageDir); err != nil {
		t.Fatalf("syncStagedCase() = %v, want the case synced", err)
	}
	cancel()
	if err := syncStagedCase(ctx, stageDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("syncStagedCase() after a cancel = %v, want it cancelled", err)
	}
}

// An import cancelled after it has read a file stops before it detects the
// next one.
func TestRunCancelledBetweenFilesStopsBeforeTheNextFile(t *testing.T) {
	dir := t.TempDir()
	fixture := writeAccountingFixture(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	caseDir := filepath.Join(dir, "case")
	var phases []string
	_, err := runWithWriterFactory(Config{
		LogPaths: fixture.paths, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, Context: ctx,
		Progress: func(snapshot Progress) {
			phases = append(phases, fmt.Sprintf("%s %d", snapshot.Phase, snapshot.FileIndex))
			if snapshot.Phase == ProgressPhaseProcessing && snapshot.InputLines > 0 {
				cancel()
			}
		},
	}, func(string) (eventWriter, error) {
		return &stubEventWriter{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runWithWriterFactory() error = %v, want the import cancelled", err)
	}
	if want := []string{"starting 0", "detecting 1", "processing 1", "processing 1"}; !slices.Equal(phases, want) {
		t.Errorf("progress phases = %q, want %q", phases, want)
	}
	requireNothingStaged(t, dir, "case")
}
