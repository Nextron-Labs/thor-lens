package storage

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func newQueryContextTestEngine(t *testing.T) (*DuckDBEngine, timeline.Event) {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	event := timeline.Event{
		EventID: "context-event", ObjectID: "context-object",
		Ts: time.Date(2026, 8, 23, 3, 0, 0, 0, time.UTC), TsPrecision: "second",
		TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisOccurrence,
		ObjectType: "file", Title: "evil.exe", Entity: `C:\Temp\evil.exe`,
		RawObject: `{"type":"file","path":"C:\\Temp\\evil.exe"}`, Score: 80,
	}
	if err := writer.Write(event); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, event
}

// TestContextQueriesStopOnCancelledContext covers the context-aware variants
// that request-bound callers use, and checks that the context-free signatures
// still return the same data.
func TestContextQueriesStopOnCancelledContext(t *testing.T) {
	engine, event := newQueryContextTestEngine(t)
	center := event.Ts
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	queries := []struct {
		name   string
		run    func(ctx context.Context) (any, error)
		legacy func() (any, error)
	}{
		{"GetSchemaContext",
			func(ctx context.Context) (any, error) { return engine.GetSchemaContext(ctx) },
			func() (any, error) { return engine.GetSchema() }},
		{"GetTopEntitiesContext",
			func(ctx context.Context) (any, error) { return engine.GetTopEntitiesContext(ctx, "file", 0, 5, nil) },
			func() (any, error) { return engine.GetTopEntities("file", 0, 5) }},
		{"GetObjectTypeCountsContext",
			func(ctx context.Context) (any, error) { return engine.GetObjectTypeCountsContext(ctx, nil) },
			func() (any, error) { return engine.GetObjectTypeCounts() }},
		{"GetTimeKindCountsContext",
			func(ctx context.Context) (any, error) { return engine.GetTimeKindCountsContext(ctx, nil) },
			func() (any, error) { return engine.GetTimeKindCounts() }},
		{"GetHostnameCountsContext",
			func(ctx context.Context) (any, error) { return engine.GetHostnameCountsContext(ctx, nil) },
			func() (any, error) { return engine.GetHostnameCounts() }},
		{"GetEventDetailContext",
			func(ctx context.Context) (any, error) { return engine.GetEventDetailContext(ctx, event.EventID) },
			func() (any, error) { return engine.GetEventDetail(event.EventID) }},
		{"EventExistsContext",
			func(ctx context.Context) (any, error) { return engine.EventExistsContext(ctx, event.EventID) },
			func() (any, error) { return engine.EventExists(event.EventID) }},
		{"GetEventsAroundTimeContext",
			func(ctx context.Context) (any, error) {
				return engine.GetEventsAroundTimeContext(ctx, center, center.Add(-time.Minute), center.Add(time.Minute), "", 5)
			},
			func() (any, error) {
				return engine.GetEventsAroundTime(center, center.Add(-time.Minute), center.Add(time.Minute), "", 5)
			}},
		{"GetEventsMatchingReferenceIDsForCorrelationContext",
			func(ctx context.Context) (any, error) {
				return engine.GetEventsMatchingReferenceIDsForCorrelationContext(ctx, []string{event.ObjectID}, 5)
			},
			func() (any, error) {
				return engine.GetEventsMatchingReferenceIDsForCorrelation([]string{event.ObjectID}, 5)
			}},
		{"GetEventsReferencingIDsForCorrelationContext",
			func(ctx context.Context) (any, error) {
				return engine.GetEventsReferencingIDsForCorrelationContext(ctx, []string{event.ObjectID}, 5)
			},
			func() (any, error) { return engine.GetEventsReferencingIDsForCorrelation([]string{event.ObjectID}, 5) }},
		{"GetLogLineNeighborhoodContext",
			func(ctx context.Context) (any, error) {
				return engine.GetLogLineNeighborhoodContext(ctx, event.EventID, 5, 5, false)
			},
			func() (any, error) { return engine.GetLogLineNeighborhood(event.EventID, 5, 5, false) }},
	}
	for _, query := range queries {
		t.Run(query.name, func(t *testing.T) {
			if _, err := query.run(cancelled); !errors.Is(err, context.Canceled) {
				t.Fatalf("%s with a cancelled context error = %v, want context.Canceled", query.name, err)
			}
			got, gotErr := query.run(context.Background())
			want, wantErr := query.legacy()
			if (gotErr == nil) != (wantErr == nil) || (gotErr != nil && gotErr.Error() != wantErr.Error()) {
				t.Fatalf("%s error = %v, legacy signature error = %v", query.name, gotErr, wantErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s = %#v, legacy signature = %#v", query.name, got, want)
			}
		})
	}
}
