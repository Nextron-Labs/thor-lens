package storage

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// Abort leaves no Parquet file behind and writes nothing more, whether the
// events were buffered or already in a partition file that was being written.
func TestParquetWriterAbortDropsBufferedAndUnfinishedOutput(t *testing.T) {
	eventsDir := filepath.Join(t.TempDir(), "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// batchSize events fill a row group of the January partition file; the
	// event after them stays buffered.
	for i := 0; i < batchSize+1; i++ {
		eventID := fmt.Sprintf("event-%05d", i)
		if err := writer.Write(timeline.Event{
			EventID: eventID, ObjectID: eventID, Ts: base.Add(time.Duration(i) * time.Second),
			TsPrecision: "second", TimeKind: "TIMESTAMP", ObjectType: "file",
			Title: eventID, Entity: eventID, RawObject: `{}`,
		}); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}

	writer.Abort()
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() after Abort() error = %v", err)
	}

	var files []string
	if err := filepath.WalkDir(eventsDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", eventsDir, err)
	}
	if len(files) != 0 {
		t.Errorf("files after Abort() = %v, want none", files)
	}
}
