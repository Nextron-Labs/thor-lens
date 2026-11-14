package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestBucketExclusionsComplementTheBuckets checks that the bucket rows plus
// the excluded counts are every row in scope, without a window and with a
// minimum or a maximum date. Without a minimum the buckets hold every timed
// row; they used to leave out the rows dated before DefaultMinDate.
func TestBucketExclusionsComplementTheBuckets(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	timed := []time.Time{
		time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC),
		time.Date(1985, 3, 1, 8, 0, 0, 0, time.UTC),
		time.Date(1985, 4, 2, 9, 0, 0, 0, time.UTC),
	}
	for i, ts := range timed {
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("timed-%d", i), ObjectID: fmt.Sprintf("timed-%d", i),
			Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
		}); err != nil {
			t.Fatalf("write event: %v", err)
		}
	}
	if err := writer.Write(timeline.Event{
		EventID: "untimed", ObjectID: "untimed",
		Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision,
		TimeKind: timeline.UntimedTimeKind, ObjectType: "file",
	}); err != nil {
		t.Fatalf("write event: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	tests := []struct {
		minDate, maxDate string
		wantBefore       int64
		wantAfter        int64
	}{
		{"", "", 0, 0},
		{"1985-03-15T00:00:00Z", "", 1, 0},
		{"", DefaultMinDate, 0, 1},
	}
	for _, test := range tests {
		filter := EventsFilter{MinDate: test.minDate, MaxDate: test.maxDate}
		excluded, err := engine.CountBucketExclusionsContext(context.Background(), filter)
		if err != nil {
			t.Fatalf("CountBucketExclusionsContext(%q, %q) error = %v", test.minDate, test.maxDate, err)
		}
		want := BucketExclusions{UntimedRows: 1, BeforeMinDateRows: test.wantBefore, AfterMaxDateRows: test.wantAfter,
			MinDate: test.minDate, MaxDate: test.maxDate}
		if *excluded != want {
			t.Errorf("CountBucketExclusionsContext(%q, %q) = %+v, want %+v", test.minDate, test.maxDate, *excluded, want)
		}
		buckets, err := engine.GetBucketsWithFilterContext(context.Background(), "year", filter)
		if err != nil {
			t.Fatalf("GetBucketsWithFilterContext(%q, %q) error = %v", test.minDate, test.maxDate, err)
		}
		var bucketRows int64
		for _, bucket := range buckets {
			bucketRows += bucket.Count
		}
		if got := bucketRows + excluded.UntimedRows + excluded.BeforeMinDateRows + excluded.AfterMaxDateRows; got != 4 {
			t.Errorf("window %q to %q: bucket rows %d + excluded %+v = %d, want all 4 rows", test.minDate, test.maxDate, bucketRows, *excluded, got)
		}
	}
}
