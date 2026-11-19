package storage

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// A search within some events matches what the event list's search matches
// among them, with few IDs and with packed ones.
func TestSearchEventIDsMatchesTheEventListSearch(t *testing.T) {
	engine, events := writeParityCase(t, 600)
	for _, size := range []int{12, 300} {
		scope := parityIDs(events[:size])
		for _, search := range []string{"title-0001", "OBJECT-0000", "host-b", "no such text"} {
			t.Run(fmt.Sprintf("%d/%s", size, search), func(t *testing.T) {
				matched, err := engine.SearchEventIDsContext(context.Background(), scope, search)
				if err != nil {
					t.Fatal(err)
				}
				listed, err := engine.GetEvents(EventsFilter{EventIDs: scope, Search: search, Limit: 1000})
				if err != nil {
					t.Fatal(err)
				}
				want := make([]string, 0, len(listed.Events))
				for _, event := range listed.Events {
					want = append(want, event.EventID)
				}
				slices.Sort(matched)
				slices.Sort(want)
				if !slices.Equal(matched, want) {
					t.Fatalf("SearchEventIDsContext = %v, want the event list's %v", matched, want)
				}
			})
		}
	}
}
