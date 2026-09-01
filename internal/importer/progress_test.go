package importer

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
