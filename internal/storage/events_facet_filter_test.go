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

type facetEvent struct {
	id         string
	ts         time.Time
	objectType string
	timeKind   string
	hostname   string
}

// writeFacetCase writes one event for every combination of three object types,
// three time kinds (one of them empty) and three hostnames (one of them empty),
// an hour apart, and opens an engine over them.
func writeFacetCase(t *testing.T) (*DuckDBEngine, []facetEvent) {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	objectTypes := []string{"file", "process", "registry"}
	timeKinds := []string{"MODIFIED", "CREATED", ""}
	hostnames := []string{"host-a", "host-b", ""}
	base := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)
	var events []facetEvent
	for i := 0; i < 27; i++ {
		event := facetEvent{
			ts:         base.Add(time.Duration(i) * time.Hour),
			objectType: objectTypes[i%3],
			timeKind:   timeKinds[(i/3)%3],
			hostname:   hostnames[i/9],
		}
		objectID := fmt.Sprintf("object-%02d", i)
		event.id = timeline.GenerateEventID("facets", objectID, event.objectType, event.timeKind, event.ts)
		events = append(events, event)
		if err := writer.Write(timeline.Event{
			EventID:     event.id,
			ObjectID:    objectID,
			Ts:          event.ts,
			TsPrecision: "second",
			TimeKind:    event.timeKind,
			ObjectType:  event.objectType,
			Title:       fmt.Sprintf("title-%02d", i),
			Entity:      objectID,
			Hostname:    event.hostname,
		}); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, events
}

// The event list and the count of events hidden by the global date range both
// build their own IN lists for the multi-value facet filters.
func TestGetEventsAppliesMultiValueFacetFilters(t *testing.T) {
	engine, events := writeFacetCase(t)
	minDate := events[13].ts

	for _, test := range []struct {
		name   string
		filter EventsFilter
		keep   func(facetEvent) bool
	}{
		{
			name:   "object types included",
			filter: EventsFilter{ObjectTypes: []string{" File ", "process"}, ObjectTypeMode: "include"},
			keep:   func(e facetEvent) bool { return e.objectType == "file" || e.objectType == "process" },
		},
		{
			name:   "object types excluded",
			filter: EventsFilter{ObjectTypes: []string{"FILE", "process"}, ObjectTypeMode: "Exclude"},
			keep:   func(e facetEvent) bool { return e.objectType == "registry" },
		},
		{
			name:   "time kinds included",
			filter: EventsFilter{TimeKinds: []string{"MODIFIED", "(empty)"}},
			keep:   func(e facetEvent) bool { return e.timeKind == "MODIFIED" || e.timeKind == "" },
		},
		{
			name:   "time kinds excluded",
			filter: EventsFilter{TimeKinds: []string{"CREATED", "(empty)"}, TimeKindMode: "exclude"},
			keep:   func(e facetEvent) bool { return e.timeKind == "MODIFIED" },
		},
		{
			name:   "hostnames",
			filter: EventsFilter{Hostnames: []string{"host-a", "(unknown)"}},
			keep:   func(e facetEvent) bool { return e.hostname == "host-a" || e.hostname == "" },
		},
		{
			name: "all three together",
			filter: EventsFilter{
				ObjectTypes: []string{"file"}, TimeKinds: []string{"CREATED"}, TimeKindMode: "exclude",
				Hostnames: []string{"host-b", "(unknown)"},
			},
			keep: func(e facetEvent) bool {
				return e.objectType == "file" && e.timeKind != "CREATED" && (e.hostname == "host-b" || e.hostname == "")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wantIDs []string
			var wantVisible, wantHidden int64
			for _, event := range events {
				if !test.keep(event) {
					continue
				}
				wantIDs = append(wantIDs, event.id)
				if event.ts.Before(minDate) {
					wantHidden++
				} else {
					wantVisible++
				}
			}
			if wantVisible == 0 || wantHidden == 0 || len(wantIDs) == len(events) {
				t.Fatalf("fixture does not exercise the filter: visible=%d hidden=%d of %d", wantVisible, wantHidden, len(events))
			}

			filter := test.filter
			filter.Limit = len(events)
			result, err := engine.GetEventsContext(context.Background(), filter)
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			var gotIDs []string
			for _, event := range result.Events {
				gotIDs = append(gotIDs, event.EventID)
			}
			if !slices.Equal(gotIDs, wantIDs) || result.Total != int64(len(wantIDs)) {
				t.Fatalf("events = %d (total %d), want %d matching events", len(gotIDs), result.Total, len(wantIDs))
			}

			filter.Search = "title"
			filter.MinDate = minDate.Format(time.RFC3339)
			result, err = engine.GetEventsContext(context.Background(), filter)
			if err != nil {
				t.Fatalf("GetEventsContext(search, min date) error = %v", err)
			}
			if result.Total != wantVisible || result.HiddenByTimeRange != wantHidden {
				t.Fatalf("total = %d, hidden = %d, want total %d, hidden %d", result.Total, result.HiddenByTimeRange, wantVisible, wantHidden)
			}
		})
	}
}
