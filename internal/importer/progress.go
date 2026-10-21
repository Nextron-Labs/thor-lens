package importer

import (
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// ProgressPhase describes the current high-level stage of an import.
type ProgressPhase string

const (
	ProgressPhaseStarting   ProgressPhase = "starting"
	ProgressPhaseDetecting  ProgressPhase = "detecting"
	ProgressPhaseProcessing ProgressPhase = "processing"
	ProgressPhaseFinalizing ProgressPhase = "finalizing"
	ProgressPhasePersisting ProgressPhase = "persisting"
	ProgressPhasePublishing ProgressPhase = "publishing"
	ProgressPhaseCompleted  ProgressPhase = "completed"
)

// Progress is a point-in-time snapshot of an import. Counters are cumulative
// across all configured input files. CurrentFile is empty for case-wide phases.
type Progress struct {
	Phase                         ProgressPhase `json:"phase"`
	CurrentFile                   string        `json:"current_file,omitempty"`
	FileIndex                     int           `json:"file_index,omitempty"`
	FileCount                     int           `json:"file_count,omitempty"`
	ProcessedBytes                int64         `json:"processed_bytes"`
	TotalBytes                    int64         `json:"total_bytes"`
	InputLines                    int64         `json:"input_lines"`
	TimelineRows                  int64         `json:"timeline_rows"`
	SourceRecords                 int64         `json:"source_records"`
	TimelineTimedRows             int64         `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64         `json:"observation_only_rows"`
	FullyUntimedRows              int64         `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64         `json:"assessment_source_records"`
	TimedAssessmentRecords        int64         `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64         `json:"detection_bearing_source_records"`
	Diagnostics                   int64         `json:"diagnostics"`
}

const progressEmitInterval = 100 * time.Millisecond

// progressReporter serializes callback execution. Import workers may finish
// concurrently, but consumers always observe one complete snapshot at a time.
type progressReporter struct {
	callback func(Progress)
	total    int64

	mu       sync.Mutex
	lastEmit time.Time
}

func newProgressReporter(callback func(Progress), logPaths []string) *progressReporter {
	return &progressReporter{
		callback: callback,
		total:    inputSize(logPaths),
	}
}

func (r *progressReporter) report(progress Progress, force bool) {
	if r == nil || r.callback == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	if !force && !r.lastEmit.IsZero() && now.Sub(r.lastEmit) < progressEmitInterval {
		return
	}
	progress.TotalBytes = r.total
	if progress.ProcessedBytes < 0 {
		progress.ProcessedBytes = 0
	}
	if progress.ProcessedBytes > progress.TotalBytes && progress.TotalBytes > 0 {
		progress.ProcessedBytes = progress.TotalBytes
	}
	r.lastEmit = now
	r.callback(progress)
}

func inputSize(logPaths []string) int64 {
	var total int64
	for _, path := range logPaths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			total += info.Size()
		}
	}
	return total
}

// countingReader allows the collector to sample physical bytes consumed from
// plain and compressed inputs without synchronizing on the file-reading loop.
type countingReader struct {
	reader io.Reader
	bytes  atomic.Int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes.Add(int64(n))
	return n, err
}

func (r *countingReader) Count() int64 {
	return r.bytes.Load()
}
