package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/marcboeker/go-duckdb"
)

// eventPageEngine opens a case for the event list's paging: rows inside and
// outside the Timeline's default window, an untimed row, equal times and
// equal scores. Every row but d and k mentions powershell somewhere.
func eventPageEngine(t *testing.T) *DuckDBEngine {
	t.Helper()
	at := func(value string) time.Time {
		ts, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	event := func(id, ts, title, entity, rawObject string, score int) timeline.Event {
		return timeline.Event{
			EventID: id, ObjectID: id, Ts: at(ts), TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: "file", Title: title, Entity: entity, RawObject: rawObject, Score: score,
		}
	}
	untimed := event("h", "2024-01-01T00:00:00Z", "PowerShell history", "ConsoleHost_history.txt", `{"type":"file"}`, 70)
	untimed.Ts, untimed.TsPrecision, untimed.TimeKind = timeline.UntimedTimestamp(), timeline.UntimedTsPrecision, timeline.UntimedTimeKind
	observed := event("g", "2024-04-10T00:00:00Z", "Prefetch", "POWERSHELL.EXE-1.pf", `{"type":"file"}`, 0)
	observedAt := at("2024-06-01T00:00:00Z")
	observed.ObservedAt = &observedAt
	return operationsHostTestEngine(t, []timeline.Event{
		event("a", "1999-06-01T00:00:00Z", "powershell early", "old.ps1", `{"type":"file"}`, 40),
		event("b", "2024-03-01T12:00:00Z", "powershell -enc", "cmd.exe", `{"type":"file"}`, 80),
		event("c", "2024-03-01T12:00:00Z", "Scheduled task", "task.xml", `{"command":"powershell.exe -nop"}`, 0),
		event("d", "2024-03-01T12:05:00Z", "Service", "svc.exe", `{"type":"file"}`, 90),
		event("e", "2024-03-02T08:00:00Z", "Script", `C:\scripts\powershell_profile.ps1`, `{"type":"file"}`, 55),
		event("f", "2024-04-10T00:00:00Z", "PowerShell module", "module.psm1", `{"type":"file"}`, 80),
		observed,
		untimed,
		event("i", "2030-01-01T00:00:00Z", "powershell future", "future.ps1", `{"type":"file"}`, 20),
		event("j", "2024-05-01T00:00:00Z", "powershell transcript", "transcript.txt", `{"type":"file"}`, 10),
		event("k", "2024-05-01T00:00:00Z", "Notes", "notes.txt", `{"type":"file"}`, 0),
	})
}

// eventPageWindow is the filter the Timeline sends for its list: the
// configured window with untimed rows and a search.
func eventPageWindow(search string) EventsFilter {
	return EventsFilter{
		MinDate:        "2000-01-01T00:00:00Z",
		MaxDate:        "2026-11-25T00:00:00Z",
		IncludeUntimed: true,
		Search:         search,
		SortBy:         "timestamp",
	}
}

// The answers of the event list, pinned before its query changed: the rows
// and their order, the total, the offset, whether more follow, and the
// matching rows the time window hides.
func TestEventPagesKeepTheirAnswers(t *testing.T) {
	engine := eventPageEngine(t)
	anchor := func(f EventsFilter, id, ts string, untimed bool) EventsFilter {
		f.AnchorEventID = id
		f.AnchorUntimed = untimed
		f.AnchorTimestamp, _ = time.Parse(time.RFC3339, ts)
		if untimed {
			f.AnchorTimestamp = timeline.UntimedTimestamp()
		}
		return f
	}
	page := func(f EventsFilter, limit, offset int) EventsFilter {
		f.Limit, f.Offset = limit, offset
		return f
	}
	sorted := func(f EventsFilter, by string, descending bool) EventsFilter {
		f.SortBy, f.SortDescending = by, descending
		return f
	}
	search := eventPageWindow("powershell")
	tests := []struct {
		name    string
		filter  EventsFilter
		want    []string
		total   int64
		offset  int
		hasMore bool
		hidden  int64
	}{
		{"first page", page(search, 3, 0), []string{"b", "c", "e"}, 7, 0, true, 3},
		{"second page", page(search, 3, 3), []string{"f", "g", "j"}, 7, 3, true, 3},
		{"third page", page(search, 3, 6), []string{"h"}, 7, 6, false, 3},
		// A page past the end has no row to carry the total.
		{"past the end", page(search, 3, 9), []string{}, 0, 9, false, 3},
		{"newest first", page(sorted(search, "timestamp", true), 3, 0), []string{"j", "f", "g"}, 7, 0, true, 3},
		{"highest score first", page(sorted(search, "score", true), 4, 0), []string{"f", "b", "h", "e"}, 7, 0, true, 3},
		{"lowest score first", page(sorted(search, "score", false), 4, 0), []string{"c", "g", "j", "e"}, 7, 0, true, 3},
		{"observed first", page(sorted(search, "observation", false), 3, 0), []string{"g", "b", "c"}, 7, 0, true, 3},
		{"anchored on a timed row", page(anchor(search, "g", "2024-04-10T00:00:00Z", false), 3, 0), []string{"f", "g", "j"}, 7, 3, true, 3},
		{"anchored on the untimed row", page(anchor(search, "h", "", true), 2, 0), []string{"j", "h"}, 7, 5, false, 3},
		{"anchored near the start", page(anchor(search, "b", "2024-03-01T12:00:00Z", false), 3, 0), []string{"b", "c", "e"}, 7, 0, true, 3},
		// The selected-event check of the event list: one row, its month.
		{"selected event", EventsFilter{
			MinDate: search.MinDate, MaxDate: search.MaxDate, IncludeUntimed: true, Search: "powershell",
			EventIDs: []string{"g"}, PartitionMonth: "2024-04-10T00:00:00Z", Limit: 1,
		}, []string{"g"}, 1, 0, false, 0},
		{"only hidden matches", page(eventPageWindow("powershell early"), 3, 0), []string{}, 0, 0, false, 1},
		{"no search", page(eventPageWindow(""), 4, 0), []string{"b", "c", "d", "e"}, 9, 0, true, 0},
		{"no search, last page", page(eventPageWindow(""), 4, 8), []string{"h"}, 9, 8, false, 0},
		{"brushed range", page(func() EventsFilter {
			f := search
			f.From, f.To, f.IncludeUntimed = "2024-03-01T00:00:00Z", "2024-03-31T23:59:59Z", false
			return f
		}(), 5, 0), []string{"b", "c", "e"}, 3, 0, false, 3},
		{"with an exclusion", page(func() EventsFilter {
			f := search
			f.ExclusionPatterns = []string{"transcript"}
			return f
		}(), 10, 0), []string{"b", "c", "e", "f", "g", "h"}, 6, 0, false, 3},
		{"discovery", page(sorted(search, "discovery", false), 3, 0), []string{"f", "b", "h"}, 7, 0, true, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEventsContext(context.Background(), test.filter)
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			got := eventIDsOf(result.Events)
			if !slices.Equal(got, test.want) || result.Total != test.total || result.Offset != test.offset ||
				result.HasMore != test.hasMore || result.HiddenByTimeRange != test.hidden {
				t.Errorf("events %v, total %d, offset %d, has_more %t, hidden %d; want %v, %d, %d, %t, %d",
					got, result.Total, result.Offset, result.HasMore, result.HiddenByTimeRange,
					test.want, test.total, test.offset, test.hasMore, test.hidden)
			}
		})
	}
}

// countingConnector counts the statements that search the events: their
// SQL compares object_id with the search pattern.
type countingConnector struct {
	*duckdb.Connector
	searches *atomic.Int64
}

func (c countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return countingConn{Conn: conn, searches: c.searches}, nil
}

type countingConn struct {
	driver.Conn
	searches *atomic.Int64
}

func (c countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "object_id ILIKE") {
		c.searches.Add(1)
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c countingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c countingConn) CheckNamedValue(value *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(value)
}

// countSearches makes engine count the statements that run a search.
func countSearches(t *testing.T, engine *DuckDBEngine) *atomic.Int64 {
	t.Helper()
	connector, err := duckdb.NewConnector("", nil)
	if err != nil {
		t.Fatal(err)
	}
	searches := &atomic.Int64{}
	_ = engine.db.Close()
	engine.db = sql.OpenDB(countingConnector{Connector: connector, searches: searches})
	if err := engine.createView(); err != nil {
		t.Fatal(err)
	}
	return searches
}

// A search reads the events once per request: its page, its total, the
// position of a selected row and the rows the time window hides come from
// that one pass. The Timeline's anchored load also checks the selected row,
// in its month only.
func TestEventPageSearchesTheEventsOnce(t *testing.T) {
	engine := eventPageEngine(t)
	searches := countSearches(t, engine)
	search := eventPageWindow("powershell")
	search.Limit = 3
	anchored := search
	anchored.AnchorEventID = "g"
	anchored.AnchorTimestamp = time.Date(2024, 4, 10, 0, 0, 0, 0, time.UTC)
	selected := search
	selected.EventIDs, selected.PartitionMonth, selected.Limit = []string{"g"}, "2024-04-10T00:00:00Z", 1
	emptyPage := search
	emptyPage.Offset = 9

	for _, test := range []struct {
		name   string
		filter EventsFilter
		want   int64
	}{
		{"a page", search, 1},
		{"a page anchored on a selected row", anchored, 1},
		{"the selected-row check", selected, 1},
		// No row carries the hidden count: it is counted on its own.
		{"a page past the end", emptyPage, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			searches.Store(0)
			if _, err := engine.GetEventsContext(context.Background(), test.filter); err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if got := searches.Load(); got != test.want {
				t.Errorf("%d statements searched the events, want %d", got, test.want)
			}
		})
	}
}
