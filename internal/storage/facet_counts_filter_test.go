package storage

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The MCP tools get_object_type_counts, get_hostname_counts and
// get_time_kind_counts list values an agent passes back to search_events as
// object_type, hostname or time_kinds. Each value must select as many events
// as were counted for it, also where the stored spellings of a value differ.
func TestCountedValuesFilterToTheirCounts(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	rows := []struct{ objectType, hostname, timeKind string }{
		{"file", "host-a", "MODIFIED"},
		{"file", "host-a", "CREATED"},
		{"File", "Host-A ", "MODIFIED"},
		{" file", "", "CREATED"},
		{"FileScan", "\thost-c", "MODIFIED"},
		{"process", "  ", ""},
		{"process", "", "MODIFIED"},
		{"process", "", ""},
		{"\tfile", "host-a", "CREATED"},
	}
	base := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)
	for index, row := range rows {
		id := fmt.Sprintf("%016x", index+1)
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: base.Add(time.Duration(index) * time.Hour), TsPrecision: "second",
			TimeKind: row.timeKind, ObjectType: row.objectType, Title: id, Entity: id, RawObject: `{}`, Hostname: row.hostname,
		}); err != nil {
			t.Fatalf("Write(%s) error = %v", id, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	ctx := context.Background()
	for _, dimension := range []struct {
		name   string
		counts func(context.Context, []string) (map[string]int64, error)
		filter func(string) EventsFilter
	}{
		{"object type", engine.GetObjectTypeCountsContext, func(value string) EventsFilter { return EventsFilter{ObjectType: value} }},
		{"hostname", engine.GetHostnameCountsContext, func(value string) EventsFilter { return EventsFilter{Hostname: value} }},
		{"time kind", engine.GetTimeKindCountsContext, func(value string) EventsFilter { return EventsFilter{TimeKinds: []string{value}} }},
	} {
		t.Run(dimension.name, func(t *testing.T) {
			counts, err := dimension.counts(ctx, nil)
			if err != nil {
				t.Fatalf("counts error = %v", err)
			}
			var sum int64
			for _, value := range slices.Sorted(maps.Keys(counts)) {
				sum += counts[value]
				result, err := engine.GetEvents(dimension.filter(value))
				if err != nil {
					t.Fatalf("GetEvents(%q) error = %v", value, err)
				}
				if result.Total != counts[value] {
					t.Errorf("%q: counted %d, filtering by it lists %d", value, counts[value], result.Total)
				}
			}
			if sum != int64(len(rows)) {
				t.Errorf("counts add up to %d, want %d: %v", sum, len(rows), counts)
			}
		})
	}
}
