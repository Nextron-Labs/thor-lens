package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// statementCountingContext counts how often a call asks for its Done channel.
// database/sql and go-duckdb ask a fixed number of times for each DuckDB
// statement, so the count grows with the number of statements a call runs.
// Done returns nil, as for a context that is never cancelled, so neither
// starts a watcher goroutine that would ask at an unpredictable time.
type statementCountingContext struct {
	context.Context
	calls atomic.Int64
}

func (c *statementCountingContext) Done() <-chan struct{} {
	c.calls.Add(1)
	return nil
}

// fileEventIDs imports count small file events and returns their IDs in
// fixture order.
func fileEventIDs(t *testing.T, count int) (*Handler, []string) {
	t.Helper()
	handler := newContractHandlerFromContent(t, strings.Join(largeRowAuditTrailLines(count, 8), "\n")+"\n", "")
	ids := make([]string, count)
	for index := range ids {
		ids[index] = eventIDForObject(t, handler, "file:"+largeRowPath(index, 8))
	}
	return handler, ids
}

type eventsByIDsResult struct {
	Events   []EventDetailResponse `json:"events"`
	Count    int                   `json:"count"`
	NotFound []string              `json:"not_found"`
}

// get_events_by_ids answers in the order the IDs were asked for and lists each
// event and each missing ID once, however often the request repeats it.
func TestGetEventsByIDsDedupesAndKeepsOrder(t *testing.T) {
	handler, ids := fileEventIDs(t, 3)
	a, b, c := ids[0], ids[1], ids[2]
	const missing = "0000000000000000" // well-formed, matches no event

	result := dispatchTool(t, handler, "get_events_by_ids", map[string]any{"event_ids": []any{c, a, missing, c, b, a, missing}})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_events_by_ids failed: %.300q", result.Text)
	}
	var got eventsByIDsResult
	if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
		t.Fatalf("decode %q: %v", result.Text, err)
	}
	returned := make([]string, 0, len(got.Events))
	for _, event := range got.Events {
		returned = append(returned, event.EventID)
		if event.RawObject == "" || event.ObjectID == "" {
			t.Errorf("event %s lacks its detail: %#v", event.EventID, event)
		}
	}
	if want := []string{c, a, b}; !slices.Equal(returned, want) {
		t.Errorf("events = %v, want %v (request order, each event once)", returned, want)
	}
	if got.Count != 3 {
		t.Errorf("count = %d, want 3", got.Count)
	}
	if want := []string{missing}; !slices.Equal(got.NotFound, want) {
		t.Errorf("not_found = %v, want %v", got.NotFound, want)
	}
}

// One get_events_by_ids call reads its events in one query, however many IDs
// it names. Reading them one by one costs a full scan per ID: 50 IDs took
// about 5 s on a case with two million events. The handler is called directly
// because the dispatcher gives each call its own cancellable context, whose
// Done channel the counter cannot see.
func TestGetEventsByIDsReadsTheEventsInOneQuery(t *testing.T) {
	handler, ids := fileEventIDs(t, 20)
	contextChecks := func(eventIDs []string) int64 {
		t.Helper()
		requested := make([]any, 0, len(eventIDs))
		for _, id := range eventIDs {
			requested = append(requested, id)
		}
		counting := &statementCountingContext{Context: context.Background()}
		ctx, release := leasedContext(t, handler, counting)
		defer release()
		result, err := handler.handleGetEventsByIDs(ctx, callArgs(map[string]any{"event_ids": requested}))
		if mustCall(t, result, err).IsError {
			t.Fatalf("get_events_by_ids %v failed: %#v", eventIDs, result.Content)
		}
		return counting.calls.Load()
	}

	single := contextChecks(ids[:1])
	if single == 0 {
		t.Fatal("get_events_by_ids ran no DuckDB statement for one event ID")
	}
	requested := append(slices.Clone(ids), "0000000000000000", ids[0])
	if many := contextChecks(requested); many != single {
		t.Errorf("get_events_by_ids with %d event IDs made %d context checks, with one ID %d: it reads the events once per ID",
			len(requested), many, single)
	}
}
