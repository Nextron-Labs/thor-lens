package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// A live batch writes a month's rows in row groups of at most 64 MiB of text
// or 10,000 rows, as the file writer does: one Arrow record of a month's rows
// could hold more than a 32-bit string offset reaches and more memory than a
// batch may take. The batch still has one segment per month, and the rows
// read back as they were written.
func TestWriteLiveBatchWritesRowGroupsOfBoundedBytesAndRows(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	const wide = 150
	rawObject := strings.Repeat("x", 1<<20)
	january := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	february := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	var events []timeline.Event
	for i := range wide {
		events = append(events, wideParquetEvent(i, january, rawObject))
	}
	for i := range batchSize + 1 {
		event := testLiveEvent(fmt.Sprintf("narrow-%05d", i), february.Add(time.Duration(i)*time.Second))
		events = append(events, event)
	}

	batch, err := WriteLiveBatch(eventsDir, filepath.Join(caseDir, ".live", "staging"), "batch-0001", json.RawMessage(`{"revision":1}`), events, nil)
	if err != nil {
		t.Fatalf("WriteLiveBatch() error = %v", err)
	}
	if len(batch.Segments) != 2 || batch.Segments[0].Rows != wide || batch.Segments[1].Rows != batchSize+1 {
		t.Fatalf("segments = %+v, want one per month with %d and %d rows", batch.Segments, wide, batchSize+1)
	}
	if err := VerifyLiveSegments(eventsDir, batch.Segments); err != nil {
		t.Fatalf("VerifyLiveSegments() error = %v", err)
	}

	batchDir := filepath.Join(eventsDir, "batches", "batch-0001")
	rowGroups, eventIDs := parquetRowGroups(t, batchDir, "2026-01-01")
	if eventIDs != wide || len(rowGroups) < 2 {
		t.Fatalf("January holds %d events in row groups %v, want %d in more than one", eventIDs, rowGroups, wide)
	}
	// 64 rows of 1 MiB reach 64 MiB.
	for _, rows := range rowGroups {
		if rows > 64 {
			t.Fatalf("row groups of 1 MiB rows = %v, want at most 64 rows each", rowGroups)
		}
	}
	if rowGroups, eventIDs := parquetRowGroups(t, batchDir, "2026-02-01"); eventIDs != batchSize+1 ||
		fmt.Sprint(rowGroups) != fmt.Sprint([]int64{batchSize, 1}) {
		t.Fatalf("February holds %d events in row groups %v, want %d in [%d 1]", eventIDs, rowGroups, batchSize+1, batchSize)
	}

	// The rows read back in time order, each with its whole raw object.
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ordered, intact int64
	err = db.QueryRow(`
		SELECT count(*) FILTER (WHERE event_id = printf('wide-%05d', file_row_number)),
		       count(*) FILTER (WHERE raw_object = ?)
		FROM read_parquet(?, file_row_number = true)`,
		rawObject, filepath.Join(batchDir, "month=2026-01-01", "part-0000.parquet"),
	).Scan(&ordered, &intact)
	if err != nil {
		t.Fatal(err)
	}
	if ordered != wide || intact != wide {
		t.Fatalf("January reads back %d rows in written order and %d with their raw object, want %d", ordered, intact, wide)
	}
}

// The Parquet writer keeps a copy of the smallest and the largest value of
// each column of each row group until it closes the file, also those of more
// than 4 KiB that it then leaves out. For string columns of a few megabytes
// per row that held more memory than the row groups, and grew with them.
// Live segments therefore keep statistics only for the time and integer
// columns, whose values have a fixed size and whose ranges queries use.
func TestLiveSegmentsKeepStatisticsOnlyForTimeAndIntegerColumns(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	event := testLiveEvent("event-one", time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC))
	observed := event.Ts.Add(time.Hour)
	event.ObservedAt, event.Score, event.SourceLine = &observed, 50, 7
	event.RawRecord, event.Hostname, event.Module = `{"raw":true}`, "HOST1", "Files"
	if _, err := WriteLiveBatch(eventsDir, filepath.Join(caseDir, ".live", "staging"), "batch-0001", json.RawMessage(`{"revision":1}`), []timeline.Event{event}, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT path_in_schema, stats_min_value IS NOT NULL OR stats_max_value IS NOT NULL FROM parquet_metadata(?) ORDER BY column_id`,
		filepath.Join(eventsDir, "batches", "batch-0001", "month=2026-08-01", "part-0000.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var withStats []string
	for rows.Next() {
		var column string
		var stats bool
		if err := rows.Scan(&column, &stats); err != nil {
			t.Fatal(err)
		}
		if stats {
			withStats = append(withStats, column)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ts", "score", "observed_at", "source_line"}; fmt.Sprint(withStats) != fmt.Sprint(want) {
		t.Fatalf("columns with statistics = %v, want %v", withStats, want)
	}
}
