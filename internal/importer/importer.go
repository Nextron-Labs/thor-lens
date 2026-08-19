package importer

import (
	"bufio"
	"compress/gzip"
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
	Progress    func(Progress)

	progressReporter *progressReporter
}

// Result holds import statistics
type Result struct {
	InputLines        int64
	InputBytes        int64
	NormalizedLines   int64
	FallbackLines     int64
	TimelineRows      int64
	UntimedRows       int64
	ExtractedLogTimes int64
	ParseErrors       int64
	TimestampErrors   int64
	Diagnostics       int64
	ParseErrorReport  string
	SkippedFiles      []string
	FileResults       []FileResult
}

// FileResult holds per-file import statistics
type FileResult struct {
	Path              string
	Format            LogFormat
	InputLines        int64
	InputBytes        int64
	NormalizedLines   int64
	FallbackLines     int64
	TimelineRows      int64
	UntimedRows       int64
	ExtractedLogTimes int64
	ParseErrors       int64
	TimestampErrors   int64
	Diagnostics       int64
	ParseErrorReport  string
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
	hostnameSet := make(map[string]struct{})
	var sourceFiles []string
	var sourceFormat string
	parseReporter := newParseErrorReporter(filepath.Join(cfg.CaseDir, importDiagnosticReportName))
	reporterClosed := false
	defer func() {
		if !reporterClosed {
			_ = parseReporter.Close()
		}
	}()

	for fileIndex, logPath := range cfg.LogPaths {
		progress.report(Progress{
			Phase:          ProgressPhaseDetecting,
			CurrentFile:    logPath,
			FileIndex:      fileIndex + 1,
			FileCount:      fileCount,
			ProcessedBytes: result.InputBytes,
			InputLines:     result.InputLines,
			TimelineRows:   result.TimelineRows,
			Diagnostics:    result.Diagnostics,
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
			Phase:          ProgressPhaseProcessing,
			CurrentFile:    logPath,
			FileIndex:      fileIndex + 1,
			FileCount:      fileCount,
			ProcessedBytes: result.InputBytes,
			InputLines:     result.InputLines,
			TimelineRows:   result.TimelineRows,
			Diagnostics:    result.Diagnostics,
		}, true)

		// Track source format
		if sourceFormat == "" {
			sourceFormat = format.String()
		} else if sourceFormat != format.String() {
			sourceFormat = "mixed"
		}
		sourceFiles = append(sourceFiles, filepath.Base(logPath))

		fr, err := processFile(
			cfg,
			logPath,
			format,
			writer,
			registry,
			objectTypeCounts,
			hostnameSet,
			&minTs,
			&maxTs,
			parseReporter,
			progress,
			Progress{
				Phase:          ProgressPhaseProcessing,
				CurrentFile:    logPath,
				FileIndex:      fileIndex + 1,
				FileCount:      fileCount,
				ProcessedBytes: result.InputBytes,
				InputLines:     result.InputLines,
				TimelineRows:   result.TimelineRows,
				Diagnostics:    result.Diagnostics,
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
		result.ExtractedLogTimes += fr.ExtractedLogTimes
		result.ParseErrors += fr.ParseErrors
		result.TimestampErrors += fr.TimestampErrors
		result.Diagnostics += fr.Diagnostics
		result.FileResults = append(result.FileResults, *fr)
		progress.report(Progress{
			Phase:          ProgressPhaseProcessing,
			CurrentFile:    logPath,
			FileIndex:      fileIndex + 1,
			FileCount:      fileCount,
			ProcessedBytes: result.InputBytes,
			InputLines:     result.InputLines,
			TimelineRows:   result.TimelineRows,
			Diagnostics:    result.Diagnostics,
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
		Phase:          ProgressPhaseFinalizing,
		FileCount:      fileCount,
		ProcessedBytes: result.InputBytes,
		InputLines:     result.InputLines,
		TimelineRows:   result.TimelineRows,
		Diagnostics:    result.Diagnostics,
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

	// Save metadata
	meta := &timeline.CaseMeta{
		CaseName:          cfg.CaseName,
		SourceFile:        strings.Join(sourceFiles, ", "),
		ImportTime:        time.Now().UTC(),
		ToolVersion:       version.Version,
		InputLines:        result.InputLines,
		InputBytes:        result.InputBytes,
		NormalizedLines:   result.NormalizedLines,
		FallbackLines:     result.FallbackLines,
		ParseErrors:       result.ParseErrors,
		TimestampErrors:   result.TimestampErrors,
		ImportDiagnostics: result.Diagnostics,
		ParseErrorReport:  result.ParseErrorReport,
		TimelineRows:      result.TimelineRows,
		UntimedRows:       result.UntimedRows,
		ExtractedLogTimes: result.ExtractedLogTimes,
		LogTimezone:       effectiveLogTimezone,
		ObjectTypeCounts:  objectTypeCounts,
		SourceFiles:       sourceFiles,
		SourceFormat:      sourceFormat,
		Hostnames:         hostnames,
		SkippedFiles:      result.SkippedFiles,
	}
	if !minTs.IsZero() {
		meta.MinTs = &minTs
	}
	if !maxTs.IsZero() {
		meta.MaxTs = &maxTs
	}

	progress.report(Progress{
		Phase:          ProgressPhasePersisting,
		FileCount:      fileCount,
		ProcessedBytes: result.InputBytes,
		InputLines:     result.InputLines,
		TimelineRows:   result.TimelineRows,
		Diagnostics:    result.Diagnostics,
	}, true)
	if err := meta.Save(cfg.CaseDir); err != nil {
		return nil, err
	}

	return result, nil
}

// processFile imports a single file
func processFile(
	cfg Config,
	logPath string,
	format LogFormat,
	writer eventWriter,
	registry *types.Registry,
	objectTypeCounts map[string]int64,
	hostnameSet map[string]struct{},
	minTs, maxTs *time.Time,
	parseReporter *parseErrorReporter,
	progress *progressReporter,
	progressBase Progress,
) (*FileResult, error) {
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
	var reader io.Reader = physicalReader
	if strings.HasSuffix(strings.ToLower(logPath), ".gz") {
		gzReader, err := gzip.NewReader(physicalReader)
		if err != nil {
			return nil, err
		}
		defer gzReader.Close()
		reader = gzReader
		log.Info().Msg("Reading gzipped log file")
	}

	// Statistics
	var inputLines, timelineRows, untimedRows, extractedLogTimes int64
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
			assignSourceEventIDs(cfg.CaseName, parsed.work, parsed.events)

			if parsed.diagnostic != nil && collectorErr == nil {
				eventID := ""
				if len(parsed.events) > 0 {
					eventID = parsed.events[0].EventID
				}
				record := ImportDiagnosticRecord{
					SourceFile: logPath,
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
						logPath,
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
						logPath,
						parsed.work.lineNum,
						err,
					)
					lineWritten = false
					continue
				}

				objectTypeCounts[evt.ObjectType]++
				if evt.Hostname != "" {
					hostnameSet[evt.Hostname] = struct{}{}
				}
				if timeline.IsUntimedEvent(evt) {
					untimedRows++
				} else {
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
	for {
		line, err := lineReader.ReadString('\n')
		if len(line) > 0 {
			lineNum++
			line = strings.TrimRight(line, "\r\n")
			inputLines++

			if lineNum%50000 == 0 {
				log.Info().Int64("lines", lineNum).Str("file", filepath.Base(logPath)).Msg("Progress")
			}

			lineChan <- lineWork{lineNum: lineNum, line: line, sourceFile: logPath}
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
		Path:              logPath,
		Format:            format,
		InputLines:        inputLines,
		InputBytes:        stat.Size(),
		NormalizedLines:   normalizedLines,
		FallbackLines:     fallbackLines,
		TimelineRows:      timelineRows,
		UntimedRows:       untimedRows,
		ExtractedLogTimes: extractedLogTimes,
		ParseErrors:       parseErrors,
		TimestampErrors:   timestampErrors,
		Diagnostics:       diagnostics,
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
	lineNum    int64
	line       string
	sourceFile string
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
		events, diagnostic, err = processThorLogLineDetailed(caseName, work.line)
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
	sourceName := logicalSourceName(work.sourceFile)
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
		ObjectType:    unparsedObjectType,
		Title:         "Unparsed input record",
		Entity:        fmt.Sprintf("%s:%d", sourceName, work.lineNum),
		RawObject:     work.line,
		RawReasons:    string(reasons),
		RawReferences: "",
		RawRecord:     work.line,
		Level:         "ImportWarning",
	}
}

func assignSourceEventIDs(caseName string, work lineWork, events []timeline.Event) {
	rawHash := sha256Hex(work.line)
	sourceName := logicalSourceName(work.sourceFile)
	for i := range events {
		sourceIdentity := fmt.Sprintf(
			"%s|source=%s|line=%d|event=%d|raw=%s",
			events[i].ObjectID,
			sourceName,
			work.lineNum,
			i,
			rawHash,
		)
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
	name := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(name), ".gz") {
		return name[:len(name)-len(".gz")]
	}
	return name
}

// processLine parses a single audit trail JSONL line and extracts timeline events
func processLine(caseName, line string, registry *types.Registry) ([]timeline.Event, error) {
	events, _, err := processAuditTrailLine(caseName, line, registry)
	return events, err
}

func processAuditTrailLine(caseName, line string, registry *types.Registry) ([]timeline.Event, *lineDiagnostic, error) {
	// Parse envelope
	var record timeline.AuditRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		return nil, nil, err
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

	if len(timestamps) == 0 {
		ts := timeline.UntimedTimestamp()
		return []timeline.Event{{
			EventID:       timeline.GenerateEventID(caseName, record.ID, objectType, timeline.UntimedTimeKind, ts),
			ObjectID:      record.ID,
			Ts:            ts,
			TsPrecision:   timeline.UntimedTsPrecision,
			TimeKind:      timeline.UntimedTimeKind,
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
