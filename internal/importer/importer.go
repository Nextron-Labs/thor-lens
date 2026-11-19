package importer

import (
	"context"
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
	"sync/atomic"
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

	// Context, when set, cancels the import: Run stops reading, removes its
	// staging and returns an error that wraps the context's cause. Publishing
	// the case is the last point at which it is checked; a nil Context is
	// never cancelled.
	Context context.Context
}

// Result holds import statistics. Its JSON encoding is written by MarshalJSON
// (see counters.go), which keeps the key order stable.
type Result struct {
	Counters
	SourceObjectTypeCounts map[string]int64
	TimeBasisCounts        map[string]int64
	RecordKindCounts       map[string]int64
	ParseErrorReport       string
	SkippedFiles           []string
	FileResults            []FileResult
}

// FileResult holds per-file import statistics
type FileResult struct {
	Path   string
	Format LogFormat
	Counters
	ParseErrorReport string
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

type eventWriter interface {
	Write(timeline.Event) error
	Flush() error
	Close() error
}

// eventWriterAborter is an eventWriter that can drop what it has buffered
// instead of writing it out (storage.ParquetWriter).
type eventWriterAborter interface {
	Abort()
}

type eventWriterFactory func(string) (eventWriter, error)

// runIntoCase executes an import into a private staging case directory and
// reports its progress to progress.
func runIntoCase(cfg Config, writerFactory eventWriterFactory, progress *progressReporter) (*Result, error) {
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
		if writerClosed {
			return
		}
		// The import failed or was cancelled and its staging is removed, so
		// the buffered events are dropped rather than written out first.
		if aborter, ok := writer.(eventWriterAborter); ok {
			aborter.Abort()
			return
		}
		_ = writer.Close()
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
	var scanEvidence *fileScanEvidenceTracker
	if cfg.Ingestion == nil {
		scanEvidence = &fileScanEvidenceTracker{}
	}
	parseReporter := newParseErrorReporter(filepath.Join(cfg.CaseDir, importDiagnosticReportName))
	reporterClosed := false
	defer func() {
		if !reporterClosed {
			_ = parseReporter.Close()
		}
	}()
	run := &importRun{
		cfg:              cfg,
		writer:           writer,
		registry:         registry,
		parseReporter:    parseReporter,
		scanEvidence:     scanEvidence,
		progress:         progress,
		sources:          describeInputSources(cfg.LogPaths),
		sampleScanIDs:    cfg.Ingestion.SampleScanIDSources(),
		logTimezone:      effectiveLogTimezone,
		totals:           result,
		importAggregates: newImportAggregates(),
	}

	if err := run.importFiles(); err != nil {
		return nil, err
	}
	if err := checkImportedRecords(result); err != nil {
		return nil, err
	}

	if result.Diagnostics > 0 {
		result.ParseErrorReport = importDiagnosticReportName
	}
	if err := importCancelled(cfg.Context); err != nil {
		return nil, err
	}
	progress.report(result.progress(ProgressPhaseFinalizing, fileCount), true)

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

	result.SourceObjectTypeCounts = run.sourceObjectTypeCounts
	result.TimeBasisCounts = run.timeBasisCounts
	result.RecordKindCounts = run.recordKindCounts
	meta := run.caseMeta(time.Now().UTC())

	progress.report(result.progress(ProgressPhasePersisting, fileCount), true)
	if err := meta.Save(cfg.CaseDir); err != nil {
		return nil, err
	}

	return result, nil
}

// importFiles detects the format of every input file and imports the files in
// the order of Config.LogPaths, adding each file's result to the run's totals.
func (run *importRun) importFiles() error {
	result := run.totals
	fileCount := len(run.cfg.LogPaths)
	for fileIndex, logPath := range run.cfg.LogPaths {
		if err := importCancelled(run.cfg.Context); err != nil {
			return err
		}
		run.progress.report(result.fileProgress(ProgressPhaseDetecting, fileCount, fileIndex, logPath), true)
		log.Info().Str("file", logPath).Msg("Detecting format")

		format, err := DetectFormat(logPath)
		if err != nil {
			return fmt.Errorf("detect format for %s: %w", logPath, err)
		}
		if format == FormatUnknown {
			log.Warn().Str("file", logPath).Msg("Unknown format; preserving every line as an unparsed record")
		}

		log.Info().Str("file", logPath).Str("format", format.String()).Msg("Importing file")
		run.progress.report(result.fileProgress(ProgressPhaseProcessing, fileCount, fileIndex, logPath), true)

		// Track source format
		if run.sourceFormat == "" {
			run.sourceFormat = format.String()
		} else if run.sourceFormat != format.String() {
			run.sourceFormat = "mixed"
		}
		run.sourceFiles = append(run.sourceFiles, run.sources[fileIndex].provenance)

		fr, err := run.importFile(inputFile{
			index:  fileIndex,
			path:   logPath,
			source: run.sources[fileIndex],
			format: format,
		})
		if err != nil {
			return err
		}

		result.Counters.Add(fr.Counters)
		result.FileResults = append(result.FileResults, *fr)
		run.progress.report(result.fileProgress(ProgressPhaseProcessing, fileCount, fileIndex, logPath), true)
	}
	return nil
}

// checkImportedRecords fails an import that read no record, one whose lines
// do not add up, and one that read no THOR record.
func checkImportedRecords(result *Result) error {
	if len(result.FileResults) == 0 || result.InputLines == result.BlankLines {
		return fmt.Errorf("no input records found")
	}
	if result.InputLines != result.NormalizedLines+result.FallbackLines+result.BlankLines {
		return fmt.Errorf(
			"input accounting mismatch: input=%d normalized=%d fallback=%d blank=%d",
			result.InputLines,
			result.NormalizedLines,
			result.FallbackLines,
			result.BlankLines,
		)
	}
	if result.NormalizedLines == 0 {
		return noTHORRecordsError(result.FileResults)
	}
	return nil
}

// caseMeta returns the metadata of the case that the run imported at
// importTime.
func (run *importRun) caseMeta(importTime time.Time) *timeline.CaseMeta {
	result := run.totals

	// Collect hostnames
	var hostnames []string
	for h := range run.hostnameSet {
		if h != "" {
			hostnames = append(hostnames, h)
		}
	}
	sort.Strings(hostnames)

	// Finite standard-v3 files still need explicit scan completion evidence
	// for population denominators; EOF alone is never treated as proof that
	// THOR completed the scan.
	ingestionMeta := timeline.CloneIngestionMeta(run.cfg.Ingestion)
	if ingestionMeta == nil {
		ingestionMeta = run.scanEvidence.Build(result, importTime)
	}
	meta := &timeline.CaseMeta{
		CaseName:               run.cfg.CaseName,
		SourceFile:             strings.Join(run.sourceFiles, ", "),
		ImportTime:             importTime,
		ToolVersion:            version.Version,
		ParseErrorReport:       result.ParseErrorReport,
		LogTimezone:            run.logTimezone,
		LogTimezoneResolved:    resolvedLogTimezone(run.logTimezone),
		ObjectTypeCounts:       run.objectTypeCounts,
		SourceObjectTypeCounts: run.sourceObjectTypeCounts,
		TimeBasisCounts:        run.timeBasisCounts,
		RecordKindCounts:       run.recordKindCounts,
		SourceFiles:            run.sourceFiles,
		SourceFormat:           run.sourceFormat,
		Hostnames:              hostnames,
		SkippedFiles:           result.SkippedFiles,
		Ingestion:              ingestionMeta,

		LegacyEnvelopeTimesMoved:     run.legacyEnvelope.moved,
		LegacyEnvelopeTimesUnchecked: run.legacyEnvelope.unchecked,
	}
	result.fillMeta(meta)
	if !run.minTs.IsZero() {
		meta.MinTs = &run.minTs
	}
	if !run.maxTs.IsZero() {
		meta.MaxTs = &run.maxTs
	}
	return meta
}

// noTHORRecordsError is the error of an import in which no line is a THOR
// record. Its case would hold unparsed rows alone, which means the wrong
// input was chosen, so the import fails and names the files it read.
func noTHORRecordsError(files []FileResult) error {
	described := make([]string, 0, len(files))
	for _, file := range files {
		lines := file.InputLines - file.BlankLines
		if lines == 0 {
			continue
		}
		unit := "lines"
		if lines == 1 {
			unit = "line"
		}
		described = append(described, fmt.Sprintf("%s (%d %s, format %s)", file.Path, lines, unit, file.Format))
	}
	return fmt.Errorf("no THOR records found: no line of %s is a THOR audit trail or JSON log record",
		strings.Join(described, ", "))
}

// inputFile is one input of an import: its position in Config.LogPaths, its
// path, how its records are named and the format detected for it.
type inputFile struct {
	index  int
	path   string
	source sourceDescriptor
	format LogFormat
}

// importRun is the state shared by the input files of one import: the
// configuration and collaborators every file is imported with, the counters
// of the files imported so far, and the aggregates every file adds to.
type importRun struct {
	cfg           Config
	writer        eventWriter
	registry      *types.Registry
	parseReporter *parseErrorReporter
	scanEvidence  *fileScanEvidenceTracker
	progress      *progressReporter
	// sources names the records of each input file, by its index.
	sources []sourceDescriptor
	// sampleScanIDs holds, by file name, the scan ID of each receiver source
	// whose records carry it with a sample counter (see foldSampleScanIDs).
	sampleScanIDs map[string]string
	// logTimezone is the effective Config.LogTimezone.
	logTimezone string
	// legacyEnvelope adds up the files with a moved legacy envelope time.
	legacyEnvelope legacyEnvelopeTimes

	// sourceFiles and sourceFormat describe the files imported so far, in
	// the case metadata's terms.
	sourceFiles  []string
	sourceFormat string

	// totals accumulates the per-file results; importFile only reads it, to
	// start its progress snapshots from the counters of the files before it.
	totals *Result

	importAggregates

	// collectorFailed is set by the fileCollector of importFile when it
	// fails, which fails the import; stopReading reads it.
	collectorFailed atomic.Bool
}

// errCollectorFailed stops readLines once the collector of its file has
// failed. importFile returns the collector's own error instead.
var errCollectorFailed = errors.New("event collector failed")

// stopReading returns why readLines has to stop before the end of its input,
// or nil to go on: the collector has failed, so every further line would be
// read and parsed for nothing, or the import was cancelled.
func (run *importRun) stopReading() error {
	if run.collectorFailed.Load() {
		return errCollectorFailed
	}
	return importCancelled(run.cfg.Context)
}

// importCancelled returns an error once ctx is done, and nil for a nil ctx.
func importCancelled(ctx context.Context) error {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	return fmt.Errorf("import cancelled: %w", context.Cause(ctx))
}

// importFile imports a single file into the run's writer and aggregates and
// returns its per-file result.
func (run *importRun) importFile(file inputFile) (*FileResult, error) {
	sourceLabel := file.label()
	logFile, err := os.Open(file.path)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()

	stat, err := logFile.Stat()
	if err != nil {
		return nil, err
	}

	physicalReader := &countingReader{reader: logFile}
	reader, closeReader, err := decompressedLogReader(file.path, physicalReader)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", sourceLabel, err)
	}
	defer closeReader()

	// Worker pool
	lineChan := make(chan lineWork, run.cfg.Workers*100)
	resultChan := make(chan parsedLine, run.cfg.Workers*100)
	var wg sync.WaitGroup

	// Start workers
	for i := 0; i < run.cfg.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for work := range lineChan {
				resultChan <- run.parseLineGuarded(file, work)
			}
		}()
	}

	// Collector goroutine. The collector belongs to it and is read elsewhere
	// only after it has finished.
	collector := &fileCollector{
		run:            run,
		file:           file,
		sourceLabel:    sourceLabel,
		physicalReader: physicalReader,
		baseCounters:   run.totals.Counters,
	}
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		for parsed := range resultChan {
			collector.collectGuarded(parsed)
		}
	}()

	inputLines, blankLines, readErr := run.readLinesGuarded(file, reader, lineChan)

	close(lineChan)
	wg.Wait()
	close(resultChan)
	<-collectorDone

	// The collector's error first: the reader stops with errCollectorFailed
	// when the collector has failed.
	if collector.err != nil {
		return nil, collector.err
	}
	if readErr != nil {
		return nil, readErr
	}

	counts := collector.counts
	counts.InputLines = inputLines
	counts.BlankLines = blankLines
	counts.InputBytes = stat.Size()
	fr := &FileResult{
		Path:     file.path,
		Format:   file.format,
		Counters: counts,
	}
	if counts.Diagnostics > 0 {
		fr.ParseErrorReport = importDiagnosticReportName
	}

	log.Info().
		Str("file", filepath.Base(file.path)).
		Str("format", file.format.String()).
		Int64("lines", inputLines).
		Int64("blank_lines", blankLines).
		Int64("normalized", counts.NormalizedLines).
		Int64("fallback", counts.FallbackLines).
		Int64("events", counts.TimelineRows).
		Int64("untimed", counts.UntimedRows).
		Int64("extracted_log_times", counts.ExtractedLogTimes).
		Int64("diagnostics", counts.Diagnostics).
		Msg("File imported")

	// A file without a moved time reports nothing: an envelope time no field
	// confirms is then one of a UTC host or of a THOR that writes UTC.
	if envelope := collector.legacyEnvelope; envelope.moved > 0 {
		run.legacyEnvelope.moved += envelope.moved
		run.legacyEnvelope.unchecked += envelope.unchecked
		log.Warn().
			Str("file", filepath.Base(file.path)).
			Int64("moved", envelope.moved).
			Int64("unchecked", envelope.unchecked).
			Msg("Legacy audit envelope times hold local time marked as UTC: moved them to the instant their object states; unchecked times keep their value")
	}

	return fr, nil
}

// label names the file in errors and diagnostics: by its provenance, or by
// its base name when it has none.
func (file inputFile) label() string {
	if file.source.provenance == "" {
		return filepath.Base(file.path)
	}
	return file.source.provenance
}

// readLines reads the lines of file from reader and sends each line that is
// not blank, numbered as in the file, to lineChan. It returns how many lines
// it read and how many of them were blank, and stops early, with an error,
// when a read fails, the collector has failed or the import is cancelled.
func (run *importRun) readLines(file inputFile, reader io.Reader, lineChan chan<- lineWork) (inputLines, blankLines int64, readErr error) {
	// Read file line by line without Scanner's token-size ceiling. THOR JSONL
	// records can contain large raw objects, and overlong lines must be counted
	// and reported rather than failing invisibly. A line over the line limit is
	// not loaded: it reaches the workers as its preview and hash and becomes an
	// unparsed row.
	lineReader := newImportLineReader(reader, maxImportLineBytes)
	var lineNum int64
	var auditIdentity auditSourceIdentity
	for {
		if readErr = run.stopReading(); readErr != nil {
			break
		}
		line, oversize, read, err := lineReader.next()
		if read {
			lineNum++
			inputLines++
			if lineNum%50000 == 0 {
				log.Info().Int64("lines", lineNum).Str("file", filepath.Base(file.path)).Msg("Progress")
			}

			// A blank line is not a record. It still counts in the line
			// numbering, so every record keeps the source line it has in the file.
			if oversize == nil && strings.TrimSpace(line) == "" {
				blankLines++
			} else {
				if file.format == FormatAuditTrail && oversize == nil {
					auditIdentity.Observe(line)
				}
				lineChan <- lineWork{
					lineNum: lineNum, position: inputLines - blankLines - 1,
					line: line, oversize: oversize, sourceFile: file.path,
					sourceIdentity: file.source.identity, sourceProvenance: file.source.provenance,
					auditIdentity: auditIdentity,
					sampleScanID:  run.sampleScanIDs[filepath.Base(file.path)],
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			// The error cut line lineNum short if part of it was read, else
			// it came before the line after it.
			failedLine := lineNum
			if !read {
				failedLine++
			}
			readErr = fmt.Errorf("read %s line %d: %w", file.label(), failedLine, err)
			break
		}
	}
	return inputLines, blankLines, readErr
}

// fileCollector writes the parsed lines of one input file to the run's
// writer, in the order the parse workers finish them, records their
// diagnostics and counts them. It runs on one goroutine.
type fileCollector struct {
	run            *importRun
	file           inputFile
	sourceLabel    string
	physicalReader *countingReader
	// baseCounters are the counters of the files imported before this one,
	// which progress snapshots start from.
	baseCounters Counters

	counts         Counters
	legacyEnvelope legacyEnvelopeTimes
	processedLines int64
	// err is why the collector failed. It then only counts the lines it
	// receives as processed, and the import fails.
	err error
}

// collect writes, records and counts one parsed line.
func (c *fileCollector) collect(parsed parsedLine) {
	c.processedLines++

	if parsed.diagnostic != nil && c.err == nil {
		eventID := ""
		if len(parsed.events) > 0 {
			eventID = parsed.events[0].EventID
		}
		record := ImportDiagnosticRecord{
			SourceFile: c.sourceLabel,
			Format:     c.file.format.String(),
			Line:       parsed.work.lineNum,
			Kind:       parsed.diagnostic.kind,
			Error:      parsed.diagnostic.message,
			Preserved:  true,
			Fallback:   parsed.fallback,
			EventID:    eventID,
			RawSHA256:  parsed.work.rawSHA256(),
			RawLine:    parsed.work.line,
		}
		if err := c.run.parseReporter.Record(record); err != nil {
			c.err = fmt.Errorf(
				"record import diagnostic for %s line %d: %w",
				c.sourceLabel,
				parsed.work.lineNum,
				err,
			)
			c.run.collectorFailed.Store(true)
		}
	}

	if c.err != nil {
		return
	}
	for _, evt := range parsed.events {
		if err := c.run.writer.Write(evt); err != nil {
			c.err = fmt.Errorf(
				"write event for %s line %d: %w",
				c.sourceLabel,
				parsed.work.lineNum,
				err,
			)
			c.run.collectorFailed.Store(true)
			return
		}
	}

	// The line is counted once all its events are written. A line the
	// collector failed on is not counted at all: the import fails.
	c.run.scanEvidence.Record(c.file.index, parsed.work.position, parsed.scanEnvelope)
	c.counts.addRecord(parsed)
	c.legacyEnvelope.moved += parsed.legacyEnvelope.moved
	c.legacyEnvelope.unchecked += parsed.legacyEnvelope.unchecked
	c.run.importAggregates.addRecord(parsed)
	if parsed.diagnostic != nil {
		c.run.scanEvidence.RecordDiagnostic(parsed.diagnostic.kind)
	}

	if c.processedLines%1000 == 0 {
		// Cumulative snapshot: the inputs imported before this file plus
		// what this file has produced so far.
		fileSoFar := c.counts
		fileSoFar.InputLines = c.processedLines
		fileSoFar.InputBytes = c.physicalReader.Count()
		snapshot := c.baseCounters
		snapshot.Add(fileSoFar)
		c.run.progress.report(snapshot.fileProgress(ProgressPhaseProcessing, len(c.run.cfg.LogPaths), c.file.index, c.file.path), false)
	}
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

func (r *parseErrorReporter) Record(record ImportDiagnosticRecord) error {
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

// rawSHA256 is the hex SHA-256 of the whole input line, which the preview of
// an oversize line does not hold.
func (work lineWork) rawSHA256() string {
	if work.oversize != nil {
		return work.oversize.sha256
	}
	return sha256Hex(work.line)
}

type lineWork struct {
	lineNum int64
	// position numbers the lines of the file that readLines sends to the
	// parse workers, from 0, so that the collector can tell their order.
	position         int64
	line             string // the input line, or the preview of an oversize line
	oversize         *oversizeLine
	sourceFile       string
	sourceIdentity   string
	sourceProvenance string
	auditIdentity    auditSourceIdentity
	// sampleScanID is the scan ID of a receiver source whose records carry it
	// with a sample counter appended; see foldSampleScanIDs.
	sampleScanID string
}

const (
	diagnosticMalformedJSON     = "malformed_json"
	diagnosticUnsupportedSchema = "unsupported_schema"
	diagnosticNoEvents          = "no_events"
	diagnosticInvalidTimestamp  = "invalid_timestamp"
	diagnosticMissingField      = "missing_field"
	diagnosticOversizeLine      = "oversize_line"

	// diagnosticAmbiguousLocalTime marks a zone-less log time that a UTC
	// offset change in the log timezone skips or repeats. The record is
	// imported; the message names the instant that was used.
	diagnosticAmbiguousLocalTime = "ambiguous_local_time"
)

var errUnsupportedRecordSchema = errors.New("unsupported record schema")

type lineDiagnostic struct {
	kind    string
	message string
}

// ambiguousLocalTimeDiagnostic reports a timestamp that was read from a
// zone-less log time the log timezone skips or repeats, and nil for any other.
// A record carries one diagnostic, so callers use it only when there is none.
func ambiguousLocalTimeDiagnostic(candidate timeline.TimestampCandidate) *lineDiagnostic {
	if candidate.AmbiguousLocalTime == "" {
		return nil
	}
	return &lineDiagnostic{kind: diagnosticAmbiguousLocalTime, message: candidate.AmbiguousLocalTime}
}

// observedAtOutsideStorageDiagnostic reports an observation time, read from
// field, that storage normalization drops from observed_at because the
// timestamp columns cannot hold it, like an unreadable one. It returns nil for
// a storable time and for THOR's unset times, which are no observation.
func observedAtOutsideStorageDiagnostic(field, value string, observed time.Time) *lineDiagnostic {
	if storage.TimestampInStorageRange(observed) || isStandardV3SentinelTimestamp(observed) {
		return nil
	}
	return &lineDiagnostic{
		kind: diagnosticInvalidTimestamp,
		message: fmt.Sprintf(
			"observation timestamp %s %q is outside the storable range 1677-09-22 to 2262-04-11 UTC; record preserved without observed_at",
			field, value,
		),
	}
}

type parsedLine struct {
	work       lineWork
	events     []timeline.Event
	diagnostic *lineDiagnostic
	fallback   bool
	// legacyEnvelope counts the envelope times of a legacy audit record.
	legacyEnvelope legacyEnvelopeTimes

	// Set by importRun.parseLine, for the collector of importFile.
	detectionBearing bool
	scanEnvelope     *fileScanEnvelope
}

// parseLine does the work on a line that depends on nothing but the line, so
// that the parse workers of importFile do it in parallel and the collector,
// which receives the lines in no fixed order, only writes and counts them. It
// parses the line, normalizes the times of its events and gives them their
// IDs, tells whether an assessment of it has detection reasons, and decodes
// its scan evidence.
func (run *importRun) parseLine(file inputFile, work lineWork) parsedLine {
	parsed := parseInputLine(run.cfg.CaseName, file.format, work, run.registry)
	for i := range parsed.events {
		storage.NormalizeEventTimestamps(&parsed.events[i])
	}
	assignSourceEventIDs(run.cfg.CaseName, work, parsed.events)
	parsed.detectionBearing = detectionBearing(parsed.events)
	if work.oversize == nil {
		parsed.scanEnvelope = run.scanEvidence.Envelope(file.format, work.line)
	}
	return parsed
}

// detectionBearing reports whether an assessment among events, the events of
// one record, has detection reasons. The events of a record share their
// reasons, which are then decoded once.
func detectionBearing(events []timeline.Event) bool {
	checked := false
	var checkedReasons string
	for _, evt := range events {
		if !strings.EqualFold(evt.RecordKind, "assessment") || (checked && evt.RawReasons == checkedReasons) {
			continue
		}
		if hasNonEmptyReasons(evt.RawReasons) {
			return true
		}
		checked, checkedReasons = true, evt.RawReasons
	}
	return false
}

func parseInputLine(caseName string, format LogFormat, work lineWork, registry *types.Registry) parsedLine {
	if work.oversize != nil {
		diagnostic := work.oversize.diagnostic()
		return parsedLine{
			work:       work,
			events:     []timeline.Event{fallbackEvent(caseName, work, diagnostic)},
			diagnostic: diagnostic,
			fallback:   true,
		}
	}

	var (
		events     []timeline.Event
		diagnostic *lineDiagnostic
		envelope   legacyEnvelopeTimes
		err        error
	)

	switch format {
	case FormatAuditTrail:
		events, diagnostic, err = processAuditTrailLine(caseName, work.line, registry, &envelope)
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

	events, diagnostic = limitRecordRows(events, diagnostic)
	for index := range events {
		if events[index].Hostname == "" {
			events[index].Hostname = work.auditIdentity.Hostname
		}
		if events[index].ScanID == "" {
			events[index].ScanID = work.auditIdentity.ScanID
		}
	}
	foldSampleScanIDs(events, work.sampleScanID)
	return parsedLine{work: work, events: events, diagnostic: diagnostic, legacyEnvelope: envelope}
}

// foldSampleScanIDs gives the events of a Thunderstorm sample the scan ID of
// their collection. A THOR 11 Thunderstorm service logs each sample under its
// own scan ID with a counter appended; the receiver keeps the samples of a
// host as one collection under the service's scan ID, collectionScanID, and
// the events carry it, so that they are the events of that collection and not
// each of a scan of its own. The raw record keeps the scan ID it was sent
// with. An empty collectionScanID folds nothing.
func foldSampleScanIDs(events []timeline.Event, collectionScanID string) {
	if collectionScanID == "" {
		return
	}
	for index := range events {
		if base, _, ok := timeline.SplitSampleScanID(strings.TrimSpace(events[index].ScanID)); ok && base == collectionScanID {
			events[index].ScanID = base
		}
	}
}

func classifyDiagnostic(err error) string {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxErr), errors.As(err, &typeErr):
		return diagnosticMalformedJSON
	default:
		return diagnosticUnsupportedSchema
	}
}

func fallbackEvent(caseName string, work lineWork, diagnostic *lineDiagnostic) timeline.Event {
	rawHash := work.rawSHA256()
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
	rawHash := work.rawSHA256()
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

// describeInputSources names the inputs of an import for event IDs (identity)
// and for source_file (provenance). An input whose logical name (its base name
// without a compression suffix) no other input has keeps its base name, as a
// single input does: the identity is the logical name, so a plain and a
// compressed copy get the same event IDs, and the provenance is the base name.
//
// Inputs that share a logical name are named by the shortest suffix of their
// cleaned absolute paths, in forward slashes, that no other of these inputs
// has (see distinguishingSuffixes), so that how a path was typed and the
// working directory do not change any event ID and no absolute path is
// stored. Inputs with the same path, which no suffix tells apart, get
// #input-2, #input-3, ... from their second occurrence on. This keeps
// SourceFile+SourceLine reversible and collision-free.
func describeInputSources(paths []string) []sourceDescriptor {
	logicalCounts := make(map[string]int, len(paths))
	for _, path := range paths {
		logicalCounts[logicalSourceName(path)]++
	}
	descriptors := make([]sourceDescriptor, len(paths))
	taken := make(map[string]bool, len(paths))
	var shared []int
	for index, path := range paths {
		logical := logicalSourceName(path)
		if logicalCounts[logical] > 1 {
			shared = append(shared, index)
			continue
		}
		descriptors[index] = sourceDescriptor{
			identity: logical, provenance: filepath.Base(path),
		}
		taken[logical] = true
	}
	sharedPaths := make([]string, len(shared))
	for position, index := range shared {
		sharedPaths[position] = paths[index]
	}
	for position, suffix := range distinguishingSuffixes(sharedPaths) {
		identity, provenance := suffix.identity, suffix.provenance
		for occurrence := 2; taken[identity]; occurrence++ {
			identity = fmt.Sprintf("%s#input-%d", suffix.identity, occurrence)
			provenance = fmt.Sprintf("%s#input-%d", suffix.provenance, occurrence)
		}
		taken[identity] = true
		descriptors[shared[position]] = sourceDescriptor{identity: identity, provenance: provenance}
	}
	return descriptors
}

// distinguishingSuffixes returns, for each path, the shortest run of its last
// components that no other of the paths ends with, from the cleaned absolute
// path without its volume, joined by forward slashes. The identity has the
// logical name of the file as its last component and the provenance its base
// name. Paths with the same components, which no suffix tells apart, get the
// shortest suffix that tells them apart from the other paths, as one path does.
// A path whose every suffix another path ends with as well (a/x.jsonl next to
// z/a/x.jsonl) gets all of its components.
func distinguishingSuffixes(paths []string) []sourceDescriptor {
	components := make([][]string, len(paths))
	keys := make(map[string]bool, len(paths))
	suffixCounts := make(map[string]int)
	for index, path := range paths {
		components[index] = sourcePathComponents(path)
		key := strings.Join(components[index], "/")
		if keys[key] {
			continue
		}
		keys[key] = true
		// Suffixes with different numbers of components never share a
		// string, so one map counts them all.
		for depth := 1; depth <= len(components[index]); depth++ {
			suffixCounts[joinLastComponents(components[index], depth)]++
		}
	}
	suffixes := make([]sourceDescriptor, len(paths))
	for index, path := range paths {
		parts := components[index]
		depth := 1
		for depth < len(parts) && suffixCounts[joinLastComponents(parts, depth)] > 1 {
			depth++
		}
		identity := joinLastComponents(parts, depth)
		provenance := strings.TrimSuffix(identity, logicalSourceName(path)) + filepath.Base(path)
		suffixes[index] = sourceDescriptor{identity: identity, provenance: provenance}
	}
	return suffixes
}

// sourcePathComponents returns the folders and the logical file name of path,
// from its cleaned absolute path without the volume. A path that cannot be
// made absolute is used as it was cleaned.
func sourcePathComponents(path string) []string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = filepath.Clean(path)
	}
	absolute = absolute[len(filepath.VolumeName(absolute)):]
	var components []string
	for _, component := range strings.Split(filepath.ToSlash(filepath.Dir(absolute)), "/") {
		if component != "" && component != "." {
			components = append(components, component)
		}
	}
	return append(components, logicalSourceName(path))
}

// joinLastComponents joins the last depth components with forward slashes.
func joinLastComponents(components []string, depth int) string {
	return strings.Join(components[len(components)-depth:], "/")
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

// processAuditTrailLine returns the events of an audit trail record. It counts
// the envelope times of a legacy record in envelope.
func processAuditTrailLine(caseName, line string, registry *types.Registry, envelope *legacyEnvelopeTimes) ([]timeline.Event, *lineDiagnostic, error) {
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

	// Get object type for routing. The type and the handler calls below share
	// one decode of the object.
	object := types.NewObject(record.Object)
	objectType, err := readObjectType(object)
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
			if diagnostic == nil {
				diagnostic = observedAtOutsideStorageDiagnostic("OBSERVED", observed, parsed)
			}
		}
		delete(record.Timestamps, "OBSERVED")
	}

	// Extract timestamps from the timestamps map. Source-specific log grammars
	// also receive origin references so lookalike lines from unrelated files are
	// not assigned incorrect occurrence times.
	var timestamps []timeline.TimestampCandidate
	if referenceAware, ok := handler.(types.ReferenceAwareTypeHandler); ok {
		timestamps = referenceAware.ExtractTimestampsWithReferences(object, record.Timestamps, record.References)
	} else {
		timestamps = handler.ExtractTimestamps(object, record.Timestamps)
	}
	if len(timestamps) == 0 {
		if record.Type == auditRecordType {
			timestamps = auditV3SchemaTimestamps(objectType, record, object, handler)
		} else {
			timestamps = types.ExtractObjectTimestamps(object)
		}
	}
	if record.Type != auditRecordType {
		*envelope = correctLegacyEnvelopeTimes(objectType, object, timestamps)
	}
	// Explicit v3 audit records share the standard log's unknown-date
	// sentinels. Keep them in raw_record without placing them on the
	// timeline. Legacy audit records retain their original event identities,
	// except for the times corrected above and THOR's unset times, which are
	// never a real time.
	usable := timestamps[:0]
	for _, candidate := range timestamps {
		if isThorUnsetTime(candidate.Value) ||
			(record.Type == auditRecordType && isStandardV3SentinelTimestamp(candidate.Value)) {
			continue
		}
		usable = append(usable, candidate)
	}
	timestamps = usable
	sortTimestampCandidates(timestamps)
	for _, candidate := range timestamps {
		if diagnostic == nil {
			diagnostic = ambiguousLocalTimeDiagnostic(candidate)
		}
	}

	// Extract title and entity
	title := handler.ExtractTitle(object)
	var entity string
	if reasonAware, ok := handler.(types.ReasonAwareTypeHandler); ok {
		entity = reasonAware.ExtractEntityWithReasons(object, record.Reasons)
	} else {
		entity = handler.ExtractEntity(object)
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
	if trimmed := strings.TrimSpace(raw); trimmed == "" || trimmed == "null" {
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
// It is a derived value: it matches THOR's own score for complete positive
// reason lists, but zero and negative reason scores (false-positive filters)
// are left out because THOR's rule for combining them is not documented.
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
