package importer

import (
	"fmt"
	"io"
	"runtime/debug"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// liveLineParser and fileLineParser parse each line of a live batch and of an
// imported file. They are parseLiveLine and importRun.parseLine; tests replace
// them to make the parse of a line panic.
var (
	liveLineParser = parseLiveLine
	fileLineParser = (*importRun).parseLine
)

// diagnosticInternalError marks a record whose parse panicked. The record
// is kept as an unparsed record; the panic value and its stack are logged.
const diagnosticInternalError = "internal_error"

const internalErrorDiagnosticMessage = "THOR Lens could not parse this record because of an internal error; the record is kept unparsed"

// linePanicLog limits the log entries of lines whose parse panicked to ten a
// minute: every line of a large file can panic alike, and each is in the
// import diagnostics anyway.
var linePanicLog = &zerolog.BurstSampler{Burst: 10, Period: time.Minute}

// parseLiveLineGuarded is parseLiveLine, except that a panic makes the line
// an unparsed record with an internal_error diagnostic, see recoveredLine.
func parseLiveLineGuarded(caseName string, line liveLine, registry *types.Registry) (parsed parsedLine) {
	defer func() {
		if recovered := recover(); recovered != nil {
			parsed = recoveredLine(caseName, line.work, recovered)
		}
	}()
	return liveLineParser(caseName, line, registry)
}

// parseLineGuarded is importRun.parseLine, except that a panic makes the line
// an unparsed record with an internal_error diagnostic, see recoveredLine.
func (run *importRun) parseLineGuarded(file inputFile, work lineWork) (parsed parsedLine) {
	defer func() {
		if recovered := recover(); recovered != nil {
			parsed = recoveredLine(run.cfg.CaseName, work, recovered)
		}
	}()
	return fileLineParser(run, file, work)
}

// recoveredLine is the parse of a line whose parse panicked: an unparsed
// record, as for a line that is not JSON, with an internal_error diagnostic
// that does not hold the panic value. It depends on the line alone, so a
// batch that parses the line again, after a restart or in a rebuild, holds
// the same event. A file import counts the line as no scan evidence, and its
// diagnostic, like any other, lowers the health of the scan evidence.
func recoveredLine(caseName string, work lineWork, recovered any) parsedLine {
	logger := log.Logger.Sample(linePanicLog)
	logger.Error().Str("source", sourceProvenanceForWork(work)).Int64("line", work.lineNum).
		Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
		Msg("Parsing a record panicked; it is kept as an unparsed record with an internal_error diagnostic")
	diagnostic := &lineDiagnostic{kind: diagnosticInternalError, message: internalErrorDiagnosticMessage}
	events := []timeline.Event{fallbackEvent(caseName, work, diagnostic)}
	storage.NormalizeEventTimestamps(&events[0])
	assignSourceEventIDs(caseName, work, events)
	return parsedLine{work: work, events: events, diagnostic: diagnostic, fallback: true}
}

// collectGuarded is collect, except that a panic fails the collector as a
// failed write does: the import fails with an error that names the line, and
// the reader stops. The panic value and its stack are logged.
func (c *fileCollector) collectGuarded(parsed parsedLine) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Error().Str("source", c.sourceLabel).Int64("line", parsed.work.lineNum).
				Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
				Msg("Importing a record panicked; the import fails")
			if c.err == nil {
				c.err = fmt.Errorf("import %s line %d: internal error (details in the log)", c.sourceLabel, parsed.work.lineNum)
			}
			c.run.collectorFailed.Store(true)
		}
	}()
	c.collect(parsed)
}

// readLinesGuarded is readLines, except that a panic while the file is read
// or decompressed is logged with its stack and returned as the read error.
// importFile then stops its parse workers and collector as after any read
// error, and the import fails.
func (run *importRun) readLinesGuarded(file inputFile, reader io.Reader, lineChan chan<- lineWork) (inputLines, blankLines int64, readErr error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Error().Str("source", file.label()).Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
				Msg("Reading an import file panicked; the import fails")
			readErr = fmt.Errorf("read %s: internal error (details in the log)", file.label())
		}
	}()
	return run.readLines(file, reader, lineChan)
}
