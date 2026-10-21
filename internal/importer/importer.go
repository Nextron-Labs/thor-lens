package importer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog/log"
)

const (
	importDiagnosticReportName = "import_diagnostics.jsonl"
	unparsedObjectType         = "unparsed record"
)

// Config holds import configuration
type Config struct {
	LogPaths    []string
	CaseName    string
	CaseDir     string
	EventsDir   string
	Workers     int
	Replace     bool
	LogTimezone string
	Ingestion   *timeline.IngestionMeta
	Progress    func(Progress)

	// DiscardPrevious makes a replacement (Replace) delete the previous case
	// once the new one is published. By default the previous case directory,
	// with its analyst annotations, is kept in a hidden sibling.
	DiscardPrevious bool
	// OnPreviousCaseKept, when set, is called with the path of the kept
	// directory after a replacement was published. It is not called when
	// nothing was kept: no previous case, or DiscardPrevious.
	OnPreviousCaseKept func(dir string)

	progressReporter *progressReporter
}

// Result holds import statistics
type Result struct {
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
	SourceObjectTypeCounts        map[string]int64
	TimeBasisCounts               map[string]int64
	RecordKindCounts              map[string]int64
	ExtractedLogTimes             int64
	ParseErrors                   int64
	TimestampErrors               int64
	Diagnostics                   int64
	ParseErrorReport              string
	SkippedFiles                  []string
	FileResults                   []FileResult
}

// FileResult holds per-file import statistics
type FileResult struct {
	Path                          string
	Format                        LogFormat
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
	ParseErrorReport              string
}

// ImportDiagnosticRecord records every input issue and whether the raw record
// was preserved as a searchable timeline event.
type ImportDiagnosticRecord struct {
	SourceFile string `json:"source_file"`
	Format     string `json:"format"`
	Line       int64  `json:"line"`
	Kind       string `json:"kind"`
	Error      string `json:"error"`
	Preserved  bool   `json:"preserved"`
	Fallback   bool   `json:"fallback"`
	EventID    string `json:"event_id,omitempty"`
	RawSHA256  string `json:"raw_sha256"`
	RawLine    string `json:"raw_line"`
}

// ParseErrorRecord is retained as an alias for compatibility with callers
// that consumed the original diagnostic record type.
type ParseErrorRecord = ImportDiagnosticRecord

type eventWriter interface {
	Write(timeline.Event) error
	Flush() error
	Close() error
}

type eventWriterFactory func(string) (eventWriter, error)

// runIntoCase executes an import into a private staging case directory.
func runIntoCase(cfg Config, writerFactory eventWriterFactory) (*Result, error) {
	progress := cfg.progressReporter
	if progress == nil {
		progress = newProgressReporter(cfg.Progress, cfg.LogPaths)
	}
	fileCount := len(cfg.LogPaths)

	if cfg.CaseDir != "" {
		if err := os.MkdirAll(cfg.CaseDir, 0755); err != nil {
			return nil, err
		}
	}

	// Create parquet writer
	writer, err := writerFactory(cfg.EventsDir)
	if err != nil {
		return nil, err
	}
	writerClosed := false
	defer func() {
		if !writerClosed {
			_ = writer.Close()
		}
	}()

	// Initialize type registry (for audit trail). A named location preserves
	// daylight-saving transitions when naive log timestamps are normalized.
	logLocation, effectiveLogTimezone, err := resolveLogTimezone(cfg.LogTimezone)
	if err != nil {
		return nil, err
	}
	registry := types.NewRegistryWithLogLocation(logLocation)

	// Aggregated statistics
	result := &Result{}
	var minTs, maxTs time.Time
	objectTypeCounts := make(map[string]int64)
	sourceObjectTypeCounts := make(map[string]int64)
	timeBasisCounts := make(map[string]int64)
	recordKindCounts := make(map[string]int64)
	hostnameSet := make(map[string]struct{})
	var sourceFiles []string
	var sourceFormat string
	var scanEvidence *fileScanEvidenceTracker
	if cfg.Ingestion == nil {
		scanEvidence = &fileScanEvidenceTracker{}
	}
	sourceDescriptors := describeInputSources(cfg.LogPaths)
	parseReporter := newParseErrorReporter(filepath.Join(cfg.CaseDir, importDiagnosticReportName))
	reporterClosed := false
	defer func() {
		if !reporterClosed {
			_ = parseReporter.Close()
		}
	}()

	for fileIndex, logPath := range cfg.LogPaths {
		progress.report(Progress{
			Phase:                         ProgressPhaseDetecting,
			CurrentFile:                   logPath,
			FileIndex:                     fileIndex + 1,
			FileCount:                     fileCount,
			ProcessedBytes:                result.InputBytes,
			InputLines:                    result.InputLines,
			TimelineRows:                  result.TimelineRows,
			SourceRecords:                 result.SourceRecords,
			TimelineTimedRows:             result.TimelineTimedRows,
			ObservationOnlyRows:           result.ObservationOnlyRows,
			FullyUntimedRows:              result.FullyUntimedRows,
			AssessmentSourceRecords:       result.AssessmentSourceRecords,
			TimedAssessmentRecords:        result.TimedAssessmentRecords,
			DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
			Diagnostics:                   result.Diagnostics,
		}, true)
		log.Info().Str("file", logPath).Msg("Detecting format")

		format, err := DetectFormat(logPath)
		if err != nil && !errors.Is(err, ErrUnsupportedJSONDocument) {
			return nil, fmt.Errorf("detect format for %s: %w", logPath, err)
		}
		if format == FormatUnknown {
			log.Warn().Str("file", logPath).Msg("Unknown format; preserving every line as an unparsed record")
		}

		log.Info().Str("file", logPath).Str("format", format.String()).Msg("Importing file")
		progress.report(Progress{
			Phase:                         ProgressPhaseProcessing,
			CurrentFile:                   logPath,
			FileIndex:                     fileIndex + 1,
			FileCount:                     fileCount,
			ProcessedBytes:                result.InputBytes,
			InputLines:                    result.InputLines,
			TimelineRows:                  result.TimelineRows,
			SourceRecords:                 result.SourceRecords,
			TimelineTimedRows:             result.TimelineTimedRows,
			ObservationOnlyRows:           result.ObservationOnlyRows,
			FullyUntimedRows:              result.FullyUntimedRows,
			AssessmentSourceRecords:       result.AssessmentSourceRecords,
			TimedAssessmentRecords:        result.TimedAssessmentRecords,
			DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
			Diagnostics:                   result.Diagnostics,
		}, true)

		// Track source format
		if sourceFormat == "" {
			sourceFormat = format.String()
		} else if sourceFormat != format.String() {
			sourceFormat = "mixed"
		}
		sourceFiles = append(sourceFiles, sourceDescriptors[fileIndex].provenance)

		fr, err := processFile(
			cfg,
			fileIndex,
			logPath,
			sourceDescriptors[fileIndex],
			format,
			writer,
			registry,
			objectTypeCounts,
			sourceObjectTypeCounts,
			timeBasisCounts,
			recordKindCounts,
			hostnameSet,
			&minTs,
			&maxTs,
			parseReporter,
			scanEvidence,
			progress,
			Progress{
				Phase:                         ProgressPhaseProcessing,
				CurrentFile:                   logPath,
				FileIndex:                     fileIndex + 1,
				FileCount:                     fileCount,
				ProcessedBytes:                result.InputBytes,
				InputLines:                    result.InputLines,
				TimelineRows:                  result.TimelineRows,
				SourceRecords:                 result.SourceRecords,
				TimelineTimedRows:             result.TimelineTimedRows,
				ObservationOnlyRows:           result.ObservationOnlyRows,
				FullyUntimedRows:              result.FullyUntimedRows,
				AssessmentSourceRecords:       result.AssessmentSourceRecords,
				TimedAssessmentRecords:        result.TimedAssessmentRecords,
				DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
				Diagnostics:                   result.Diagnostics,
			},
		)
		if err != nil {
			return nil, err
		}

		result.InputLines += fr.InputLines
		result.InputBytes += fr.InputBytes
		result.NormalizedLines += fr.NormalizedLines
		result.FallbackLines += fr.FallbackLines
		result.TimelineRows += fr.TimelineRows
		result.UntimedRows += fr.UntimedRows
		result.SourceRecords += fr.SourceRecords
		result.TimelineTimedRows += fr.TimelineTimedRows
		result.ObservationOnlyRows += fr.ObservationOnlyRows
		result.FullyUntimedRows += fr.FullyUntimedRows
		result.AssessmentSourceRecords += fr.AssessmentSourceRecords
		result.TimedAssessmentRecords += fr.TimedAssessmentRecords
		result.DetectionBearingSourceRecords += fr.DetectionBearingSourceRecords
		result.ExtractedLogTimes += fr.ExtractedLogTimes
		result.ParseErrors += fr.ParseErrors
		result.TimestampErrors += fr.TimestampErrors
		result.Diagnostics += fr.Diagnostics
		result.FileResults = append(result.FileResults, *fr)
		progress.report(Progress{
			Phase:                         ProgressPhaseProcessing,
			CurrentFile:                   logPath,
			FileIndex:                     fileIndex + 1,
			FileCount:                     fileCount,
			ProcessedBytes:                result.InputBytes,
			InputLines:                    result.InputLines,
			TimelineRows:                  result.TimelineRows,
			SourceRecords:                 result.SourceRecords,
			TimelineTimedRows:             result.TimelineTimedRows,
			ObservationOnlyRows:           result.ObservationOnlyRows,
			FullyUntimedRows:              result.FullyUntimedRows,
			AssessmentSourceRecords:       result.AssessmentSourceRecords,
			TimedAssessmentRecords:        result.TimedAssessmentRecords,
			DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
			Diagnostics:                   result.Diagnostics,
		}, true)
	}

	if len(result.FileResults) == 0 || result.InputLines == 0 {
		return nil, fmt.Errorf("no input records found")
	}
	if result.InputLines != result.NormalizedLines+result.FallbackLines {
		return nil, fmt.Errorf(
			"input accounting mismatch: input=%d normalized=%d fallback=%d",
			result.InputLines,
			result.NormalizedLines,
			result.FallbackLines,
		)
	}

	if result.Diagnostics > 0 {
		result.ParseErrorReport = importDiagnosticReportName
	}
	progress.report(Progress{
		Phase:                         ProgressPhaseFinalizing,
		FileCount:                     fileCount,
		ProcessedBytes:                result.InputBytes,
		InputLines:                    result.InputLines,
		TimelineRows:                  result.TimelineRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		Diagnostics:                   result.Diagnostics,
	}, true)

	if err := writer.Close(); err != nil {
		writerClosed = true
		return nil, fmt.Errorf("close parquet writer: %w", err)
	}
	writerClosed = true

	if err := parseReporter.Close(); err != nil {
		reporterClosed = true
		return nil, fmt.Errorf("close import diagnostic report: %w", err)
	}
	reporterClosed = true

	// Collect hostnames
	var hostnames []string
	for h := range hostnameSet {
		if h != "" {
			hostnames = append(hostnames, h)
		}
	}
	sort.Strings(hostnames)
	result.SourceObjectTypeCounts = sourceObjectTypeCounts
	result.TimeBasisCounts = timeBasisCounts
	result.RecordKindCounts = recordKindCounts

	// Save metadata. Finite standard-v3 files still need explicit scan
	// completion evidence for population denominators; EOF alone is never
	// treated as proof that THOR completed the scan.
	importTime := time.Now().UTC()
	ingestionMeta := timeline.CloneIngestionMeta(cfg.Ingestion)
	if ingestionMeta == nil {
		ingestionMeta = scanEvidence.Build(result, importTime)
	}
	meta := &timeline.CaseMeta{
		CaseName:                      cfg.CaseName,
		SourceFile:                    strings.Join(sourceFiles, ", "),
		ImportTime:                    importTime,
		ToolVersion:                   version.Version,
		InputLines:                    result.InputLines,
		InputBytes:                    result.InputBytes,
		NormalizedLines:               result.NormalizedLines,
		FallbackLines:                 result.FallbackLines,
		ParseErrors:                   result.ParseErrors,
		TimestampErrors:               result.TimestampErrors,
		ImportDiagnostics:             result.Diagnostics,
		ParseErrorReport:              result.ParseErrorReport,
		TimelineRows:                  result.TimelineRows,
		UntimedRows:                   result.UntimedRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		ExtractedLogTimes:             result.ExtractedLogTimes,
		LogTimezone:                   effectiveLogTimezone,
		ObjectTypeCounts:              objectTypeCounts,
		SourceObjectTypeCounts:        sourceObjectTypeCounts,
		TimeBasisCounts:               timeBasisCounts,
		RecordKindCounts:              recordKindCounts,
		SourceFiles:                   sourceFiles,
		SourceFormat:                  sourceFormat,
		Hostnames:                     hostnames,
		SkippedFiles:                  result.SkippedFiles,
		Ingestion:                     ingestionMeta,
	}
	if !minTs.IsZero() {
		meta.MinTs = &minTs
	}
	if !maxTs.IsZero() {
		meta.MaxTs = &maxTs
	}

	progress.report(Progress{
		Phase:                         ProgressPhasePersisting,
		FileCount:                     fileCount,
		ProcessedBytes:                result.InputBytes,
		InputLines:                    result.InputLines,
		TimelineRows:                  result.TimelineRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		Diagnostics:                   result.Diagnostics,
	}, true)
	if err := meta.Save(cfg.CaseDir); err != nil {
		return nil, err
	}

	return result, nil
}

// processFile imports a single file
func processFile(
	cfg Config,
	fileOrder int,
	logPath string,
	source sourceDescriptor,
	format LogFormat,
	writer eventWriter,
	registry *types.Registry,
	objectTypeCounts map[string]int64,
	sourceObjectTypeCounts map[string]int64,
	timeBasisCounts map[string]int64,
	recordKindCounts map[string]int64,
	hostnameSet map[string]struct{},
	minTs, maxTs *time.Time,
	parseReporter *parseErrorReporter,
	scanEvidence *fileScanEvidenceTracker,
	progress *progressReporter,
	progressBase Progress,
) (*FileResult, error) {
	sourceLabel := source.provenance
	if sourceLabel == "" {
		sourceLabel = filepath.Base(logPath)
	}
	file, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}

	physicalReader := &countingReader{reader: file}
	reader, closeReader, err := decompressedLogReader(logPath, physicalReader)
	if err != nil {
		return nil, err
	}
	defer closeReader()

	// Statistics
	var inputLines, timelineRows, untimedRows, extractedLogTimes int64
	var sourceRecords, timelineTimedRows, observationOnlyRows, fullyUntimedRows int64
	var assessmentSourceRecords, timedAssessmentRecords, detectionBearingSourceRecords int64
	var normalizedLines, fallbackLines, parseErrors, timestampErrors, diagnostics int64

	// Worker pool
	lineChan := make(chan lineWork, cfg.Workers*100)
	resultChan := make(chan parsedLine, cfg.Workers*100)
	var wg sync.WaitGroup

	// Start workers
	for i := 0; i < cfg.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for work := range lineChan {
				resultChan <- parseInputLine(cfg.CaseName, format, work, registry)
			}
		}()
	}

	// Collector goroutine
	collectorDone := make(chan struct{})
	var collectorErr error
	go func() {
		defer close(collectorDone)
		var processedLines int64
		for parsed := range resultChan {
			processedLines++
			for i := range parsed.events {
				storage.NormalizeEventTimestamps(&parsed.events[i])
			}
			assignSourceEventIDs(cfg.CaseName, parsed.work, parsed.events)

			if parsed.diagnostic != nil && collectorErr == nil {
				eventID := ""
				if len(parsed.events) > 0 {
					eventID = parsed.events[0].EventID
				}
				record := ImportDiagnosticRecord{
					SourceFile: sourceLabel,
					Format:     format.String(),
					Line:       parsed.work.lineNum,
					Kind:       parsed.diagnostic.kind,
					Error:      parsed.diagnostic.message,
					Preserved:  true,
					Fallback:   parsed.fallback,
					EventID:    eventID,
					RawSHA256:  sha256Hex(parsed.work.line),
					RawLine:    parsed.work.line,
				}
				if err := parseReporter.Record(record); err != nil {
					collectorErr = fmt.Errorf(
						"record import diagnostic for %s line %d: %w",
						sourceLabel,
						parsed.work.lineNum,
						err,
					)
				}
			}

			lineWritten := collectorErr == nil
			for _, evt := range parsed.events {
				if collectorErr != nil {
					lineWritten = false
					continue
				}
				if err := writer.Write(evt); err != nil {
					collectorErr = fmt.Errorf(
						"write event for %s line %d: %w",
						sourceLabel,
						parsed.work.lineNum,
						err,
					)
					lineWritten = false
					continue
				}

				objectTypeCounts[evt.ObjectType]++
				if evt.TimeBasis != "" {
					timeBasisCounts[evt.TimeBasis]++
				}
				if evt.RecordKind != "" {
					recordKindCounts[evt.RecordKind]++
				}
				if evt.Hostname != "" {
					hostnameSet[evt.Hostname] = struct{}{}
				}
				if timeline.IsUntimedEvent(evt) {
					untimedRows++
					if strings.EqualFold(evt.RecordKind, "message") && evt.ObservedAt != nil {
						observationOnlyRows++
					} else {
						fullyUntimedRows++
					}
				} else {
					timelineTimedRows++
					if evt.TimeKind == timeline.ExtractedLogTimeKind {
						extractedLogTimes++
					}
					if minTs.IsZero() || evt.Ts.Before(*minTs) {
						*minTs = evt.Ts
					}
					if maxTs.IsZero() || evt.Ts.After(*maxTs) {
						*maxTs = evt.Ts
					}
				}
				timelineRows++
			}

			if !lineWritten {
				continue
			}
			scanEvidence.Record(format, fileOrder, parsed.work.lineNum, parsed.work.line)
			sourceRecords++
			if len(parsed.events) > 0 {
				sourceObjectTypeCounts[parsed.events[0].ObjectType]++
			}
			assessmentRecord := false
			timedAssessmentRecord := false
			detectionBearingRecord := false
			for _, evt := range parsed.events {
				if !strings.EqualFold(evt.RecordKind, "assessment") {
					continue
				}
				assessmentRecord = true
				if !timeline.IsUntimedEvent(evt) {
					timedAssessmentRecord = true
				}
				if hasNonEmptyReasons(evt.RawReasons) {
					detectionBearingRecord = true
				}
			}
			if assessmentRecord {
				assessmentSourceRecords++
				if timedAssessmentRecord {
					timedAssessmentRecords++
				}
				if detectionBearingRecord {
					detectionBearingSourceRecords++
				}
			}
			if parsed.fallback {
				fallbackLines++
				parseErrors++
			} else {
				normalizedLines++
			}
			if parsed.diagnostic != nil {
				diagnostics++
				if parsed.diagnostic.kind == diagnosticInvalidTimestamp {
					timestampErrors++
				}
			}

			if processedLines%1000 == 0 {
				snapshot := progressBase
				snapshot.ProcessedBytes += physicalReader.Count()
				snapshot.InputLines += processedLines
				snapshot.TimelineRows += timelineRows
				snapshot.SourceRecords += sourceRecords
				snapshot.TimelineTimedRows += timelineTimedRows
				snapshot.ObservationOnlyRows += observationOnlyRows
				snapshot.FullyUntimedRows += fullyUntimedRows
				snapshot.AssessmentSourceRecords += assessmentSourceRecords
				snapshot.TimedAssessmentRecords += timedAssessmentRecords
				snapshot.DetectionBearingSourceRecords += detectionBearingSourceRecords
				snapshot.Diagnostics += diagnostics
				progress.report(snapshot, false)
			}
		}
	}()

	// Read file line by line without Scanner's token-size ceiling. THOR JSONL
	// records can contain large raw objects, and overlong lines must be counted
	// and reported rather than failing invisibly.
	lineReader := bufio.NewReaderSize(reader, 1024*1024)
	var lineNum int64
	var readErr error
	var auditIdentity auditSourceIdentity
	for {
		line, err := lineReader.ReadString('\n')
		if len(line) > 0 {
			lineNum++
			line = strings.TrimRight(line, "\r\n")
			inputLines++
			if format == FormatAuditTrail {
				auditIdentity.Observe(line)
			}

			if lineNum%50000 == 0 {
				log.Info().Int64("lines", lineNum).Str("file", filepath.Base(logPath)).Msg("Progress")
			}

			lineChan <- lineWork{
				lineNum: lineNum, line: line, sourceFile: logPath,
				sourceIdentity: source.identity, sourceProvenance: source.provenance,
				auditIdentity: auditIdentity,
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			readErr = err
			break
		}
	}

	close(lineChan)
	wg.Wait()
	close(resultChan)
	<-collectorDone

	if readErr != nil {
		return nil, readErr
	}
	if collectorErr != nil {
		return nil, collectorErr
	}

	fr := &FileResult{
		Path:                          logPath,
		Format:                        format,
		InputLines:                    inputLines,
		InputBytes:                    stat.Size(),
		NormalizedLines:               normalizedLines,
		FallbackLines:                 fallbackLines,
		TimelineRows:                  timelineRows,
		UntimedRows:                   untimedRows,
		SourceRecords:                 sourceRecords,
		TimelineTimedRows:             timelineTimedRows,
		ObservationOnlyRows:           observationOnlyRows,
		FullyUntimedRows:              fullyUntimedRows,
		AssessmentSourceRecords:       assessmentSourceRecords,
		TimedAssessmentRecords:        timedAssessmentRecords,
		DetectionBearingSourceRecords: detectionBearingSourceRecords,
		ExtractedLogTimes:             extractedLogTimes,
		ParseErrors:                   parseErrors,
		TimestampErrors:               timestampErrors,
		Diagnostics:                   diagnostics,
	}
	if diagnostics > 0 {
		fr.ParseErrorReport = importDiagnosticReportName
	}

	log.Info().
		Str("file", filepath.Base(logPath)).
		Str("format", format.String()).
		Int64("lines", inputLines).
		Int64("normalized", normalizedLines).
		Int64("fallback", fallbackLines).
		Int64("events", timelineRows).
		Int64("untimed", untimedRows).
		Int64("extracted_log_times", extractedLogTimes).
		Int64("diagnostics", diagnostics).
		Msg("File imported")

	return fr, nil
}

type parseErrorReporter struct {
	path string
	mu   sync.Mutex
	file *os.File
	enc  *json.Encoder
}

func newParseErrorReporter(path string) *parseErrorReporter {
	return &parseErrorReporter{path: path}
}

func (r *parseErrorReporter) Record(record ParseErrorRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.file == nil {
		if err := os.MkdirAll(filepath.Dir(r.path), 0755); err != nil {
			return err
		}
		file, err := os.Create(r.path)
		if err != nil {
			return err
		}
		r.file = file
		r.enc = json.NewEncoder(file)
	}

	return r.enc.Encode(record)
}

func (r *parseErrorReporter) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	r.enc = nil
	return err
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

type lineWork struct {
	lineNum          int64
	line             string
	sourceFile       string
	sourceIdentity   string
	sourceProvenance string
	auditIdentity    auditSourceIdentity
}

const (
	diagnosticMalformedJSON     = "malformed_json"
	diagnosticUnsupportedSchema = "unsupported_schema"
	diagnosticNoEvents          = "no_events"
	diagnosticInvalidTimestamp  = "invalid_timestamp"
	diagnosticMissingField      = "missing_field"
)

var errUnsupportedRecordSchema = errors.New("unsupported record schema")

type lineDiagnostic struct {
	kind    string
	message string
}

type parsedLine struct {
	work       lineWork
	events     []timeline.Event
	diagnostic *lineDiagnostic
	fallback   bool
}

func parseInputLine(caseName string, format LogFormat, work lineWork, registry *types.Registry) parsedLine {
	var (
		events     []timeline.Event
		diagnostic *lineDiagnostic
		err        error
	)

	switch format {
	case FormatAuditTrail:
		events, diagnostic, err = processAuditTrailLine(caseName, work.line, registry)
	case FormatThorLog:
		events, diagnostic, err = processThorLogLineDetailed(caseName, work.line, registry)
	default:
		err = fmt.Errorf("%w: THOR log format could not be detected", errUnsupportedRecordSchema)
	}

	if err == nil && len(events) == 0 {
		err = fmt.Errorf("record produced no timeline events")
		diagnostic = &lineDiagnostic{kind: diagnosticNoEvents, message: err.Error()}
	}

	if err != nil {
		if diagnostic == nil {
			diagnostic = &lineDiagnostic{kind: classifyDiagnostic(err), message: err.Error()}
		}
		return parsedLine{
			work:       work,
			events:     []timeline.Event{fallbackEvent(caseName, work, diagnostic)},
			diagnostic: diagnostic,
			fallback:   true,
		}
	}

	for index := range events {
		if events[index].Hostname == "" {
			events[index].Hostname = work.auditIdentity.Hostname
		}
		if events[index].ScanID == "" {
			events[index].ScanID = work.auditIdentity.ScanID
		}
	}
	return parsedLine{work: work, events: events, diagnostic: diagnostic}
}

func classifyDiagnostic(err error) string {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxErr), errors.As(err, &typeErr):
		return diagnosticMalformedJSON
	case errors.Is(err, errUnsupportedRecordSchema):
		return diagnosticUnsupportedSchema
	default:
		return diagnosticUnsupportedSchema
	}
}

func fallbackEvent(caseName string, work lineWork, diagnostic *lineDiagnostic) timeline.Event {
	rawHash := sha256Hex(work.line)
	sourceName := sourceIdentityForWork(work)
	objectID := fmt.Sprintf("unparsed:%s:%d:%s", sourceName, work.lineNum, rawHash[:16])
	reasons, _ := json.Marshal(map[string]interface{}{
		"import_diagnostic": map[string]interface{}{
			"kind":        diagnostic.kind,
			"message":     diagnostic.message,
			"source_file": sourceName,
			"line":        work.lineNum,
			"raw_sha256":  rawHash,
			"preserved":   true,
		},
	})
	ts := timeline.UntimedTimestamp()
	return timeline.Event{
		EventID:       timeline.GenerateEventID(caseName, objectID, unparsedObjectType, timeline.UntimedTimeKind, ts),
		ObjectID:      objectID,
		Ts:            ts,
		TsPrecision:   timeline.UntimedTsPrecision,
		TimeKind:      timeline.UntimedTimeKind,
		TimeBasis:     timeline.TimeBasisNone,
		ObjectType:    unparsedObjectType,
		Title:         "Unparsed input record",
		Entity:        fmt.Sprintf("%s:%d", sourceName, work.lineNum),
		RawObject:     work.line,
		RawReasons:    string(reasons),
		RawReferences: "",
		RawRecord:     work.line,
		Level:         "ImportWarning",
		RecordKind:    "diagnostic",
	}
}

func assignSourceEventIDs(caseName string, work lineWork, events []timeline.Event) {
	rawHash := sha256Hex(work.line)
	sourceName := sourceIdentityForWork(work)
	duplicateCounts := make(map[string]int, len(events))
	for i := range events {
		events[i].SourceFile = sourceProvenanceForWork(work)
		events[i].SourceLine = work.lineNum
		sourceIdentity := fmt.Sprintf(
			"%s|source=%s|line=%d|raw=%s|time_basis=%s",
			events[i].ObjectID,
			sourceName,
			work.lineNum,
			rawHash,
			events[i].TimeBasis,
		)
		semanticIdentity := fmt.Sprintf(
			"%s\x00%s\x00%s\x00%s",
			sourceIdentity,
			events[i].ObjectType,
			events[i].TimeKind,
			events[i].Ts.UTC().Format(time.RFC3339Nano),
		)
		duplicateIndex := duplicateCounts[semanticIdentity]
		duplicateCounts[semanticIdentity] = duplicateIndex + 1
		if duplicateIndex > 0 {
			sourceIdentity = fmt.Sprintf("%s|duplicate=%d", sourceIdentity, duplicateIndex)
		}
		events[i].EventID = timeline.GenerateEventID(
			caseName,
			sourceIdentity,
			events[i].ObjectType,
			events[i].TimeKind,
			events[i].Ts,
		)
	}
}

func logicalSourceName(path string) string {
	return StripCompressionSuffix(filepath.Base(path))
}

type sourceDescriptor struct {
	identity   string
	provenance string
}

// describeInputSources preserves the historical basename identity for the
// common single-source case (including plain/compressed equivalence). Only logical
// basename collisions within one multi-input import receive path-qualified
// source keys, making SourceFile+SourceLine reversible and collision-free.
func describeInputSources(paths []string) []sourceDescriptor {
	logicalCounts := make(map[string]int, len(paths))
	for _, path := range paths {
		logicalCounts[logicalSourceName(path)]++
	}
	pathCounts := make(map[string]int, len(paths))
	descriptors := make([]sourceDescriptor, len(paths))
	for index, path := range paths {
		logical := logicalSourceName(path)
		if logicalCounts[logical] == 1 {
			descriptors[index] = sourceDescriptor{
				identity: logical, provenance: filepath.Base(path),
			}
			continue
		}
		qualified := filepath.ToSlash(filepath.Clean(path))
		pathCounts[qualified]++
		if pathCounts[qualified] > 1 {
			qualified = fmt.Sprintf("%s#input-%d", qualified, pathCounts[qualified])
		}
		descriptors[index] = sourceDescriptor{identity: qualified, provenance: qualified}
	}
	return descriptors
}

func sourceIdentityForWork(work lineWork) string {
	if work.sourceIdentity != "" {
		return work.sourceIdentity
	}
	return logicalSourceName(work.sourceFile)
}

func sourceProvenanceForWork(work lineWork) string {
	if work.sourceProvenance != "" {
		return work.sourceProvenance
	}
	return filepath.Base(work.sourceFile)
}

// processLine parses a single audit trail JSONL line and extracts timeline events
func processLine(caseName, line string, registry *types.Registry) ([]timeline.Event, error) {
	events, _, err := processAuditTrailLine(caseName, line, registry)
	return events, err
}

func processAuditTrailLine(caseName, line string, registry *types.Registry) ([]timeline.Event, *lineDiagnostic, error) {
	if registry == nil {
		registry = types.NewRegistry()
	}
	// Parse envelope
	var record timeline.AuditRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		return nil, nil, err
	}
	if record.Type == auditMessageType {
		return processAuditMessageLine(caseName, line)
	}
	if record.ID == "" {
		return nil, nil, fmt.Errorf("%w: audit record has no id", errUnsupportedRecordSchema)
	}
	if len(record.Object) == 0 || string(record.Object) == "null" {
		return nil, nil, fmt.Errorf("%w: audit record has no object", errUnsupportedRecordSchema)
	}

	// Get object type for routing
	objectType, err := record.GetObjectType()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid audit object: %v", errUnsupportedRecordSchema, err)
	}
	if objectType == "" {
		return nil, nil, fmt.Errorf("%w: audit object has no type", errUnsupportedRecordSchema)
	}

	var diagnostic *lineDiagnostic
	if record.Timestamps == nil {
		diagnostic = &lineDiagnostic{
			kind:    diagnosticMissingField,
			message: "audit record has no timestamps field; preserved as untimed",
		}
	} else {
		var invalidKinds []string
		for kind, value := range record.Timestamps {
			if _, err := parseTimestamp(value); err != nil {
				invalidKinds = append(invalidKinds, kind)
			}
		}
		if len(invalidKinds) > 0 {
			sort.Strings(invalidKinds)
			diagnostic = &lineDiagnostic{
				kind: diagnosticInvalidTimestamp,
				message: fmt.Sprintf(
					"invalid timestamp value(s) for kind(s) %s; raw record preserved",
					strings.Join(invalidKinds, ", "),
				),
			}
		}
	}

	// Get type handler
	handler := registry.Get(objectType)

	// OBSERVED is THOR's fallback scan timestamp, not an artifact or activity
	// timestamp. Preserve it separately and still allow source log grammars to
	// recover an occurrence time when the object contains one.
	var observedAt *time.Time
	if observed, exists := record.Timestamps["OBSERVED"]; exists {
		if parsed, err := parseTimestamp(observed); err == nil && !isStandardV3SentinelTimestamp(parsed) {
			observedAt = &parsed
		}
		delete(record.Timestamps, "OBSERVED")
	}

	// Extract timestamps from the timestamps map. Source-specific log grammars
	// also receive origin references so lookalike lines from unrelated files are
	// not assigned incorrect occurrence times.
	var timestamps []timeline.TimestampCandidate
	if referenceAware, ok := handler.(types.ReferenceAwareTypeHandler); ok {
		timestamps = referenceAware.ExtractTimestampsWithReferences(record.Object, record.Timestamps, record.References)
	} else {
		timestamps = handler.ExtractTimestamps(record.Object, record.Timestamps)
	}
	if len(timestamps) == 0 {
		timestamps = types.ExtractObjectTimestamps(record.Object)
	}
	if record.Type == auditRecordType {
		// Explicit v3 audit records share the standard log's unknown-date
		// sentinels. Keep them in raw_record without placing them on the
		// timeline. Legacy audit records retain their original event identities.
		usable := timestamps[:0]
		for _, candidate := range timestamps {
			if !isStandardV3SentinelTimestamp(candidate.Value) {
				usable = append(usable, candidate)
			}
		}
		timestamps = usable
	}
	sortTimestampCandidates(timestamps)

	// Extract title and entity
	title := handler.ExtractTitle(record.Object)
	entity := handler.ExtractEntity(record.Object)
	if reasonAware, ok := handler.(types.ReasonAwareTypeHandler); ok {
		entity = reasonAware.ExtractEntityWithReasons(record.Object, record.Reasons)
	}

	// Convert to raw JSON strings
	rawObject := string(record.Object)
	rawReasons := string(record.Reasons)
	rawReferences := string(record.References)

	// Calculate score from reasons
	score := calculateScore(record.Reasons)
	recordKind := ""
	if record.Type == auditRecordType {
		recordKind = "assessment"
	}

	if len(timestamps) == 0 {
		ts := timeline.UntimedTimestamp()
		return []timeline.Event{{
			EventID:       timeline.GenerateEventID(caseName, record.ID, objectType, timeline.UntimedTimeKind, ts),
			ObjectID:      record.ID,
			Ts:            ts,
			TsPrecision:   timeline.UntimedTsPrecision,
			TimeKind:      timeline.UntimedTimeKind,
			TimeBasis:     auditTimestampBasis(record, objectType, timeline.UntimedTimeKind),
			ObservedAt:    observedAt,
			RecordKind:    recordKind,
			ObjectType:    objectType,
			Title:         title,
			Entity:        entity,
			RawObject:     rawObject,
			RawReasons:    rawReasons,
			RawReferences: rawReferences,
			RawRecord:     line,
			Score:         score,
		}}, diagnostic, nil
	}

	// Generate events for each timestamp
	var events []timeline.Event
	for _, ts := range timestamps {
		eventID := timeline.GenerateEventID(caseName, record.ID, objectType, ts.TimeKind, ts.Value)

		precision := "second"
		if ts.Value.Nanosecond() != 0 {
			precision = "nanosecond"
		}

		events = append(events, timeline.Event{
			EventID:       eventID,
			ObjectID:      record.ID,
			Ts:            ts.Value,
			TsPrecision:   precision,
			TimeKind:      ts.TimeKind,
			TimeBasis:     auditTimestampBasis(record, objectType, ts.TimeKind),
			ObservedAt:    observedAt,
			RecordKind:    recordKind,
			ObjectType:    objectType,
			Title:         title,
			Entity:        entity,
			RawObject:     rawObject,
			RawReasons:    rawReasons,
			RawReferences: rawReferences,
			RawRecord:     line,
			Score:         score,
		})
	}

	return events, diagnostic, nil
}

func sortTimestampCandidates(candidates []timeline.TimestampCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].Value.Equal(candidates[j].Value) {
			return candidates[i].Value.Before(candidates[j].Value)
		}
		if candidates[i].TimeKind != candidates[j].TimeKind {
			return candidates[i].TimeKind < candidates[j].TimeKind
		}
		return candidates[i].Source < candidates[j].Source
	})
}

// hasNonEmptyReasons deliberately inspects JSON structure instead of relying
// on a non-empty serialized string. null, empty arrays/objects, scalar values,
// whitespace, and malformed JSON are not detection-bearing evidence.
func hasNonEmptyReasons(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	var value interface{}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return false
	}
	switch reasons := value.(type) {
	case []interface{}:
		return len(reasons) > 0
	case map[string]interface{}:
		return len(reasons) > 0
	default:
		return false
	}
}

// Reason represents a single reason from the audit trail
type Reason struct {
	Type      string    `json:"type"`
	Summary   string    `json:"summary"`
	Signature Signature `json:"signature"`
}

// Signature contains the score and metadata for a reason
type Signature struct {
	Score float64 `json:"score"`
}

// calculateScore computes the total score from reasons using THOR's formula:
// score = 100 * (1 - (1 - s0/100/2^0) * (1 - s1/100/2^1) * ...)
// Where scores are sorted descending. Result is rounded to nearest integer.
func calculateScore(reasonsJSON json.RawMessage) int {
	if len(reasonsJSON) == 0 || string(reasonsJSON) == "null" {
		return 0
	}

	// Parse reasons array
	var reasons []Reason
	if err := json.Unmarshal(reasonsJSON, &reasons); err != nil {
		return 0
	}

	if len(reasons) == 0 {
		return 0
	}

	// Extract scores
	var scores []float64
	for _, r := range reasons {
		if r.Signature.Score > 0 {
			scores = append(scores, r.Signature.Score)
		}
	}

	if len(scores) == 0 {
		return 0
	}

	// Sort descending
	sort.Slice(scores, func(i, j int) bool {
		return scores[i] > scores[j]
	})

	// Calculate total score using THOR formula
	product := 1.0
	for i, s := range scores {
		divisor := math.Pow(2, float64(i))
		product *= 1 - (s / 100 / divisor)
	}

	// Round to nearest integer
	return int(math.Round(100 * (1 - product)))
}
