package storage

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// An event ID and a scan ID are found as a whole, in any case, and never by
// a part: the IDs are random, so a part would match rows by chance.
func TestSearchMatchesCompleteEventAndScanIDs(t *testing.T) {
	base := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	event := func(offset int, id, scanID, entity string) timeline.Event {
		return timeline.Event{
			EventID: id, ObjectID: "File:" + entity,
			Ts:          base.Add(time.Duration(offset) * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: "file", Title: "file", Entity: entity,
			RawObject: `{"type":"file","path":"` + entity + `"}`, ScanID: scanID,
		}
	}
	engine := operationsHostTestEngine(t, []timeline.Event{
		event(0, "027415e06d181d97", "S-YZ3bPFGxdPe", "a.txt"),
		event(1, "d8886e05c9344688", "S-YZ3bPFGxdPe", "b.txt"),
		event(2, "16f67d61533f3ce0", "S-4tQw9LmZx2B", "c.txt"),
		// An audit trail has no scan ID; its events hold the text 4688
		// and the other scan's ID only where the search reads parts.
		event(3, "aaaaaaaaaaaaaaa1", "", "event-4688.txt"),
		event(4, "aaaaaaaaaaaaaaa2", "", "scan S-4tQw9LmZx2B.log"),
	})
	ctx := context.Background()
	all, err := engine.GetEventsContext(ctx, EventsFilter{Limit: 100})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	scope := eventIDsOf(all.Events)
	tests := []struct {
		search string
		want   []string
	}{
		{"027415e06d181d97", []string{"027415e06d181d97"}},
		{"027415E06D181D97", []string{"027415e06d181d97"}},
		{"S-YZ3bPFGxdPe", []string{"027415e06d181d97", "d8886e05c9344688"}},
		{"s-yz3bpfgxdpe", []string{"027415e06d181d97", "d8886e05c9344688"}},
		// The whole scan ID, and the event that names it in its path.
		{"S-4tQw9LmZx2B", []string{"16f67d61533f3ce0", "aaaaaaaaaaaaaaa2"}},
		// Parts of an ID find nothing by themselves.
		{"4688", []string{"aaaaaaaaaaaaaaa1"}},
		{"027415e06d18", nil},
		{"YZ3bPFG", nil},
	}
	for _, test := range tests {
		t.Run(test.search, func(t *testing.T) {
			result, err := engine.GetEventsContext(ctx, EventsFilter{Search: test.search, Limit: 100})
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if got := sortedIDs(result.Events); !slices.Equal(got, test.want) || result.Total != int64(len(test.want)) {
				t.Fatalf("events = %v (total %d), want %v", got, result.Total, test.want)
			}
			matched, err := engine.SearchEventIDsContext(ctx, scope, test.search)
			if err != nil {
				t.Fatalf("SearchEventIDsContext() error = %v", err)
			}
			slices.Sort(matched)
			if !slices.Equal(matched, test.want) {
				t.Errorf("SearchEventIDsContext() = %v, want %v", matched, test.want)
			}
		})
	}
}
