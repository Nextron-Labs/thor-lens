package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/apache/arrow/go/v15/arrow"
	"github.com/apache/arrow/go/v15/arrow/array"
	"github.com/apache/arrow/go/v15/arrow/memory"
	"github.com/apache/arrow/go/v15/parquet"
	"github.com/apache/arrow/go/v15/parquet/compress"
	"github.com/apache/arrow/go/v15/parquet/pqarrow"
)

const (
	batchSize = 10000
	// partitionByteBudget writes a month partition out before batchSize rows
	// once its buffered events hold this many bytes (bufferedEventBytes).
	// Building a row group copies every row it holds, so 10,000 rows of a few
	// megabytes each would need gigabytes.
	partitionByteBudget = 64 << 20
	// bufferedByteBudget bounds the bytes the partitions buffer together.
	// Dates spread over hundreds of months would otherwise buffer up to
	// batchSize rows in each; above it the largest partition is written out.
	bufferedByteBudget = 256 << 20
	// InvalidOutOfRangeTimeKind marks timestamps that cannot be represented by
	// the signed 64-bit nanosecond storage type.
	InvalidOutOfRangeTimeKind = "INVALID_OUT_OF_RANGE"
)

var (
	// Nanosecond timestamps use a signed 64-bit Unix-nanosecond value. Map
	// legacy invalid/out-of-range values to a stable, representable sentinel so
	// they cannot wrap into an apparently valid date.
	parquetNanosecondSentinel = time.Date(1677, 9, 22, 0, 0, 0, 0, time.UTC)
	parquetNanosecondMax      = time.Date(2262, 4, 11, 23, 47, 16, 0, time.UTC)
)

// ParquetWriter writes timeline events to partitioned Parquet files
type ParquetWriter struct {
	eventsDir string
	mu        sync.Mutex

	// Buffered events per month partition, and their bytes per partition and
	// in all.
	partitions     map[string][]timeline.Event
	partitionBytes map[string]int64
	bufferedBytes  int64
	outputs        map[string]*parquetPartitionOutput

	// Arrow schema
	schema *arrow.Schema
	alloc  memory.Allocator
}

type parquetPartitionOutput struct {
	file      *os.File
	writer    *pqarrow.FileWriter
	tempPath  string
	finalPath string
}

// NewParquetWriter creates a new Parquet writer
func NewParquetWriter(eventsDir string) (*ParquetWriter, error) {
	// Arrow Go v15 marks both an empty timezone and "UTC" as adjusted-to-UTC in
	// Parquet. DuckDB maps that logical type to its microsecond-only TIMESTAMPTZ.
	// Etc/UTC is the same instant semantics while keeping the Parquet timestamp
	// unadjusted, which DuckDB can expose as TIMESTAMP_NS without truncation.
	timestampNS := &arrow.TimestampType{Unit: arrow.Nanosecond, TimeZone: "Etc/UTC"}
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "event_id", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "object_id", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "ts", Type: timestampNS, Nullable: false},
		{Name: "ts_precision", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "time_kind", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "object_type", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "title", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "entity", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "raw_object", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "raw_reasons", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "raw_references", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "score", Type: arrow.PrimitiveTypes.Int64, Nullable: false},
		{Name: "hostname", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "level", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "raw_record", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "observed_at", Type: timestampNS, Nullable: true},
		{Name: "time_basis", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "module", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "scan_id", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "record_kind", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "source_file", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "source_line", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)

	return &ParquetWriter{
		eventsDir:      eventsDir,
		partitions:     make(map[string][]timeline.Event),
		partitionBytes: make(map[string]int64),
		outputs:        make(map[string]*parquetPartitionOutput),
		schema:         schema,
		alloc:          memory.NewGoAllocator(),
	}, nil
}

// Write adds an event to the buffer
func (w *ParquetWriter) Write(evt timeline.Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	NormalizeEventTimestamps(&evt)

	// Month partitions avoid creating thousands of tiny files for noisy
	// filesystem timestamps while retaining useful time-range pruning.
	month := evt.Ts.UTC().Format("2006-01") + "-01"
	w.partitions[month] = append(w.partitions[month], evt)
	size := bufferedEventBytes(&evt)
	w.partitionBytes[month] += size
	w.bufferedBytes += size

	// Flush partition if it reaches batch size or its byte budget
	if len(w.partitions[month]) >= batchSize || w.partitionBytes[month] >= partitionByteBudget {
		return w.flushPartition(month)
	}
	// Flush the largest partitions while all of them together exceed theirs
	for w.bufferedBytes > bufferedByteBudget && len(w.partitionBytes) > 0 {
		if err := w.flushPartition(w.largestPartition()); err != nil {
			return err
		}
	}

	return nil
}

// bufferedEventBytes is what evt adds to a partition buffer and to the row
// group flushPartition builds from it: its fixed size and its strings, which
// buildRecord copies into the columns for each event, also where the events
// of one record share them.
func bufferedEventBytes(evt *timeline.Event) int64 {
	return int64(unsafe.Sizeof(*evt)) + int64(len(evt.EventID)+len(evt.ObjectID)+len(evt.TsPrecision)+
		len(evt.TimeKind)+len(evt.TimeBasis)+len(evt.ObjectType)+len(evt.Title)+len(evt.Entity)+
		len(evt.RawObject)+len(evt.RawReasons)+len(evt.RawReferences)+len(evt.RawRecord)+
		len(evt.Hostname)+len(evt.Level)+len(evt.Module)+len(evt.ScanID)+len(evt.RecordKind)+len(evt.SourceFile))
}

// largestPartition returns the month whose buffered events hold the most
// bytes, the earliest month of those that hold equally many.
func (w *ParquetWriter) largestPartition() string {
	largest, largestBytes := "", int64(-1)
	for month, bytes := range w.partitionBytes {
		if bytes > largestBytes || (bytes == largestBytes && month < largest) {
			largest, largestBytes = month, bytes
		}
	}
	return largest
}

func normalizeParquetTimestamp(value time.Time) (time.Time, bool) {
	value = value.UTC()
	if value.Before(parquetNanosecondSentinel) || value.After(parquetNanosecondMax) {
		return parquetNanosecondSentinel, true
	}
	return value, false
}

// TimestampInStorageRange reports whether value lies in the range the
// nanosecond timestamp columns hold, 1677-09-22T00:00:00Z to
// 2262-04-11T23:47:16Z. NormalizeEventTimestamps drops an observed_at outside
// it.
func TimestampInStorageRange(value time.Time) bool {
	_, outOfRange := normalizeParquetTimestamp(value)
	return !outOfRange
}

// NormalizeEventTimestamps applies the timestamp representation constraints
// used by Parquet before callers derive IDs, counters, ranges, or metadata.
// The raw record remains untouched, retaining the source value for review.
func NormalizeEventTimestamps(evt *timeline.Event) bool {
	if evt == nil {
		return false
	}

	changed := false
	normalizedTs, outOfRange := normalizeParquetTimestamp(evt.Ts)
	evt.Ts = normalizedTs
	if outOfRange {
		evt.TsPrecision = timeline.UntimedTsPrecision
		evt.TimeKind = InvalidOutOfRangeTimeKind
		evt.TimeBasis = timeline.TimeBasisNone
		changed = true
	}

	if evt.ObservedAt != nil {
		if evt.ObservedAt.IsZero() {
			evt.ObservedAt = nil
			changed = true
		} else {
			normalizedObservedAt, observedAtOutOfRange := normalizeParquetTimestamp(*evt.ObservedAt)
			if observedAtOutOfRange {
				evt.ObservedAt = nil
				changed = true
			} else {
				evt.ObservedAt = &normalizedObservedAt
			}
		}
	}

	return changed
}

// NormalizeEventStrings replaces invalid UTF-8 in every string column of an
// event with U+FFFD and reports whether anything changed. Parquet strings must
// be UTF-8 and DuckDB refuses to read a file that holds anything else, so one
// stray byte in one input line would make the whole case unreadable. Raw
// records are copied from the input verbatim, which is why they need this.
// Importers derive event IDs from the original bytes before events reach the
// writer, so repairing the stored text never changes an ID.
func NormalizeEventStrings(evt *timeline.Event) bool {
	if evt == nil {
		return false
	}

	changed := false
	for _, field := range []*string{
		&evt.EventID, &evt.ObjectID, &evt.TsPrecision, &evt.TimeKind, &evt.TimeBasis,
		&evt.ObjectType, &evt.Title, &evt.Entity,
		&evt.RawObject, &evt.RawReasons, &evt.RawReferences, &evt.RawRecord,
		&evt.Hostname, &evt.Level, &evt.Module, &evt.ScanID, &evt.RecordKind, &evt.SourceFile,
	} {
		if !utf8.ValidString(*field) {
			*field = strings.ToValidUTF8(*field, string(utf8.RuneError))
			changed = true
		}
	}
	return changed
}

// Flush writes all buffered events to disk
func (w *ParquetWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	for month := range w.partitions {
		if err := w.flushPartition(month); err != nil {
			w.abortOutputs()
			return err
		}
	}

	return w.finalizeOutputs()
}

// flushPartition appends one sorted row group to a month partition.
func (w *ParquetWriter) flushPartition(month string) error {
	events := w.partitions[month]
	if len(events) == 0 {
		return nil
	}

	// Sort events by timestamp
	sort.Slice(events, func(i, j int) bool {
		return events[i].Ts.Before(events[j].Ts)
	})

	// Build Arrow record batch
	record, err := w.buildRecord(events)
	if err != nil {
		return err
	}
	defer record.Release()

	output, err := w.partitionOutput(month)
	if err != nil {
		return err
	}

	if err := output.writer.Write(record); err != nil {
		return err
	}

	// Clear the partition buffer
	delete(w.partitions, month)
	w.bufferedBytes -= w.partitionBytes[month]
	delete(w.partitionBytes, month)

	return nil
}

func (w *ParquetWriter) partitionOutput(month string) (*parquetPartitionOutput, error) {
	if output := w.outputs[month]; output != nil {
		return output, nil
	}

	partDir := filepath.Join(w.eventsDir, fmt.Sprintf("month=%s", month))
	if err := os.MkdirAll(partDir, 0755); err != nil {
		return nil, err
	}

	partNum := 0
	var finalPath string
	for {
		finalPath = filepath.Join(partDir, fmt.Sprintf("part-%04d.parquet", partNum))
		if _, err := os.Stat(finalPath); os.IsNotExist(err) {
			break
		}
		partNum++
	}

	file, err := os.CreateTemp(partDir, ".part-*.parquet.tmp")
	if err != nil {
		return nil, err
	}

	writerProps := parquet.NewWriterProperties(
		parquet.WithCompression(compress.Codecs.Snappy),
		// Parquet 2.6 is required for the native nanosecond timestamp logical
		// type. Older Parquet versions silently coerce Arrow nanoseconds to
		// microseconds.
		parquet.WithVersion(parquet.V2_6),
	)
	arrowProps := pqarrow.NewArrowWriterProperties(pqarrow.WithStoreSchema())
	writer, err := pqarrow.NewFileWriter(w.schema, file, writerProps, arrowProps)
	if err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, err
	}

	output := &parquetPartitionOutput{
		file:      file,
		writer:    writer,
		tempPath:  file.Name(),
		finalPath: finalPath,
	}
	w.outputs[month] = output
	return output, nil
}

func (w *ParquetWriter) finalizeOutputs() error {
	for month, output := range w.outputs {
		if err := output.writer.Close(); err != nil {
			w.abortOutputs()
			return err
		}
		if err := os.Rename(output.tempPath, output.finalPath); err != nil {
			w.abortOutputs()
			return err
		}
		delete(w.outputs, month)
	}
	return nil
}

func (w *ParquetWriter) abortOutputs() {
	for month, output := range w.outputs {
		_ = output.writer.Close()
		_ = output.file.Close()
		_ = os.Remove(output.tempPath)
		delete(w.outputs, month)
	}
}

// buildRecord creates an Arrow record from events
func (w *ParquetWriter) buildRecord(events []timeline.Event) (arrow.Record, error) {
	b := array.NewRecordBuilder(w.alloc, w.schema)
	defer b.Release()

	eventIDs := b.Field(0).(*array.StringBuilder)
	objectIDs := b.Field(1).(*array.StringBuilder)
	timestamps := b.Field(2).(*array.TimestampBuilder)
	tsPrecisions := b.Field(3).(*array.StringBuilder)
	timeKinds := b.Field(4).(*array.StringBuilder)
	objectTypes := b.Field(5).(*array.StringBuilder)
	titles := b.Field(6).(*array.StringBuilder)
	entities := b.Field(7).(*array.StringBuilder)
	rawObjects := b.Field(8).(*array.StringBuilder)
	rawReasons := b.Field(9).(*array.StringBuilder)
	rawReferences := b.Field(10).(*array.StringBuilder)
	scores := b.Field(11).(*array.Int64Builder)
	hostnames := b.Field(12).(*array.StringBuilder)
	levels := b.Field(13).(*array.StringBuilder)
	rawRecords := b.Field(14).(*array.StringBuilder)
	observedAt := b.Field(15).(*array.TimestampBuilder)
	timeBases := b.Field(16).(*array.StringBuilder)
	modules := b.Field(17).(*array.StringBuilder)
	scanIDs := b.Field(18).(*array.StringBuilder)
	recordKinds := b.Field(19).(*array.StringBuilder)
	sourceFiles := b.Field(20).(*array.StringBuilder)
	sourceLines := b.Field(21).(*array.Int64Builder)

	for _, evt := range events {
		// Both the batch writer and the live segment writer build their columns
		// here, so this is the one place every string reaches Parquet. evt is a
		// copy; the caller's events keep their original text.
		NormalizeEventStrings(&evt)
		eventIDs.Append(evt.EventID)
		objectIDs.Append(evt.ObjectID)
		timestamps.Append(arrow.Timestamp(evt.Ts.UnixNano()))
		tsPrecisions.Append(evt.TsPrecision)
		timeKinds.Append(evt.TimeKind)
		objectTypes.Append(evt.ObjectType)
		titles.Append(evt.Title)
		entities.Append(evt.Entity)
		rawObjects.Append(evt.RawObject)

		if evt.RawReasons == "" || evt.RawReasons == "null" {
			rawReasons.AppendNull()
		} else {
			rawReasons.Append(evt.RawReasons)
		}

		if evt.RawReferences == "" || evt.RawReferences == "null" {
			rawReferences.AppendNull()
		} else {
			rawReferences.Append(evt.RawReferences)
		}

		scores.Append(int64(evt.Score))

		if evt.Hostname == "" {
			hostnames.AppendNull()
		} else {
			hostnames.Append(evt.Hostname)
		}

		if evt.Level == "" {
			levels.AppendNull()
		} else {
			levels.Append(evt.Level)
		}

		if evt.RawRecord == "" {
			rawRecords.AppendNull()
		} else {
			rawRecords.Append(evt.RawRecord)
		}

		if evt.ObservedAt == nil || evt.ObservedAt.IsZero() {
			observedAt.AppendNull()
		} else {
			observedAt.Append(arrow.Timestamp(evt.ObservedAt.UTC().UnixNano()))
		}

		appendNullableString(timeBases, evt.TimeBasis)
		appendNullableString(modules, evt.Module)
		appendNullableString(scanIDs, evt.ScanID)
		appendNullableString(recordKinds, evt.RecordKind)
		appendNullableString(sourceFiles, evt.SourceFile)
		if evt.SourceLine <= 0 {
			sourceLines.AppendNull()
		} else {
			sourceLines.Append(evt.SourceLine)
		}
	}

	return b.NewRecord(), nil
}

func appendNullableString(builder *array.StringBuilder, value string) {
	if value == "" {
		builder.AppendNull()
		return
	}
	builder.Append(value)
}

// Close flushes and closes the writer
func (w *ParquetWriter) Close() error {
	return w.Flush()
}
