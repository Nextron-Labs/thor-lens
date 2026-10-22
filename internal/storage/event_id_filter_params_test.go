package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"sync"
	"testing"
	"time"

	duckdb "github.com/marcboeker/go-duckdb"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// widestStatement remembers the statement that was executed with the most
// bound parameters.
type widestStatement struct {
	mu    sync.Mutex
	count int
	query string
}

func (w *widestStatement) record(query string, count int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if count > w.count {
		w.count, w.query = count, query
	}
}

func (w *widestStatement) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.count, w.query = 0, ""
}

func (w *widestStatement) widest() (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.count, w.query
}

// recordingConnector wraps the DuckDB connector so that a test can see how many
// parameters every statement is executed with.
type recordingConnector struct {
	driver.Connector
	widest *widestStatement
}

func (c recordingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &recordingConn{Conn: conn, widest: c.widest}, nil
}

func (c recordingConnector) Close() error {
	if closer, ok := c.Connector.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

type recordingConn struct {
	driver.Conn
	widest *widestStatement
}

func (c *recordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.widest.record(query, len(args))
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *recordingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.widest.record(query, len(args))
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *recordingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *recordingConn) CheckNamedValue(value *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(value)
}

// openRecordingEngine opens an engine over caseDir whose connections report
// the number of parameters of every statement.
func openRecordingEngine(t *testing.T, caseDir string) (*DuckDBEngine, *widestStatement) {
	t.Helper()
	connector, err := duckdb.Driver{}.OpenConnector("")
	if err != nil {
		t.Fatalf("open DuckDB connector: %v", err)
	}
	widest := &widestStatement{}
	engine := &DuckDBEngine{
		db:      sql.OpenDB(recordingConnector{Connector: connector, widest: widest}),
		caseDir: caseDir,
	}
	engine.gate.generation = 1
	t.Cleanup(func() { _ = engine.Close() })
	if err := engine.createView(); err != nil {
		t.Fatalf("create events view: %v", err)
	}
	return engine, widest
}

// The DuckDB driver binds parameters in time quadratic in their number, which
// made event-ID filters over tens of thousands of annotated events take seconds
// per request. A statement that carries an ID list must therefore bind a handful
// of parameters, however long the list is.
func TestEventIDFilterBindsFewParametersWhateverTheListLength(t *testing.T) {
	const maxParameters = 32
	caseDir, events := writeParityEvents(t, 4000)
	engine, widest := openRecordingEngine(t, caseDir)
	ctx := context.Background()
	selected := events[:3000]
	filter := EventsFilter{EventIDs: parityIDs(selected)}
	anchor := selected[1500]

	for name, run := range map[string]func() error{
		"page": func() error {
			_, err := engine.GetEventsContext(ctx, EventsFilter{EventIDs: filter.EventIDs, Limit: 10})
			return err
		},
		"every selected event as one page": func() error {
			_, err := engine.GetEventsContext(ctx, EventsFilter{EventIDs: filter.EventIDs, Limit: len(selected)})
			return err
		},
		"page centered on an event": func() error {
			_, err := engine.GetEventsContext(ctx, EventsFilter{
				EventIDs: filter.EventIDs, Limit: 10, AnchorEventID: anchor.id, AnchorTimestamp: anchor.ts,
			})
			return err
		},
		"events hidden by the date range": func() error {
			_, err := engine.GetEventsContext(ctx, EventsFilter{
				EventIDs: filter.EventIDs, Limit: 10, Search: "title-", MinDate: anchor.ts.Format(time.RFC3339),
			})
			return err
		},
		"facet counts": func() error {
			_, err := engine.GetFilteredCountsWithFilterContext(ctx, filter)
			return err
		},
		"histogram": func() error {
			_, err := engine.GetBucketsWithFilterContext(ctx, "day", filter)
			return err
		},
		"histogram by type": func() error {
			_, err := engine.GetBucketsByTypeWithFilterContext(ctx, "day", filter)
			return err
		},
		"histogram by score": func() error {
			_, err := engine.GetBucketsByScoreWithFilterContext(ctx, "day", filter)
			return err
		},
		"existence check": func() error {
			_, err := engine.ExistingEventIDsContext(ctx, filter.EventIDs)
			return err
		},
		"population analysis": func() error {
			_, err := engine.AnalyzePopulationContext(ctx, PopulationQuery{
				Filter: filter,
				Meta:   &timeline.IngestionMeta{Lifecycle: "open"},
				Limits: PopulationLimits{HostSummaries: 10, DistributionValues: 10, RepresentativeSamples: 5},
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			widest.reset()
			if err := run(); err != nil {
				t.Fatalf("query error = %v", err)
			}
			if count, query := widest.widest(); count > maxParameters {
				t.Fatalf("a statement bound %d parameters for a list of %d event IDs (at most %d expected): %.100q",
					count, len(selected), maxParameters, query)
			}
		})
	}
}
