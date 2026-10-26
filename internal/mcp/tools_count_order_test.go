package mcp

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TestCountToolsListTiesInNameOrder checks that get_object_type_counts,
// get_time_kind_counts and list_tags list the highest count first and equal
// counts by name, in every call. Each fixture list has four names that tie.
func TestCountToolsListTiesInNameOrder(t *testing.T) {
	objectTypes := []string{"file", "file", "file", "zeta", "zeta", "alpha", "alpha", "Mid", "Mid", "beta", "beta"}
	timeKinds := []string{"MODIFIED", "MODIFIED", "MODIFIED", "CREATED", "CREATED", "CHANGED", "CHANGED", "BIRTH", "BIRTH", "ACCESSED", "ACCESSED"}
	base := time.Date(2026, 4, 1, 8, 0, 0, 0, time.UTC)
	events := make([]timeline.Event, 0, len(objectTypes))
	for index := range objectTypes {
		events = append(events, timeline.Event{
			EventID: fmt.Sprintf("%016x", 0x3000+index), ObjectID: fmt.Sprintf("object-%d", index),
			Ts: base.Add(time.Duration(index) * time.Minute), TsPrecision: "second", TimeKind: timeKinds[index],
			TimeBasis: timeline.TimeBasisArtifact, ObjectType: objectTypes[index], Title: fmt.Sprintf("event %d", index),
			Entity: fmt.Sprintf("entity-%d", index), RawObject: `{}`, RawReasons: `[]`, RawReferences: `null`,
			RawRecord: `{}`, RecordKind: "assessment",
		})
	}
	handler := newCountOrderHandler(t, events)
	for index, tag := range []string{"zulu", "ioc", "alpha", "ioc", "mike", "bravo"} {
		if err := handler.annotations.AddTag(events[index].EventID, tag, storage.AnnotationCategoryAgent); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		tool, list, name string
		want             [][2]any
	}{
		{"get_object_type_counts", "counts", "object_type", [][2]any{{"file", 3.0}, {"Mid", 2.0}, {"alpha", 2.0}, {"beta", 2.0}, {"zeta", 2.0}}},
		{"get_time_kind_counts", "counts", "time_kind", [][2]any{{"MODIFIED", 3.0}, {"ACCESSED", 2.0}, {"BIRTH", 2.0}, {"CHANGED", 2.0}, {"CREATED", 2.0}}},
		{"list_tags", "tags", "tag", [][2]any{{"ioc", 2.0}, {"alpha", 1.0}, {"bravo", 1.0}, {"mike", 1.0}, {"zulu", 1.0}}},
	}
	for _, test := range tests {
		t.Run(test.tool, func(t *testing.T) {
			// Map iteration order is random, so one call can match by chance.
			for call := 1; call <= 20; call++ {
				result := dispatchTool(t, handler, test.tool, nil)
				if result.IsError || result.RPCError != "" {
					t.Fatalf("%s failed: %#v", test.tool, result)
				}
				rows, _ := decodeJSONObject(t, result.Text)[test.list].([]any)
				got := make([][2]any, 0, len(rows))
				for _, row := range rows {
					fields, _ := row.(map[string]any)
					got = append(got, [2]any{fields[test.name], fields["count"]})
				}
				if !reflect.DeepEqual(got, test.want) {
					t.Fatalf("call %d: %s %s = %v, want %v", call, test.tool, test.list, got, test.want)
				}
			}
		})
	}
}

func newCountOrderHandler(t *testing.T, events []timeline.Event) *Handler {
	t.Helper()
	caseDir := filepath.Join(t.TempDir(), "case")
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	meta := &timeline.CaseMeta{
		CaseName: "count-order", SourceFile: "count-order.jsonl", ImportTime: events[0].Ts, ToolVersion: "test",
		InputLines: int64(len(events)), TimelineRows: int64(len(events)), SourceRecords: int64(len(events)),
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
