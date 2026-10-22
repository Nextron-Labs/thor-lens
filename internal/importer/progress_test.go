package importer

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestRunReportsProgress(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	untimedLine := `{"id":"named-pipe:missing-time","object":{"type":"named pipe","pipe":"missing-time"},"reasons":null,"references":null}`
	content := auditTrailLine + "\n" + untimedLine + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	var (
		mu        sync.Mutex
		snapshots []Progress
	)
	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "progress",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   2,
		Progress: func(progress Progress) {
			mu.Lock()
			defer mu.Unlock()
			snapshots = append(snapshots, progress)
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	mu.Lock()
	got := append([]Progress(nil), snapshots...)
	mu.Unlock()
	if len(got) == 0 {
		t.Fatal("Run() did not report progress")
	}

	wantPhases := []ProgressPhase{
		ProgressPhaseStarting,
		ProgressPhaseDetecting,
		ProgressPhaseProcessing,
		ProgressPhaseFinalizing,
		ProgressPhasePersisting,
		ProgressPhasePublishing,
		ProgressPhaseCompleted,
	}
	phaseIndex := 0
	var previous Progress
	for _, snapshot := range got {
		if snapshot.TotalBytes != int64(len(content)) {
			t.Fatalf("TotalBytes = %d, want %d in snapshot %#v", snapshot.TotalBytes, len(content), snapshot)
		}
		if snapshot.ProcessedBytes < previous.ProcessedBytes ||
			snapshot.InputLines < previous.InputLines ||
			snapshot.TimelineRows < previous.TimelineRows ||
			snapshot.SourceRecords < previous.SourceRecords ||
			snapshot.TimelineTimedRows < previous.TimelineTimedRows ||
			snapshot.ObservationOnlyRows < previous.ObservationOnlyRows ||
			snapshot.FullyUntimedRows < previous.FullyUntimedRows ||
			snapshot.AssessmentSourceRecords < previous.AssessmentSourceRecords ||
			snapshot.TimedAssessmentRecords < previous.TimedAssessmentRecords ||
			snapshot.DetectionBearingSourceRecords < previous.DetectionBearingSourceRecords ||
			snapshot.Diagnostics < previous.Diagnostics {
			t.Fatalf("progress counters moved backwards: previous=%#v current=%#v", previous, snapshot)
		}
		if phaseIndex < len(wantPhases) && snapshot.Phase == wantPhases[phaseIndex] {
			phaseIndex++
		}
		if snapshot.Phase == ProgressPhaseProcessing && snapshot.CurrentFile != logPath {
			t.Fatalf("processing CurrentFile = %q, want %q", snapshot.CurrentFile, logPath)
		}
		previous = snapshot
	}
	if phaseIndex != len(wantPhases) {
		t.Fatalf("reported phases %#v do not contain ordered phases %#v", progressPhases(got), wantPhases)
	}

	final := got[len(got)-1]
	if final.Phase != ProgressPhaseCompleted {
		t.Fatalf("final phase = %q, want %q", final.Phase, ProgressPhaseCompleted)
	}
	if final.ProcessedBytes != int64(len(content)) ||
		final.InputLines != result.InputLines ||
		final.TimelineRows != result.TimelineRows ||
		final.SourceRecords != result.SourceRecords ||
		final.TimelineTimedRows != result.TimelineTimedRows ||
		final.ObservationOnlyRows != result.ObservationOnlyRows ||
		final.FullyUntimedRows != result.FullyUntimedRows ||
		final.AssessmentSourceRecords != result.AssessmentSourceRecords ||
		final.TimedAssessmentRecords != result.TimedAssessmentRecords ||
		final.DetectionBearingSourceRecords != result.DetectionBearingSourceRecords ||
		final.Diagnostics != result.Diagnostics {
		t.Fatalf("final progress %#v does not match result %#v", final, result)
	}
}

// TestRunReportsCumulativeCountersInEveryPhase pins the exact content of every
// snapshot of a two-input import: which counters each phase carries and that
// they are cumulative across inputs.
func TestRunReportsCumulativeCountersInEveryPhase(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	fixture := writeAccountingFixture(t, dir)
	total := fixture.sizes[0] + fixture.sizes[1]

	var (
		mu  sync.Mutex
		got []Progress
	)
	_, err := Run(Config{
		LogPaths: fixture.paths, CaseName: "phases", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
		Progress: func(progress Progress) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, progress)
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	afterFirst := Progress{
		ProcessedBytes: fixture.sizes[0], InputLines: 15, TimelineRows: 17, SourceRecords: 15,
		TimelineTimedRows: 7, ObservationOnlyRows: 1, FullyUntimedRows: 9,
		AssessmentSourceRecords: 8, TimedAssessmentRecords: 4, DetectionBearingSourceRecords: 6, Diagnostics: 5,
	}
	afterBoth := Progress{
		ProcessedBytes: total, InputLines: 27, TimelineRows: 30, SourceRecords: 27,
		TimelineTimedRows: 13, ObservationOnlyRows: 1, FullyUntimedRows: 16,
		AssessmentSourceRecords: 8, TimedAssessmentRecords: 4, DetectionBearingSourceRecords: 6, Diagnostics: 10,
	}
	snapshot := func(counters Progress, phase ProgressPhase, file int) Progress {
		counters.Phase = phase
		counters.FileCount = 2
		counters.TotalBytes = total
		if file > 0 {
			counters.CurrentFile = fixture.paths[file-1]
			counters.FileIndex = file
		}
		return counters
	}
	want := []Progress{
		snapshot(Progress{}, ProgressPhaseStarting, 0),
		snapshot(Progress{}, ProgressPhaseDetecting, 1),
		snapshot(Progress{}, ProgressPhaseProcessing, 1),
		snapshot(afterFirst, ProgressPhaseProcessing, 1),
		snapshot(afterFirst, ProgressPhaseDetecting, 2),
		snapshot(afterFirst, ProgressPhaseProcessing, 2),
		snapshot(afterBoth, ProgressPhaseProcessing, 2),
		snapshot(afterBoth, ProgressPhaseFinalizing, 0),
		snapshot(afterBoth, ProgressPhasePersisting, 0),
		snapshot(afterBoth, ProgressPhasePublishing, 0),
		snapshot(afterBoth, ProgressPhaseCompleted, 0),
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("reported %d snapshots, want %d: %+v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("snapshot %d =\n%+v\nwant\n%+v", index, got[index], want[index])
		}
	}
}

// pacedEventWriter accepts every event and pauses after chosen ones. The
// pauses let the 100 ms emit throttle expire so that mid-file snapshots,
// which are never forced, reach the callback deterministically.
type pacedEventWriter struct {
	written int
	pauses  map[int]time.Duration
}

func (w *pacedEventWriter) Write(timeline.Event) error {
	w.written++
	if pause := w.pauses[w.written]; pause > 0 {
		time.Sleep(pause)
	}
	return nil
}

func (w *pacedEventWriter) Flush() error { return nil }
func (w *pacedEventWriter) Close() error { return nil }

// TestRunReportsMidFileProgressWithCumulativeCounters covers the snapshots the
// collector emits every 1000 lines: they start from the counters of the
// inputs imported before and add what the current file has produced so far.
func TestRunReportsMidFileProgressWithCumulativeCounters(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	fixture := writeAccountingFixture(t, dir)
	// A 20-line cycle yields 24 timeline rows and distinct counts for every
	// counter a snapshot carries. 102 cycles are 2040 lines, so snapshots
	// fall at lines 1000 and 2000.
	cycle := []string{
		v3ThorAssessmentLine, liveTimedAssessment, liveMessage, flatThorLogLine,
		strings.Replace(flatThorLogLine, "2026-01-08T14:05:07Z", "not-a-time", 1), "not json",
		accountingMultiTimeAssessment, liveTimedAssessment, liveMessage, flatThorLogLine,
		strings.Replace(flatThorLogLine, "2026-01-08T14:05:07Z", "not-a-time", 1), "not json",
		accountingMultiTimeAssessment, liveTimedAssessment, liveMessage, "not json",
		accountingMultiTimeAssessment, liveTimedAssessment, "not json", accountingMultiTimeAssessment,
	}
	var lines []string
	for range 102 {
		lines = append(lines, cycle...)
	}
	large := filepath.Join(dir, "large.jsonl")
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(large, []byte(content), 0644); err != nil {
		t.Fatalf("write large input: %v", err)
	}
	// The reader consumes one 1 MiB chunk at a time; a smaller file is read
	// completely before the first line reaches the collector.
	if len(content) >= 1<<20 {
		t.Fatalf("large input is %d bytes, must stay below one 1 MiB read", len(content))
	}
	paths := []string{fixture.paths[0], large}
	total := fixture.sizes[0] + int64(len(content))

	var (
		mu  sync.Mutex
		got []Progress
	)
	_, err := runWithWriterFactory(Config{
		LogPaths: paths, CaseName: "mid-file", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
		Progress: func(progress Progress) {
			mu.Lock()
			defer mu.Unlock()
			if progress.Phase == ProgressPhaseProcessing && progress.FileIndex == 2 {
				got = append(got, progress)
			}
		},
	}, func(string) (eventWriter, error) {
		return &pacedEventWriter{pauses: map[int]time.Duration{
			100:  150 * time.Millisecond,
			1800: 150 * time.Millisecond,
		}}, nil
	})
	if err != nil {
		t.Fatalf("runWithWriterFactory() error = %v", err)
	}

	// Each snapshot is the counters of the first input (15 lines, 17 rows,
	// 7 timed, 1 observation-only, 9 fully untimed, 8 assessments of which 4
	// are timed and 6 carry reasons, 5 diagnostics) plus what the large input
	// has produced so far. A 20-line cycle adds 24 rows, 14 timed, 3
	// observation-only, 7 fully untimed, 9 assessments (8 timed, 5 with
	// reasons) and 6 diagnostics.
	midFile := func(counters Progress) Progress {
		counters.Phase = ProgressPhaseProcessing
		counters.CurrentFile = large
		counters.FileIndex = 2
		counters.FileCount = 2
		counters.TotalBytes = total
		return counters
	}
	want := []Progress{
		// Forced snapshot before the file is read.
		midFile(Progress{
			ProcessedBytes: fixture.sizes[0], InputLines: 15, TimelineRows: 17, SourceRecords: 15,
			TimelineTimedRows: 7, ObservationOnlyRows: 1, FullyUntimedRows: 9,
			AssessmentSourceRecords: 8, TimedAssessmentRecords: 4, DetectionBearingSourceRecords: 6, Diagnostics: 5,
		}),
		// After 1000 and 2000 lines.
		midFile(Progress{
			ProcessedBytes: total, InputLines: 1015, TimelineRows: 1217, SourceRecords: 1015,
			TimelineTimedRows: 707, ObservationOnlyRows: 151, FullyUntimedRows: 359,
			AssessmentSourceRecords: 458, TimedAssessmentRecords: 404, DetectionBearingSourceRecords: 256, Diagnostics: 305,
		}),
		midFile(Progress{
			ProcessedBytes: total, InputLines: 2015, TimelineRows: 2417, SourceRecords: 2015,
			TimelineTimedRows: 1407, ObservationOnlyRows: 301, FullyUntimedRows: 709,
			AssessmentSourceRecords: 908, TimedAssessmentRecords: 804, DetectionBearingSourceRecords: 506, Diagnostics: 605,
		}),
		// Forced snapshot after the whole file (2040 lines).
		midFile(Progress{
			ProcessedBytes: total, InputLines: 2055, TimelineRows: 2465, SourceRecords: 2055,
			TimelineTimedRows: 1435, ObservationOnlyRows: 307, FullyUntimedRows: 723,
			AssessmentSourceRecords: 926, TimedAssessmentRecords: 820, DetectionBearingSourceRecords: 516, Diagnostics: 617,
		}),
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("reported %d processing snapshots for the large input, want %d: %+v", len(got), len(want), got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("snapshot %d =\n%+v\nwant\n%+v", index, got[index], want[index])
		}
	}
}

func TestProgressReporterSerializesCallback(t *testing.T) {
	var active atomic.Int64
	var maximum atomic.Int64
	reporter := newProgressReporter(func(Progress) {
		current := active.Add(1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(100 * time.Microsecond)
		active.Add(-1)
	}, nil)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			reporter.report(Progress{Phase: ProgressPhaseProcessing}, true)
		}()
	}
	close(start)
	wg.Wait()

	if got := maximum.Load(); got != 1 {
		t.Fatalf("maximum concurrent callbacks = %d, want 1", got)
	}
}

func TestProgressReporterThrottlesIntermediateSnapshots(t *testing.T) {
	var calls atomic.Int64
	reporter := newProgressReporter(func(Progress) {
		calls.Add(1)
	}, nil)
	reporter.lastEmit = time.Now()

	reporter.report(Progress{Phase: ProgressPhaseProcessing}, false)
	if got := calls.Load(); got != 0 {
		t.Fatalf("intermediate callback count = %d, want 0", got)
	}
	reporter.report(Progress{Phase: ProgressPhaseFinalizing}, true)
	if got := calls.Load(); got != 1 {
		t.Fatalf("forced callback count = %d, want 1", got)
	}
}

func progressPhases(snapshots []Progress) []ProgressPhase {
	phases := make([]ProgressPhase, 0, len(snapshots))
	for _, snapshot := range snapshots {
		phases = append(phases, snapshot.Phase)
	}
	return phases
}
