package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestParquetWriterCoalescesMonthBatches(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < batchSize+1; i++ {
		eventID := fmt.Sprintf("event-%05d", i)
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    eventID,
			Ts:          base.Add(time.Duration(i) * time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
			RawObject:   `{}`,
		}); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	files, err := filepath.Glob(filepath.Join(eventsDir, "month=2026-01-01", "*.parquet"))
	if err != nil {
		t.Fatalf("Glob() error = %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("monthly Parquet files = %d, want 1: %v", len(files), files)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	counts, err := engine.GetFilteredCounts("", "", "", "")
	if err != nil {
		t.Fatalf("GetFilteredCounts() error = %v", err)
	}
	if counts.ObjectTypes["file"] != batchSize+1 {
		t.Fatalf("file count = %d, want %d", counts.ObjectTypes["file"], batchSize+1)
	}
}
