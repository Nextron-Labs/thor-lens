package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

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
)

// ParquetWriter writes timeline events to partitioned Parquet files
type ParquetWriter struct {
	eventsDir string
	mu        sync.Mutex

	// Buffered events per month partition.
	partitions map[string][]timeline.Event
	outputs    map[string]*parquetPartitionOutput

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
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "event_id", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "object_id", Type: arrow.BinaryTypes.String, Nullable: false},
		{Name: "ts", Type: arrow.FixedWidthTypes.Timestamp_us, Nullable: false},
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
	}, nil)

	return &ParquetWriter{
		eventsDir:  eventsDir,
		partitions: make(map[string][]timeline.Event),
		outputs:    make(map[string]*parquetPartitionOutput),
		schema:     schema,
		alloc:      memory.NewGoAllocator(),
	}, nil
}

// Write adds an event to the buffer
func (w *ParquetWriter) Write(evt timeline.Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	// Month partitions avoid creating thousands of tiny files for noisy
	// filesystem timestamps while retaining useful time-range pruning.
	month := evt.Ts.UTC().Format("2006-01") + "-01"
	w.partitions[month] = append(w.partitions[month], evt)

	// Flush partition if it reaches batch size
	if len(w.partitions[month]) >= batchSize {
		return w.flushPartition(month)
	}

	return nil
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

	for _, evt := range events {
		eventIDs.Append(evt.EventID)
		objectIDs.Append(evt.ObjectID)
		timestamps.Append(arrow.Timestamp(evt.Ts.UnixMicro()))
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
	}

	return b.NewRecord(), nil
}

// Close flushes and closes the writer
func (w *ParquetWriter) Close() error {
	return w.Flush()
}
