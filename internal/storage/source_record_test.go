package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The points of one source record share host, source file and line, and
// object ID; any of them leads to all of them.
func TestSourceRecordPointsGroupLikeTheCaseView(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	type point struct {
		hostname, sourceFile, objectID, timeKind string
		sourceLine                               int64
	}
	points := []point{
		// One record with three points.
		{"host-a", "audit.jsonl", "File:C:\\a.exe", "MODIFIED", 7},
		{"host-a", "audit.jsonl", "File:C:\\a.exe", "CREATED", 7},
		{"host-a", "audit.jsonl", "File:C:\\a.exe", "ACCESSED", 7},
		// The same object on another line, file and host: three other records.
		{"host-a", "audit.jsonl", "File:C:\\a.exe", "MODIFIED", 8},
		{"host-a", "other.jsonl", "File:C:\\a.exe", "MODIFIED", 7},
		{"host-b", "audit.jsonl", "File:C:\\a.exe", "MODIFIED", 7},
		// A case imported before source lines were recorded.
		{"host-a", "", "File:C:\\b.exe", "MODIFIED", 0},
		{"host-a", "", "File:C:\\b.exe", "CREATED", 0},
		// No object ID: a record of its own.
		{"host-a", "audit.jsonl", "", "MODIFIED", 9},
		{"host-a", "audit.jsonl", "", "CREATED", 9},
	}
	ids := make([]string, len(points))
	for i, p := range points {
		ts := base.Add(time.Duration(i) * time.Minute)
		ids[i] = timeline.GenerateEventID("records", fmt.Sprintf("%s|%s|%d|%d", p.objectID, p.sourceFile, p.sourceLine, i), "file", p.timeKind, ts)
		if err := writer.Write(timeline.Event{
			EventID:     ids[i],
			ObjectID:    p.objectID,
			Ts:          ts,
			TsPrecision: "second",
			TimeKind:    p.timeKind,
			ObjectType:  "file",
			Title:       "title",
			Hostname:    p.hostname,
			SourceFile:  p.sourceFile,
			SourceLine:  p.sourceLine,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	sorted := func(values ...string) []string {
		values = slices.Clone(values)
		slices.Sort(values)
		return values
	}
	got, err := engine.SourceRecordPointsContext(context.Background(), []string{ids[1], ids[3], ids[4], ids[5], ids[6], ids[8], "0000000000000000"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		ids[1]: sorted(ids[0], ids[1], ids[2]),
		ids[3]: {ids[3]},
		ids[4]: {ids[4]},
		ids[5]: {ids[5]},
		ids[6]: sorted(ids[6], ids[7]),
		ids[8]: {ids[8]},
	}
	if len(got) != len(want) {
		t.Fatalf("records = %v, want %v (an unknown ID is absent)", got, want)
	}
	for seed, record := range want {
		if !slices.Equal(got[seed], record) {
			t.Fatalf("points of %s = %v, want %v", seed, got[seed], record)
		}
	}
}
