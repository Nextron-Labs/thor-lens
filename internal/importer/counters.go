package importer

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// Counters is the additive record accounting reported at every level of an
// import: per input file (FileResult), per import (Result), and per live
// batch and projection (liveDelta, liveProjectionState). Every field is a
// plain sum, so partial accountings combine with Add.
//
// Result and FileResult embed it, and encoding/json flattens embedded
// structs, so the field names are JSON keys of persisted live state and the
// declaration order is part of that encoding (see Result.MarshalJSON).
type Counters struct {
	InputLines                    int64
	InputBytes                    int64
	NormalizedLines               int64
	FallbackLines                 int64
	TimelineRows                  int64
	UntimedRows                   int64
	SourceRecords                 int64
	TimelineTimedRows             int64
	ObservationOnlyRows           int64
	FullyUntimedRows              int64
	AssessmentSourceRecords       int64
	TimedAssessmentRecords        int64
	DetectionBearingSourceRecords int64
	ExtractedLogTimes             int64
	ParseErrors                   int64
	TimestampErrors               int64
	Diagnostics                   int64
	// BlankLines counts the empty and whitespace-only input lines, which are
	// not records: InputLines = NormalizedLines + FallbackLines + BlankLines.
	// The key is omitted when zero. Live sources never hold a blank line, so
	// live batch metadata, whose encoding is hashed, does not change.
	BlankLines int64 `json:",omitempty"`
}

// Add accumulates other into c.
func (c *Counters) Add(other Counters) {
	c.InputLines += other.InputLines
	c.InputBytes += other.InputBytes
	c.NormalizedLines += other.NormalizedLines
	c.FallbackLines += other.FallbackLines
	c.TimelineRows += other.TimelineRows
	c.UntimedRows += other.UntimedRows
	c.SourceRecords += other.SourceRecords
	c.TimelineTimedRows += other.TimelineTimedRows
	c.ObservationOnlyRows += other.ObservationOnlyRows
	c.FullyUntimedRows += other.FullyUntimedRows
	c.AssessmentSourceRecords += other.AssessmentSourceRecords
	c.TimedAssessmentRecords += other.TimedAssessmentRecords
	c.DetectionBearingSourceRecords += other.DetectionBearingSourceRecords
	c.ExtractedLogTimes += other.ExtractedLogTimes
	c.ParseErrors += other.ParseErrors
	c.TimestampErrors += other.TimestampErrors
	c.Diagnostics += other.Diagnostics
	c.BlankLines += other.BlankLines
}

// addRecord counts an imported record, as parsed, and the timeline rows it
// became. The input lines and bytes are counted by the reader.
func (c *Counters) addRecord(parsed parsedLine) {
	for _, evt := range parsed.events {
		if timeline.IsUntimedEvent(evt) {
			c.UntimedRows++
			if strings.EqualFold(evt.RecordKind, "message") && evt.ObservedAt != nil {
				c.ObservationOnlyRows++
			} else {
				c.FullyUntimedRows++
			}
		} else {
			c.TimelineTimedRows++
			if evt.TimeKind == timeline.ExtractedLogTimeKind {
				c.ExtractedLogTimes++
			}
		}
		c.TimelineRows++
	}
	c.SourceRecords++
	assessmentRecord := false
	timedAssessmentRecord := false
	for _, evt := range parsed.events {
		if !strings.EqualFold(evt.RecordKind, "assessment") {
			continue
		}
		assessmentRecord = true
		if !timeline.IsUntimedEvent(evt) {
			timedAssessmentRecord = true
		}
	}
	if assessmentRecord {
		c.AssessmentSourceRecords++
		if timedAssessmentRecord {
			c.TimedAssessmentRecords++
		}
		if parsed.detectionBearing {
			c.DetectionBearingSourceRecords++
		}
	}
	if parsed.fallback {
		c.FallbackLines++
		c.ParseErrors++
	} else {
		c.NormalizedLines++
	}
	if parsed.diagnostic != nil {
		c.Diagnostics++
		if parsed.diagnostic.kind == diagnosticInvalidTimestamp {
			c.TimestampErrors++
		}
	}
}

// importAggregates is what the records of an import add up to besides their
// counters: the timeline rows by object type, time basis and record kind,
// the records by object type, the host names and the time range of the timed
// rows.
type importAggregates struct {
	objectTypeCounts       map[string]int64
	sourceObjectTypeCounts map[string]int64
	timeBasisCounts        map[string]int64
	recordKindCounts       map[string]int64
	hostnameSet            map[string]struct{}
	minTs, maxTs           time.Time
}

func newImportAggregates() importAggregates {
	return importAggregates{
		objectTypeCounts:       make(map[string]int64),
		sourceObjectTypeCounts: make(map[string]int64),
		timeBasisCounts:        make(map[string]int64),
		recordKindCounts:       make(map[string]int64),
		hostnameSet:            make(map[string]struct{}),
	}
}

// addRecord adds an imported record, as parsed, and its timeline rows.
func (a *importAggregates) addRecord(parsed parsedLine) {
	for _, evt := range parsed.events {
		a.objectTypeCounts[evt.ObjectType]++
		if evt.TimeBasis != "" {
			a.timeBasisCounts[evt.TimeBasis]++
		}
		if evt.RecordKind != "" {
			a.recordKindCounts[evt.RecordKind]++
		}
		if evt.Hostname != "" {
			a.hostnameSet[evt.Hostname] = struct{}{}
		}
		if timeline.IsUntimedEvent(evt) {
			continue
		}
		if a.minTs.IsZero() || evt.Ts.Before(a.minTs) {
			a.minTs = evt.Ts
		}
		if a.maxTs.IsZero() || evt.Ts.After(a.maxTs) {
			a.maxTs = evt.Ts
		}
	}
	if len(parsed.events) > 0 {
		a.sourceObjectTypeCounts[parsed.events[0].ObjectType]++
	}
}

// progress returns the case-wide snapshot of c for phase. InputBytes is
// reported as ProcessedBytes; the counters Progress does not carry stay out.
func (c Counters) progress(phase ProgressPhase, fileCount int) Progress {
	return Progress{
		Phase:                         phase,
		FileCount:                     fileCount,
		ProcessedBytes:                c.InputBytes,
		InputLines:                    c.InputLines,
		TimelineRows:                  c.TimelineRows,
		SourceRecords:                 c.SourceRecords,
		TimelineTimedRows:             c.TimelineTimedRows,
		ObservationOnlyRows:           c.ObservationOnlyRows,
		FullyUntimedRows:              c.FullyUntimedRows,
		AssessmentSourceRecords:       c.AssessmentSourceRecords,
		TimedAssessmentRecords:        c.TimedAssessmentRecords,
		DetectionBearingSourceRecords: c.DetectionBearingSourceRecords,
		Diagnostics:                   c.Diagnostics,
	}
}

// fileProgress is progress for a snapshot taken while the input file at
// fileIndex (zero-based) is detected or imported.
func (c Counters) fileProgress(phase ProgressPhase, fileCount, fileIndex int, path string) Progress {
	snapshot := c.progress(phase, fileCount)
	snapshot.CurrentFile = path
	snapshot.FileIndex = fileIndex + 1
	return snapshot
}

// fillMeta copies the counters into the matching case metadata fields.
func (c Counters) fillMeta(meta *timeline.CaseMeta) {
	meta.InputLines = c.InputLines
	meta.InputBytes = c.InputBytes
	meta.NormalizedLines = c.NormalizedLines
	meta.FallbackLines = c.FallbackLines
	meta.ParseErrors = c.ParseErrors
	meta.TimestampErrors = c.TimestampErrors
	meta.ImportDiagnostics = c.Diagnostics
	meta.TimelineRows = c.TimelineRows
	meta.UntimedRows = c.UntimedRows
	meta.SourceRecords = c.SourceRecords
	meta.TimelineTimedRows = c.TimelineTimedRows
	meta.ObservationOnlyRows = c.ObservationOnlyRows
	meta.FullyUntimedRows = c.FullyUntimedRows
	meta.AssessmentSourceRecords = c.AssessmentSourceRecords
	meta.TimedAssessmentRecords = c.TimedAssessmentRecords
	meta.DetectionBearingSourceRecords = c.DetectionBearingSourceRecords
	meta.ExtractedLogTimes = c.ExtractedLogTimes
	meta.BlankLines = c.BlankLines
}

// NormalizedSourceCounts returns the source counts of the case metadata that
// c fills, see timeline.CaseMeta.NormalizedSourceCounts.
func (c Counters) NormalizedSourceCounts() timeline.SourceCounts {
	var meta timeline.CaseMeta
	c.fillMeta(&meta)
	return meta.NormalizedSourceCounts()
}

// MarshalJSON keeps the key order Result had before its counters moved into
// Counters: the type-count maps sit between the thirteenth and fourteenth
// counter. Live batch IDs are SHA-256 digests of the encoded batch metadata,
// which contains a Result, and recovery verifies them again, so reordering
// the keys would make every batch persisted by an earlier release fail
// verification. The same holds for adding or removing a field of Result or
// Counters: that changes the persisted live format and is not a refactoring.
func (r Result) MarshalJSON() ([]byte, error) {
	return json.Marshal(resultJSON{
		Counters:               r.Counters,
		SourceObjectTypeCounts: r.SourceObjectTypeCounts,
		TimeBasisCounts:        r.TimeBasisCounts,
		RecordKindCounts:       r.RecordKindCounts,
		ExtractedLogTimes:      r.ExtractedLogTimes,
		ParseErrors:            r.ParseErrors,
		TimestampErrors:        r.TimestampErrors,
		Diagnostics:            r.Diagnostics,
		BlankLines:             r.BlankLines,
		ParseErrorReport:       r.ParseErrorReport,
		SkippedFiles:           r.SkippedFiles,
		FileResults:            r.FileResults,
	})
}

// resultJSON is the encoding of Result. Declaring the last five counters
// again shadows the embedded ones, so encoding/json writes them where the
// outer fields are declared (after the maps) instead of with the rest of
// Counters. BlankLines thus follows Diagnostics here as it does in FileResult.
type resultJSON struct {
	Counters
	SourceObjectTypeCounts map[string]int64
	TimeBasisCounts        map[string]int64
	RecordKindCounts       map[string]int64
	ExtractedLogTimes      int64
	ParseErrors            int64
	TimestampErrors        int64
	Diagnostics            int64
	BlankLines             int64 `json:",omitempty"`
	ParseErrorReport       string
	SkippedFiles           []string
	FileResults            []FileResult
}
