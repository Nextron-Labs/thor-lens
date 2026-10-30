package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// wideParquetEvent is event i of the month of ts with rawObject, which the
// events of a test share in memory. Building a row group copies it into
// every row.
func wideParquetEvent(i int, ts time.Time, rawObject string) timeline.Event {
	eventID := fmt.Sprintf("wide-%05d", i)
	return timeline.Event{
		EventID: eventID, ObjectID: eventID, Ts: ts.Add(time.Duration(i) * time.Second),
		TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
		Title: eventID, Entity: eventID, RawObject: rawObject,
	}
}

// parquetRowGroups returns the number of rows in each row group of the
// Parquet file of month, and the number of distinct event IDs in it.
func parquetRowGroups(t *testing.T, eventsDir, month string) (rowGroups []int64, eventIDs int64) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(eventsDir, "month="+month, "*.parquet"))
	if err != nil || len(files) != 1 {
		t.Fatalf("Parquet files of %s = %v (%v), want one", month, files, err)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT DISTINCT row_group_id, row_group_num_rows FROM parquet_metadata(?) ORDER BY row_group_id`, files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, count int64
		if err := rows.Scan(&id, &count); err != nil {
			t.Fatal(err)
		}
		rowGroups = append(rowGroups, count)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(DISTINCT event_id) FROM read_parquet(?)`, files[0]).Scan(&eventIDs); err != nil {
		t.Fatal(err)
	}
	return rowGroups, eventIDs
}

// bufferedEventBytes counts every string of an event, so that a string field
// added to timeline.Event cannot escape the byte budgets.
func TestBufferedEventBytesCountsEveryString(t *testing.T) {
	var evt timeline.Event
	value := reflect.ValueOf(&evt).Elem()
	fields := 0
	for i := range value.NumField() {
		if field := value.Field(i); field.Kind() == reflect.String {
			field.SetString("12345")
			fields++
		}
	}
	if got, want := bufferedEventBytes(&evt), int64(unsafe.Sizeof(evt))+int64(5*fields); got != want {
		t.Fatalf("bufferedEventBytes() = %d for %d strings of 5 bytes, want %d", got, fields, want)
	}
}

// A month of wide rows is written in row groups of at most 64 MiB of text,
// not of batchSize rows: building a row group copies every row it holds, so
// 10,000 rows of a few megabytes each would need gigabytes.
func TestParquetWriterWritesWideRowsInRowGroupsOfBoundedBytes(t *testing.T) {
	eventsDir := filepath.Join(t.TempDir(), "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatal(err)
	}
	const events = 150
	rawObject := strings.Repeat("x", 1<<20)
	january := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range events {
		if err := writer.Write(wideParquetEvent(i, january, rawObject)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	rowGroups, eventIDs := parquetRowGroups(t, eventsDir, "2026-01-01")
	if eventIDs != events {
		t.Fatalf("the January file holds %d events, want %d", eventIDs, events)
	}
	// 64 rows of 1 MiB reach 64 MiB.
	for _, rows := range rowGroups {
		if rows > 64 {
			t.Fatalf("row groups of 1 MiB rows = %v, want at most 64 rows each", rowGroups)
		}
	}
}

// When the months together hold more than 256 MiB of text that is not
// written yet, the writer writes the largest of them out, although none
// reaches 64 MiB or batchSize rows.
func TestParquetWriterWritesTheLargestMonthOverItsBufferBudget(t *testing.T) {
	eventsDir := filepath.Join(t.TempDir(), "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatal(err)
	}
	const months, perMonth = 5, 60
	rawObject := strings.Repeat("x", 1<<20)
	for i := range months * perMonth {
		month := time.Date(2026, time.Month(1+i%months), 1, 0, 0, 0, 0, time.UTC)
		if err := writer.Write(wideParquetEvent(i, month, rawObject)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	var all [][]int64
	written := 0
	for month := 1; month <= months; month++ {
		rowGroups, eventIDs := parquetRowGroups(t, eventsDir, fmt.Sprintf("2026-%02d-01", month))
		if eventIDs != perMonth {
			t.Fatalf("month %d holds %d events, want %d", month, eventIDs, perMonth)
		}
		all = append(all, rowGroups)
		written += len(rowGroups) - 1
	}
	// Close writes one row group per month; any other was written before.
	if written == 0 {
		t.Fatalf("row groups per month = %v: 300 MiB of rows stayed buffered until Close", all)
	}
}
