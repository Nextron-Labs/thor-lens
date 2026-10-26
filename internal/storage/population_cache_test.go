package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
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

var populationCacheBase = time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)

// newPopulationCacheEngine opens a case with a tracked scan (two timeline rows
// of one source record), an event-only scan and a row without a scan identity.
func newPopulationCacheEngine(t *testing.T) (*DuckDBEngine, string) {
	t.Helper()
	caseDir := t.TempDir()
	writePopulationCacheEvents(t, caseDir,
		populationTestEvent("tracked-one", "tracked", populationCacheBase, "CREATED", "HOST-A", "scan-a", "a.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Temp\\tracked.exe"}`),
		populationTestEvent("tracked-two", "tracked", populationCacheBase.Add(time.Minute), "MODIFIED", "HOST-A", "scan-a", "a.jsonl", 1, 90, `[{"signature":{"score":90}}]`, `{"type":"file","path":"C:\\Temp\\tracked.exe"}`),
		populationTestEvent("event-only", "event-only", populationCacheBase.Add(2*time.Minute), "MODIFIED", "HOST-B", "scan-b", "b.jsonl", 1, 40, `[]`, `{"type":"file","path":"C:\\Temp\\event-only.exe"}`),
		populationTestEvent("unidentified", "unidentified", populationCacheBase.Add(3*time.Minute), "MODIFIED", "HOST-C", "", "c.jsonl", 1, 20, `[]`, `{"type":"file","path":"C:\\Temp\\unidentified.exe"}`),
	)
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, caseDir
}

// writePopulationCacheEvents adds a Parquet part with events to the case, as
// a live publication does.
func writePopulationCacheEvents(t *testing.T, caseDir string, events ...timeline.Event) {
	t.Helper()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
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
}

func publishedPopulationCacheEvent() timeline.Event {
	return populationTestEvent("published", "published", populationCacheBase.Add(4*time.Minute), "MODIFIED", "HOST-D", "scan-d", "d.jsonl", 1, 30, `[]`, `{"type":"file","path":"C:\\Temp\\published.exe"}`)
}

func receivingPopulationCacheMeta() *timeline.IngestionMeta {
	return &timeline.IngestionMeta{Lifecycle: "open", Scans: []timeline.IngestionScanMeta{{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a", Records: 1}}}}
}

// populationCacheScans summarizes a scan list: the metadata-backed fields and
// the evidence-backed counts of each scan, and the rows without a scan.
func populationCacheScans(list *PopulationScanList) []string {
	scans := make([]string, 0, len(list.Scans)+1)
	for _, scan := range list.Scans {
		scans = append(scans, fmt.Sprintf("%s/%s tracked=%t state=%s received=%d rows=%d records=%d",
			scan.Hostname, scan.ScanID, scan.Tracked, scan.ScanState, scan.ReceivedRecords, scan.QueryableTimelineRows, scan.QueryableSourceRecords))
	}
	return append(scans, fmt.Sprintf("without scan identity: rows=%d records=%d",
		list.Unattributed.TimelineRowsWithoutScanIdentity, list.Unattributed.SourceRecordsWithoutScanIdentity))
}

var receivingPopulationCacheScans = []string{
	"HOST-A/scan-a tracked=true state=receiving received=1 rows=2 records=1",
	"HOST-B/scan-b tracked=false state=unknown received=0 rows=1 records=1",
	"without scan identity: rows=1 records=1",
}

func requirePopulationCacheScans(t *testing.T, list *PopulationScanList, want []string) {
	t.Helper()
	if got := populationCacheScans(list); !slices.Equal(got, want) {
		t.Fatalf("scan list = %q, want %q", got, want)
	}
}

// TestListPopulationScansQueriesEvidenceOncePerGeneration pins that scan lists
// of one query generation share its evidence aggregates. Both scan the whole
// events view, about a second on two million rows, and population_context
// adds a scan list to most MCP aggregate tools.
func TestListPopulationScansQueriesEvidenceOncePerGeneration(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()

	first := &statementCountingContext{Context: context.Background()}
	list, err := engine.ListPopulationScansContext(first, meta, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.calls.Load() == 0 {
		t.Fatal("the first scan list ran no DuckDB statement")
	}
	requirePopulationCacheScans(t, list, receivingPopulationCacheScans)

	second := &statementCountingContext{Context: context.Background()}
	list, err = engine.ListPopulationScansContext(second, meta, 0)
	if err != nil {
		t.Fatal(err)
	}
	if calls := second.calls.Load(); calls != 0 {
		t.Fatalf("the second scan list of generation 1 made %d context checks, want 0: it queried the events view again", calls)
	}
	requirePopulationCacheScans(t, list, receivingPopulationCacheScans)
}

// TestListPopulationScansRequeriesEvidenceAfterPublication pins that a
// publication, which advances the query generation, makes the next scan list
// read the published evidence.
func TestListPopulationScansRequeriesEvidenceAfterPublication(t *testing.T) {
	engine, caseDir := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	list, err := engine.ListPopulationScansContext(context.Background(), meta, 0)
	if err != nil {
		t.Fatal(err)
	}
	requirePopulationCacheScans(t, list, receivingPopulationCacheScans)

	generation, err := engine.CommitQueryGeneration(func() error {
		writePopulationCacheEvents(t, caseDir, publishedPopulationCacheEvent())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err = engine.ListPopulationScansContext(context.Background(), meta, generation)
	if err != nil {
		t.Fatal(err)
	}
	if list.DataVersion != generation {
		t.Fatalf("data version = %d, want %d", list.DataVersion, generation)
	}
	requirePopulationCacheScans(t, list, []string{
		"HOST-A/scan-a tracked=true state=receiving received=1 rows=2 records=1",
		"HOST-B/scan-b tracked=false state=unknown received=0 rows=1 records=1",
		"HOST-D/scan-d tracked=false state=unknown received=0 rows=1 records=1",
		"without scan identity: rows=1 records=1",
	})
}

// TestListPopulationScansMergesFreshMetadataIntoSharedEvidence pins that only
// the evidence aggregates are shared: meta.json can change without a new
// generation, so each scan list reads the metadata it is given.
func TestListPopulationScansMergesFreshMetadataIntoSharedEvidence(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	list, err := engine.ListPopulationScansContext(context.Background(), receivingPopulationCacheMeta(), 0)
	if err != nil {
		t.Fatal(err)
	}
	requirePopulationCacheScans(t, list, receivingPopulationCacheScans)

	finished := &timeline.IngestionMeta{Lifecycle: "open", Scans: []timeline.IngestionScanMeta{
		{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a", FinishObserved: true, Records: 1}, PopulationEligible: true},
		{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-E", ScanID: "scan-e", Records: 3}},
	}}
	list, err = engine.ListPopulationScansContext(context.Background(), finished, 1)
	if err != nil {
		t.Fatal(err)
	}
	requirePopulationCacheScans(t, list, []string{
		"HOST-A/scan-a tracked=true state=complete received=1 rows=2 records=1",
		"HOST-B/scan-b tracked=false state=unknown received=0 rows=1 records=1",
		"HOST-E/scan-e tracked=true state=receiving received=3 rows=0 records=0",
		"without scan identity: rows=1 records=1",
	})
}

// TestListPopulationScansDoesNotKeepAFailedEvidenceQuery pins that a failed
// evidence query, here one of a cancelled tool call, leaves nothing behind
// for the next call of the same generation.
func TestListPopulationScansDoesNotKeepAFailedEvidenceQuery(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := engine.ListPopulationScansContext(cancelled, meta, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan list with a cancelled context: error = %v, want context.Canceled", err)
	}

	counting := &statementCountingContext{Context: context.Background()}
	list, err := engine.ListPopulationScansContext(counting, meta, 0)
	if err != nil {
		t.Fatalf("scan list after a failed one: %v", err)
	}
	if counting.calls.Load() == 0 {
		t.Fatal("the scan list after a failed one ran no DuckDB statement")
	}
	requirePopulationCacheScans(t, list, receivingPopulationCacheScans)
}

// TestListPopulationScansInAPublicationSeesItsEvidence pins that a scan list
// on the lease a publication callback borrows reads the events view itself:
// the callback may already have changed the evidence while the generation
// still has its old number.
func TestListPopulationScansInAPublicationSeesItsEvidence(t *testing.T) {
	engine, caseDir := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	if _, err := engine.ListPopulationScansContext(context.Background(), meta, 0); err != nil {
		t.Fatal(err)
	}

	var inside *PopulationScanList
	if _, err := engine.CommitQueryGenerationWithLease(func(lease *QueryGenerationLease) error {
		writePopulationCacheEvents(t, caseDir, publishedPopulationCacheEvent())
		var err error
		inside, err = engine.ListPopulationScansWithLeaseContext(context.Background(), lease, meta)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	requirePopulationCacheScans(t, inside, []string{
		"HOST-A/scan-a tracked=true state=receiving received=1 rows=2 records=1",
		"HOST-B/scan-b tracked=false state=unknown received=0 rows=1 records=1",
		"HOST-D/scan-d tracked=false state=unknown received=0 rows=1 records=1",
		"without scan identity: rows=1 records=1",
	})
}

// TestClosedEngineListsNoPopulationScans pins that a closed engine answers a
// scan list as it answers any other query: with an error, not from the
// evidence an earlier list shared.
func TestClosedEngineListsNoPopulationScans(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	if _, err := engine.ListPopulationScansContext(context.Background(), meta, 0); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if list, err := engine.ListPopulationScansContext(context.Background(), meta, 0); err == nil {
		t.Fatalf("closed engine listed scans %q", populationCacheScans(list))
	}
}

// TestConcurrentScanListsShareOneEvidenceQuery pins that concurrent callers of
// one generation wait for one evidence query rather than each scanning the
// events view. CI runs it under -race.
func TestConcurrentScanListsShareOneEvidenceQuery(t *testing.T) {
	engine, _ := newPopulationCacheEngine(t)
	meta := receivingPopulationCacheMeta()
	single := &statementCountingContext{Context: context.Background()}
	if _, err := engine.ListPopulationScansContext(single, meta, 0); err != nil {
		t.Fatal(err)
	}
	generation, err := engine.CommitQueryGeneration(nil)
	if err != nil {
		t.Fatal(err)
	}

	const callers = 8
	shared := &statementCountingContext{Context: context.Background()}
	lists := make([]*PopulationScanList, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for caller := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists[caller], errs[caller] = engine.ListPopulationScansContext(shared, meta, generation)
		}()
	}
	wg.Wait()
	for caller := range callers {
		if errs[caller] != nil {
			t.Fatalf("caller %d: %v", caller, errs[caller])
		}
		requirePopulationCacheScans(t, lists[caller], receivingPopulationCacheScans)
	}
	if calls, want := shared.calls.Load(), single.calls.Load(); calls != want {
		t.Fatalf("%d concurrent scan lists made %d context checks, one evidence query makes %d", callers, calls, want)
	}
}
