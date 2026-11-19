package importer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

type plannedLiveRange struct {
	source LiveSource
	range_ liveSourceRange
	// sampleScanID is the scan ID the events of the source's Thunderstorm
	// samples get; see foldSampleScanIDs.
	sampleScanID string
}

func (l *LiveCase) planRanges(checkpoint LiveCheckpoint) ([]plannedLiveRange, bool, error) {
	sampleScanIDs := checkpoint.Ingestion.SampleScanIDSources()
	if checkpoint.SessionID != l.cfg.SessionID || checkpoint.Ingestion == nil ||
		(checkpoint.Ingestion.SessionID != "" && checkpoint.Ingestion.SessionID != l.cfg.SessionID) {
		return nil, false, ErrLiveCaseConflict
	}
	sources := append([]LiveSource(nil), checkpoint.Sources...)
	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })
	byName := make(map[string]LiveSource, len(sources))
	for _, source := range sources {
		if err := validateLiveSource(source); err != nil {
			return nil, false, err
		}
		if _, duplicate := byName[source.Name]; duplicate {
			return nil, false, fmt.Errorf("%w: duplicate source name", ErrLiveSourceChanged)
		}
		byName[source.Name] = source
	}
	for name := range l.state.Sources {
		if _, exists := byName[name]; !exists {
			return nil, false, fmt.Errorf("%w: projected source disappeared", ErrLiveSourceChanged)
		}
	}

	remaining := l.cfg.MaxBatchBytes
	planned := make([]plannedLiveRange, 0, len(sources))
	for _, source := range sources {
		cursor := l.state.Sources[source.Name]
		if cursor.Name == "" {
			cursor = liveSourceState{Name: source.Name, Fallback: source.Fallback}
		}
		if cursor.Fallback != source.Fallback || source.CommittedBytes < cursor.Bytes ||
			source.CommittedRecords < cursor.ReceiverRecords {
			return nil, false, fmt.Errorf("%w: source %q moved backwards or changed format", ErrLiveSourceChanged, source.Name)
		}
		if source.CommittedBytes == cursor.Bytes {
			continue
		}
		if remaining <= 0 {
			break
		}
		end := source.CommittedBytes
		delta := end - cursor.Bytes
		if delta > remaining {
			boundary, err := lastLiveLineBoundary(source.Path, cursor.Bytes, source.CommittedBytes, remaining)
			if err != nil {
				return nil, false, err
			}
			if boundary == cursor.Bytes && len(planned) == 0 {
				boundary, err = firstLiveLineBoundary(source.Path, cursor.Bytes, source.CommittedBytes, l.cfg.MaxRecordBytes)
				if err != nil {
					return nil, false, err
				}
			}
			if boundary == cursor.Bytes {
				break
			}
			end = boundary
		}
		caughtUp := end == source.CommittedBytes
		receiverRecords := cursor.ReceiverRecords
		if caughtUp {
			receiverRecords = source.CommittedRecords
		}
		planned = append(planned, plannedLiveRange{
			source: source, sampleScanID: sampleScanIDs[source.Name],
			range_: liveSourceRange{
				Name: source.Name, StartByte: cursor.Bytes, EndByte: end,
				StartLine: cursor.Lines, ReceiverRecordsAfter: receiverRecords,
				Fallback: source.Fallback, CaughtUp: caughtUp,
			},
		})
		used := end - cursor.Bytes
		if used >= remaining {
			remaining = 0
		} else {
			remaining -= used
		}
	}

	caughtUp := true
	projectedEnds := make(map[string]int64, len(planned))
	for _, plannedRange := range planned {
		projectedEnds[plannedRange.source.Name] = plannedRange.range_.EndByte
	}
	for _, source := range sources {
		end := l.state.Sources[source.Name].Bytes
		if projected, exists := projectedEnds[source.Name]; exists {
			end = projected
		}
		if end != source.CommittedBytes {
			caughtUp = false
			break
		}
	}
	return planned, caughtUp, nil
}

func validateLiveSource(source LiveSource) error {
	if source.Name == "" || len(source.Name) > 512 || filepath.Base(source.Name) != source.Name ||
		strings.ContainsAny(source.Name, `/\\`) || source.CommittedBytes < 0 || source.CommittedRecords < 0 {
		return fmt.Errorf("%w: source identity is invalid", ErrLiveSourceChanged)
	}
	if !filepath.IsAbs(source.Path) || filepath.Base(filepath.Clean(source.Path)) != source.Name {
		return fmt.Errorf("%w: source path is invalid", ErrLiveSourceChanged)
	}
	info, err := os.Lstat(source.Path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() < source.CommittedBytes {
		return fmt.Errorf("%w: committed source prefix is unavailable", ErrLiveSourceChanged)
	}
	return nil
}

func lastLiveLineBoundary(path string, start, target, budget int64) (int64, error) {
	length := min(target-start, budget)
	if length <= 0 {
		return start, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open live source boundary: %w", err)
	}
	defer file.Close()
	buffer := make([]byte, int(length))
	read, err := file.ReadAt(buffer, start)
	if err != nil && err != io.EOF {
		return 0, fmt.Errorf("read live source boundary: %w", err)
	}
	buffer = buffer[:read]
	index := bytes.LastIndexByte(buffer, '\n')
	if index < 0 {
		return start, nil
	}
	return start + int64(index) + 1, nil
}

func firstLiveLineBoundary(path string, start, target int64, maxRecordBytes int) (int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open live source record: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReaderSize(io.NewSectionReader(file, start, target-start), 64<<10)
	consumed := int64(0)
	for {
		fragment, readErr := reader.ReadSlice('\n')
		consumed += int64(len(fragment))
		if consumed > int64(maxRecordBytes)+2 {
			return 0, fmt.Errorf("live source record exceeds configured limit")
		}
		if len(fragment) > 0 && fragment[len(fragment)-1] == '\n' {
			return start + consumed, nil
		}
		if readErr == nil || readErr == bufio.ErrBufferFull {
			continue
		}
		return 0, fmt.Errorf("committed live source prefix does not end at a record boundary")
	}
}

// normalizeRanges reads the records of the planned ranges, parses them with
// the parse workers and then accounts them, writes their diagnostics and
// collects their events in the order of the ranges, so that a batch does not
// depend on which worker parsed which record.
func (l *LiveCase) normalizeRanges(ctx context.Context, planned []plannedLiveRange) ([]timeline.Event, liveDelta, []byte, []liveSourceRange, error) {
	lines, ranges, inputBytes, err := l.readLiveRanges(ctx, planned)
	if err != nil {
		return nil, liveDelta{}, nil, nil, err
	}
	parsedLines, err := l.parseLiveLines(ctx, lines)
	if err != nil {
		return nil, liveDelta{}, nil, nil, err
	}
	delta := newLiveDelta()
	delta.Result.InputBytes = inputBytes
	hostnames := make(map[string]struct{})
	eventCount := 0
	for index := range parsedLines {
		eventCount += len(parsedLines[index].events)
	}
	events := make([]timeline.Event, 0, eventCount)
	var diagnostics bytes.Buffer
	encoder := json.NewEncoder(&diagnostics)
	for index, line := range lines {
		parsed := parsedLines[index]
		if parsed.diagnostic != nil {
			eventID := ""
			if len(parsed.events) > 0 {
				eventID = parsed.events[0].EventID
			}
			if err := encoder.Encode(ImportDiagnosticRecord{
				SourceFile: line.source, Format: line.format.String(), Line: line.work.lineNum,
				Kind: parsed.diagnostic.kind, Error: parsed.diagnostic.message,
				Preserved: true, Fallback: parsed.fallback, EventID: eventID,
				RawSHA256: sha256Hex(line.work.line), RawLine: line.work.line,
			}); err != nil {
				return nil, liveDelta{}, nil, nil, fmt.Errorf("encode live import diagnostic: %w", err)
			}
		}
		accumulateLiveParsedLine(&delta, hostnames, parsed)
		events = append(events, parsed.events...)
		parsedLines[index] = parsedLine{} // the events are copied; free the parse
	}
	delta.Hostnames = slices.Sorted(maps.Keys(hostnames))
	if delta.Result.Diagnostics > 0 {
		delta.Result.ParseErrorReport = importDiagnosticReportName
	}
	return events, delta, diagnostics.Bytes(), ranges, nil
}

// liveLine is one record of a batch, read but not parsed yet.
type liveLine struct {
	work   lineWork
	format LogFormat
	source string
}

// readLiveRanges reads every record of the planned ranges in order. It
// returns them with the ranges, which now end at their last line, and the
// bytes the ranges hold.
func (l *LiveCase) readLiveRanges(ctx context.Context, planned []plannedLiveRange) ([]liveLine, []liveSourceRange, int64, error) {
	var lines []liveLine
	var inputBytes int64
	ranges := make([]liveSourceRange, 0, len(planned))
	for _, item := range planned {
		format := FormatThorLog
		if item.source.Fallback {
			format = FormatAuditTrail
		}
		file, err := os.Open(item.source.Path)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("open live source: %w", err)
		}
		length := item.range_.EndByte - item.range_.StartByte
		reader := bufio.NewReaderSize(io.NewSectionReader(file, item.range_.StartByte, length), 64<<10)
		consumed := int64(0)
		lineNumber := item.range_.StartLine
		for consumed < length {
			if err := ctx.Err(); err != nil {
				_ = file.Close()
				return nil, nil, 0, err
			}
			physical, readErr := reader.ReadString('\n')
			if len(physical) == 0 || physical[len(physical)-1] != '\n' {
				_ = file.Close()
				return nil, nil, 0, fmt.Errorf("committed live source prefix contains an incomplete record")
			}
			if len(physical) > l.cfg.MaxRecordBytes+2 {
				_ = file.Close()
				return nil, nil, 0, fmt.Errorf("committed live source record exceeds configured limit")
			}
			consumed += int64(len(physical))
			lineNumber++
			line := strings.TrimSuffix(physical, "\n")
			line = strings.TrimSuffix(line, "\r")
			lines = append(lines, liveLine{
				work: lineWork{
					lineNum: lineNumber, line: line, sourceFile: item.source.Path,
					sourceIdentity: item.source.Name, sourceProvenance: item.source.Name,
					sampleScanID: item.sampleScanID,
				},
				format: format, source: item.source.Name,
			})
			if readErr != nil && readErr != io.EOF {
				_ = file.Close()
				return nil, nil, 0, fmt.Errorf("read committed live source: %w", readErr)
			}
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, nil, 0, fmt.Errorf("close live source: %w", closeErr)
		}
		if consumed != length {
			return nil, nil, 0, fmt.Errorf("committed live source range accounting mismatch")
		}
		inputBytes += consumed
		item.range_.EndLine = lineNumber
		ranges = append(ranges, item.range_)
	}
	return lines, ranges, inputBytes, nil
}

// parseLiveLines parses lines with up to cfg.Workers goroutines. Result i is
// the parse of line i, whichever worker took it. A cancelled context stops
// the workers, and the batch is then not published.
func (l *LiveCase) parseLiveLines(ctx context.Context, lines []liveLine) ([]parsedLine, error) {
	registry := types.NewRegistryWithLogLocation(l.location)
	parsed := make([]parsedLine, len(lines))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range max(1, min(l.cfg.Workers, len(lines))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= len(lines) {
					return
				}
				parsed[index] = parseLiveLineGuarded(l.cfg.CaseName, lines[index], registry)
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return parsed, nil
}

// parseLiveLine does the work on a record that depends on nothing but the
// record: it parses it, normalizes the times of its events and gives them
// their IDs, and tells whether an assessment of it has detection reasons.
func parseLiveLine(caseName string, line liveLine, registry *types.Registry) parsedLine {
	parsed := parseInputLine(caseName, line.format, line.work, registry)
	for index := range parsed.events {
		storage.NormalizeEventTimestamps(&parsed.events[index])
	}
	assignSourceEventIDs(caseName, line.work, parsed.events)
	parsed.detectionBearing = detectionBearing(parsed.events)
	return parsed
}

func newLiveDelta() liveDelta {
	return liveDelta{
		Result: Result{
			SourceObjectTypeCounts: make(map[string]int64),
			TimeBasisCounts:        make(map[string]int64),
			RecordKindCounts:       make(map[string]int64),
		},
		ObjectTypeCounts: make(map[string]int64),
	}
}

// accumulateLiveParsedLine adds one parsed line to the delta of its batch and
// its host names to hostnames, the set of the batch that becomes
// delta.Hostnames once every line is added.
func accumulateLiveParsedLine(delta *liveDelta, hostnames map[string]struct{}, parsed parsedLine) {
	delta.Result.InputLines++
	delta.Result.SourceRecords++
	if len(parsed.events) > 0 {
		delta.Result.SourceObjectTypeCounts[parsed.events[0].ObjectType]++
	}
	assessmentRecord := false
	timedAssessmentRecord := false
	for _, event := range parsed.events {
		delta.ObjectTypeCounts[event.ObjectType]++
		if event.TimeBasis != "" {
			delta.Result.TimeBasisCounts[event.TimeBasis]++
		}
		if event.RecordKind != "" {
			delta.Result.RecordKindCounts[event.RecordKind]++
		}
		if event.Hostname != "" {
			hostnames[event.Hostname] = struct{}{}
		}
		if timeline.IsUntimedEvent(event) {
			delta.Result.UntimedRows++
			if strings.EqualFold(event.RecordKind, "message") && event.ObservedAt != nil {
				delta.Result.ObservationOnlyRows++
			} else {
				delta.Result.FullyUntimedRows++
			}
		} else {
			delta.Result.TimelineTimedRows++
			if event.TimeKind == timeline.ExtractedLogTimeKind {
				delta.Result.ExtractedLogTimes++
			}
			if delta.MinTs == nil || event.Ts.Before(*delta.MinTs) {
				timestamp := event.Ts.UTC()
				delta.MinTs = &timestamp
			}
			if delta.MaxTs == nil || event.Ts.After(*delta.MaxTs) {
				timestamp := event.Ts.UTC()
				delta.MaxTs = &timestamp
			}
		}
		delta.Result.TimelineRows++
		if strings.EqualFold(event.RecordKind, "assessment") {
			assessmentRecord = true
			if !timeline.IsUntimedEvent(event) {
				timedAssessmentRecord = true
			}
		}
	}
	if assessmentRecord {
		delta.Result.AssessmentSourceRecords++
		if timedAssessmentRecord {
			delta.Result.TimedAssessmentRecords++
		}
		if parsed.detectionBearing {
			delta.Result.DetectionBearingSourceRecords++
		}
	}
	if parsed.fallback {
		delta.Result.FallbackLines++
		delta.Result.ParseErrors++
	} else {
		delta.Result.NormalizedLines++
	}
	if parsed.diagnostic != nil {
		delta.Result.Diagnostics++
		if parsed.diagnostic.kind == diagnosticInvalidTimestamp {
			delta.Result.TimestampErrors++
		}
	}
}
