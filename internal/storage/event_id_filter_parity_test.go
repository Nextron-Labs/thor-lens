package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// parityEvent records what a fixture event looks like so that every expected
// total below is computed in Go and never by the SQL under test.
type parityEvent struct {
	id         string
	ts         time.Time
	objectType string
	timeKind   string
	hostname   string
}

func (event parityEvent) day() string {
	return event.ts.UTC().Truncate(24 * time.Hour).Format(time.RFC3339)
}

// writeParityEvents writes count timed events with real (16 hex digit) event
// IDs that vary object type, time kind, host and day, in timestamp order, and
// returns the case directory they were written to.
func writeParityEvents(t *testing.T, count int) (string, []parityEvent) {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	objectTypes := []string{"file", "process", "registry"}
	timeKinds := []string{"MODIFIED", "CREATED"}
	hostnames := []string{"host-a", "host-b", "host-c", "host-d"}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	events := make([]parityEvent, 0, count)
	for i := 0; i < count; i++ {
		event := parityEvent{
			ts:         base.Add(time.Duration(i) * 5 * time.Minute),
			objectType: objectTypes[i%len(objectTypes)],
			timeKind:   timeKinds[i%len(timeKinds)],
			hostname:   hostnames[i%len(hostnames)],
		}
		objectID := fmt.Sprintf("object-%05d", i)
		event.id = timeline.GenerateEventID("parity", objectID, event.objectType, event.timeKind, event.ts)
		events = append(events, event)
		if err := writer.Write(timeline.Event{
			EventID:     event.id,
			ObjectID:    objectID,
			Ts:          event.ts,
			TsPrecision: "second",
			TimeKind:    event.timeKind,
			ObjectType:  event.objectType,
			Title:       fmt.Sprintf("title-%05d", i),
			Entity:      objectID,
			Hostname:    event.hostname,
			Score:       i % 100,
		}); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	return caseDir, events
}

// writeParityCase writes the events of writeParityEvents and opens an engine
// over them.
func writeParityCase(t *testing.T, count int) (*DuckDBEngine, []parityEvent) {
	t.Helper()
	caseDir, events := writeParityEvents(t, count)
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, events
}

// selectParityEvents keeps the events for which keep reports true, in order.
func selectParityEvents(events []parityEvent, keep func(index int) bool) []parityEvent {
	selected := make([]parityEvent, 0, len(events))
	for index, event := range events {
		if keep(index) {
			selected = append(selected, event)
		}
	}
	return selected
}

func parityIDs(events []parityEvent) []string {
	ids := make([]string, len(events))
	for i, event := range events {
		ids[i] = event.id
	}
	return ids
}

func sumCounts(counts map[string]int64) int64 {
	var total int64
	for _, count := range counts {
		total += count
	}
	return total
}

func assertCountMap(t *testing.T, name string, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
	for key, wantCount := range want {
		if got[key] != wantCount {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}
}

// assertEventIDFilterParity runs every query that accepts an event-ID filter
// for the selected events and checks each result against totals computed from
// the fixture: the list total, the facet counts and all three histograms must
// describe exactly the same set of events.
func assertEventIDFilterParity(t *testing.T, engine *DuckDBEngine, selected []parityEvent) {
	t.Helper()
	ctx := context.Background()
	ids := parityIDs(selected)
	filter := EventsFilter{EventIDs: ids}

	wantObjectTypes := map[string]int64{}
	wantTimeKinds := map[string]int64{}
	wantHostnames := map[string]int64{}
	wantDays := map[string]int64{}
	for _, event := range selected {
		wantObjectTypes[event.objectType]++
		wantTimeKinds[event.timeKind]++
		wantHostnames[event.hostname]++
		wantDays[event.day()]++
	}
	want := int64(len(selected))

	pageSize := min(100, len(selected))
	list, err := engine.GetEventsContext(ctx, EventsFilter{EventIDs: ids, Limit: pageSize})
	if err != nil {
		t.Fatalf("GetEventsContext(%d ids) error = %v", len(ids), err)
	}
	if list.Total != want || len(list.Events) != pageSize || list.HasMore != (len(selected) > pageSize) {
		t.Fatalf("GetEventsContext(%d ids) total=%d events=%d hasMore=%v, want total=%d events=%d",
			len(ids), list.Total, len(list.Events), list.HasMore, want, pageSize)
	}
	for i, event := range list.Events {
		if event.EventID != selected[i].id {
			t.Fatalf("GetEventsContext(%d ids) event %d = %s, want %s", len(ids), i, event.EventID, selected[i].id)
		}
	}

	counts, err := engine.GetFilteredCountsWithFilterContext(ctx, filter)
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilterContext(%d ids) error = %v", len(ids), err)
	}
	assertCountMap(t, "object type counts", counts.ObjectTypes, wantObjectTypes)
	assertCountMap(t, "time kind counts", counts.TimeKinds, wantTimeKinds)
	assertCountMap(t, "hostname counts", counts.Hostnames, wantHostnames)
	if sumCounts(counts.ObjectTypes) != list.Total {
		t.Fatalf("counts total %d != list total %d", sumCounts(counts.ObjectTypes), list.Total)
	}

	byType, err := engine.GetBucketsByTypeWithFilterContext(ctx, "day", filter)
	if err != nil {
		t.Fatalf("GetBucketsByTypeWithFilterContext(%d ids) error = %v", len(ids), err)
	}
	gotDays := map[string]int64{}
	var bucketTotal int64
	for _, bucket := range byType {
		gotDays[bucket.Bucket] = bucket.Total
		bucketTotal += bucket.Total
	}
	assertCountMap(t, "buckets by type", gotDays, wantDays)
	if bucketTotal != list.Total {
		t.Fatalf("bucket total %d != list total %d", bucketTotal, list.Total)
	}

	plain, err := engine.GetBucketsWithFilterContext(ctx, "day", filter)
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext(%d ids) error = %v", len(ids), err)
	}
	gotDays = map[string]int64{}
	for _, bucket := range plain {
		gotDays[bucket.Bucket] = bucket.Count
	}
	assertCountMap(t, "buckets", gotDays, wantDays)

	byScore, err := engine.GetBucketsByScoreWithFilterContext(ctx, "day", filter)
	if err != nil {
		t.Fatalf("GetBucketsByScoreWithFilterContext(%d ids) error = %v", len(ids), err)
	}
	gotDays = map[string]int64{}
	for _, bucket := range byScore {
		gotDays[bucket.Bucket] = bucket.Count
	}
	assertCountMap(t, "score buckets", gotDays, wantDays)
}

// A case with thousands of annotated events turns the annotation filters into
// an event-ID list of that size. Every query that receives the list has to
// describe the same events.
func TestEventIDFilterListCountsAndBucketsAgree(t *testing.T) {
	engine, events := writeParityCase(t, 7000)
	selected := selectParityEvents(events, func(index int) bool { return index%7 < 3 })
	if len(selected) != 3000 {
		t.Fatalf("fixture selects %d events, want 3000", len(selected))
	}
	assertEventIDFilterParity(t, engine, selected)
}

// The query builder may treat short and long ID lists differently. Check
// lists on both sides of every plausible switch-over point.
func TestEventIDFilterAcrossListSizes(t *testing.T) {
	engine, events := writeParityCase(t, 3000)
	for _, size := range []int{
		1, 2, 31, 32, 33, 63, 64, 65, 127, 128, 129, 255, 256, 257, 511, 512, 513, 1000, 1024, 1025,
	} {
		t.Run(fmt.Sprintf("%d ids", size), func(t *testing.T) {
			assertEventIDFilterParity(t, engine, events[:size])
		})
	}
}

// Large lists must keep working when they contain values that are not event
// IDs, ids that exist twice, well-formed IDs that match nothing, and text that
// would be dangerous if it ever reached the SQL string.
func TestEventIDFilterIgnoresUnknownDuplicateAndHostileValues(t *testing.T) {
	engine, events := writeParityCase(t, 3000)
	selected := events[:1500]
	ids := parityIDs(selected)

	noisy := append([]string{}, ids...)
	noisy = append(noisy, ids...) // every ID twice
	for i := 0; i < 200; i++ {
		noisy = append(noisy, fmt.Sprintf("%016x", 0xf000000000000000+uint64(i))) // well formed, not stored
	}
	noisy = append(noisy,
		"'",
		"x' OR '1'='1",
		"') OR 1=1 --",
		"'; DROP VIEW events; --",
		"0123456789abcde'",  // 16 bytes, but not hex
		`0123456789abcd\'`,  // backslash before the quote
		"0123456789ABCDEF",  // right length, upper case: never an event ID
		"0123456789abcdef0", // one byte too long
		"0123456789abcde",   // one byte too short
		"０１２３４５６７８９ａｂｃｄｅｆ", // full-width look-alike digits
		strings.ToUpper(selected[0].id),
		"",
		" ",
	)

	ctx := context.Background()
	list, err := engine.GetEventsContext(ctx, EventsFilter{EventIDs: noisy, Limit: 100})
	if err != nil {
		t.Fatalf("GetEventsContext(noisy list) error = %v", err)
	}
	if list.Total != int64(len(selected)) {
		t.Fatalf("noisy list total = %d, want %d", list.Total, len(selected))
	}
	counts, err := engine.GetFilteredCountsWithFilterContext(ctx, EventsFilter{EventIDs: noisy})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilterContext(noisy list) error = %v", err)
	}
	if sumCounts(counts.ObjectTypes) != int64(len(selected)) {
		t.Fatalf("noisy list counts total = %d, want %d", sumCounts(counts.ObjectTypes), len(selected))
	}
	buckets, err := engine.GetBucketsByTypeWithFilterContext(ctx, "day", EventsFilter{EventIDs: noisy})
	if err != nil {
		t.Fatalf("GetBucketsByTypeWithFilterContext(noisy list) error = %v", err)
	}
	var bucketTotal int64
	for _, bucket := range buckets {
		bucketTotal += bucket.Total
	}
	if bucketTotal != int64(len(selected)) {
		t.Fatalf("noisy list bucket total = %d, want %d", bucketTotal, len(selected))
	}
	// The view must have survived every hostile value.
	if all, err := engine.GetEventsContext(ctx, EventsFilter{Limit: 1}); err != nil || all.Total != 3000 {
		t.Fatalf("events view after hostile list: total=%v err=%v, want 3000", all, err)
	}
}

// An empty list is "no ID restriction", not "no events": callers decide what an
// empty annotation match means and never pass an empty list for that.
func TestEventIDFilterEmptyListMeansNoRestriction(t *testing.T) {
	engine, events := writeParityCase(t, 200)
	for name, ids := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			result, err := engine.GetEventsContext(context.Background(), EventsFilter{EventIDs: ids, Limit: 10})
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if result.Total != int64(len(events)) {
				t.Fatalf("total = %d, want all %d events", result.Total, len(events))
			}
		})
	}
}

// Case View exports load every selected event as one page, so the page lookup
// receives as many IDs as the selection has events.
func TestEventIDFilterLoadsLargePageInOrder(t *testing.T) {
	engine, events := writeParityCase(t, 4000)
	selected := selectParityEvents(events, func(index int) bool { return index%4 != 0 })
	for name, filter := range map[string]EventsFilter{
		"id filter": {EventIDs: parityIDs(selected), Limit: len(selected)},
		"no filter": {Limit: len(events)},
	} {
		want := selected
		if name == "no filter" {
			want = events
		}
		t.Run(name, func(t *testing.T) {
			result, err := engine.GetEventsContext(context.Background(), filter)
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if len(result.Events) != len(want) || result.HasMore || result.Total != int64(len(want)) {
				t.Fatalf("events=%d hasMore=%v total=%d, want %d events", len(result.Events), result.HasMore, result.Total, len(want))
			}
			for i, event := range result.Events {
				if event.EventID != want[i].id || event.ObjectType != want[i].objectType ||
					event.TimeKind != want[i].timeKind || event.Hostname != want[i].hostname ||
					!event.Ts.Equal(want[i].ts) {
					t.Fatalf("event %d = %+v, want %+v", i, event, want[i])
				}
			}
		})
	}
}

// Centering a page on an event wraps the whole filtered query in a second
// query that counts the events before the anchor.
func TestEventIDFilterCentersTimestampAnchorInsideIDScope(t *testing.T) {
	engine, events := writeParityCase(t, 3000)
	selected := selectParityEvents(events, func(index int) bool { return index%2 == 0 })
	anchor := selected[700]
	result, err := engine.GetEventsContext(context.Background(), EventsFilter{
		EventIDs:        parityIDs(selected),
		Limit:           100,
		AnchorEventID:   anchor.id,
		AnchorTimestamp: anchor.ts,
	})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	if result.Offset != 650 || len(result.Events) != 100 || result.Total != int64(len(selected)) ||
		result.Events[50].EventID != anchor.id {
		t.Fatalf("offset=%d events=%d total=%d, want offset 650, 100 events centered on %s of %d",
			result.Offset, len(result.Events), result.Total, anchor.id, len(selected))
	}
}

// With a search term and a global date range, the events outside the range are
// counted separately. That second query must honor the ID list as well.
func TestEventIDFilterCountsHiddenEventsInsideIDScope(t *testing.T) {
	engine, events := writeParityCase(t, 3000)
	selected := selectParityEvents(events, func(index int) bool { return index%2 == 0 })
	minDate := events[1200].ts

	var wantVisible, wantHidden int64
	for _, event := range selected {
		if event.ts.Before(minDate) {
			wantHidden++
		} else {
			wantVisible++
		}
	}
	result, err := engine.GetEventsContext(context.Background(), EventsFilter{
		EventIDs: parityIDs(selected),
		Search:   "title-",
		MinDate:  minDate.Format(time.RFC3339),
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("GetEventsContext() error = %v", err)
	}
	if result.Total != wantVisible || result.HiddenByTimeRange != wantHidden || wantHidden == 0 || wantVisible == 0 {
		t.Fatalf("total=%d hidden=%d, want total=%d hidden=%d", result.Total, result.HiddenByTimeRange, wantVisible, wantHidden)
	}
}

// Population analysis builds its filter once and reuses it, with its
// parameters, in several queries.
func TestEventIDFilterScopesPopulationAnalysis(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	const count, selected = 900, 600
	base := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	ids := make([]string, 0, count)
	wantRows := map[string]int64{}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("%016x", uint64(0xc0ffee0000000000)+uint64(i))
		ids = append(ids, id)
		hostname := "HOST-A"
		if i%3 == 0 {
			hostname = "HOST-B"
		}
		if i < selected {
			wantRows[hostname]++
		}
		if err := writer.Write(populationTestEvent(
			id, fmt.Sprintf("object-%04d", i), base.Add(time.Duration(i)*time.Minute), "MODIFIED",
			hostname, "scan-1", "scan.jsonl", int64(i+1), 10, `[]`,
			fmt.Sprintf(`{"type":"file","path":"C:\\f%04d.exe"}`, i),
		)); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	result, err := engine.AnalyzePopulationContext(context.Background(), PopulationQuery{
		Filter: EventsFilter{EventIDs: ids[:selected]},
		Meta: &timeline.IngestionMeta{
			Lifecycle: "open",
			Scans: []timeline.IngestionScanMeta{
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-1", FinishObserved: true, Records: 600}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "scan-1", FinishObserved: true, Records: 300}, Coverage: "count_consistent", PopulationEligible: true},
			},
		},
		Limits: PopulationLimits{HostSummaries: 10, DistributionValues: 10, RepresentativeSamples: 5},
	})
	if err != nil {
		t.Fatalf("AnalyzePopulationContext() error = %v", err)
	}
	if result.Matches.TimelineRows != selected || result.Matches.SourceRecords != selected || result.Matches.AffectedHosts != 2 {
		t.Fatalf("matches = %#v, want %d rows and source records over 2 hosts", result.Matches, selected)
	}
	if len(result.Hosts) != 2 {
		t.Fatalf("hosts = %#v, want 2", result.Hosts)
	}
	for _, host := range result.Hosts {
		if host.TimelineRows != wantRows[host.Hostname] {
			t.Fatalf("%s has %d timeline rows, want %d", host.Hostname, host.TimelineRows, wantRows[host.Hostname])
		}
	}
	if len(result.RepresentativeSamples) == 0 {
		t.Fatal("no representative samples for a list of 600 matching events")
	}
}
