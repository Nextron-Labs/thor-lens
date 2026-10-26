package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestParquetWriterCoalescesMonthBatches(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < batchSize+1; i++ {
		eventID := fmt.Sprintf("event-%05d", i)
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    eventID,
			Ts:          base.Add(time.Duration(i) * time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
			RawObject:   `{}`,
		}); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	files, err := filepath.Glob(filepath.Join(eventsDir, "month=2026-01-01", "*.parquet"))
	if err != nil {
		t.Fatalf("Glob() error = %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("monthly Parquet files = %d, want 1: %v", len(files), files)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	counts, err := engine.GetFilteredCounts("", "", "", "")
	if err != nil {
		t.Fatalf("GetFilteredCounts() error = %v", err)
	}
	if counts.ObjectTypes["file"] != batchSize+1 {
		t.Fatalf("file count = %d, want %d", counts.ObjectTypes["file"], batchSize+1)
	}
}

func TestEventSemanticTimeAndSourceProvenanceRoundTrip(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	ts := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	observedAt := ts.Add(3 * time.Hour)
	event := timeline.Event{
		EventID: "semantic-event", ObjectID: "object-1", Ts: ts,
		TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
		ObservedAt: &observedAt, ObjectType: "file", Title: "file", Entity: "file",
		RawObject: `{}`, Module: "Filescan", ScanID: "scan-42", RecordKind: "assessment",
		SourceFile: "host-1.jsonl", SourceLine: 73,
	}
	if err := writer.Write(event); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	got, err := engine.GetEventDetail(event.EventID)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	if got.ObservedAt == nil || !got.ObservedAt.Equal(observedAt) {
		t.Fatalf("ObservedAt = %v, want %s", got.ObservedAt, observedAt)
	}
	if got.TimeBasis != event.TimeBasis || got.Module != event.Module || got.ScanID != event.ScanID ||
		got.RecordKind != event.RecordKind || got.SourceFile != event.SourceFile || got.SourceLine != event.SourceLine {
		t.Fatalf("semantic provenance = %#v, want fields from %#v", got, event)
	}

	filtered, err := engine.GetEvents(EventsFilter{
		TimeBases: []string{timeline.TimeBasisArtifact}, RecordKinds: []string{"assessment"}, Limit: 10,
	})
	if err != nil {
		t.Fatalf("GetEvents(semantic filters) error = %v", err)
	}
	if len(filtered.Events) != 1 || filtered.Events[0].SourceLine != event.SourceLine {
		t.Fatalf("filtered events = %#v, want semantic-event with provenance", filtered.Events)
	}
	facets, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		TimeBases: []string{timeline.TimeBasisArtifact}, RecordKinds: []string{"assessment"},
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() error = %v", err)
	}
	if facets.TimeBases[timeline.TimeBasisArtifact] != 1 || facets.RecordKinds["assessment"] != 1 {
		t.Fatalf("semantic facets = %#v, want artifact/assessment counts", facets)
	}
	buckets, err := engine.GetBucketsWithFilterContext(t.Context(), "hour", EventsFilter{
		MinDate: "2020-01-01T00:00:00Z", TimeBases: []string{timeline.TimeBasisArtifact},
		RecordKinds: []string{"assessment"},
	})
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext() error = %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 1 {
		t.Fatalf("matching semantic buckets = %#v, want one event", buckets)
	}
	buckets, err = engine.GetBucketsWithFilterContext(t.Context(), "hour", EventsFilter{
		MinDate: "2020-01-01T00:00:00Z", RecordKinds: []string{"message"},
	})
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext(non-matching) error = %v", err)
	}
	if len(buckets) != 0 {
		t.Fatalf("non-matching record-kind buckets = %#v, want empty", buckets)
	}
}

func TestNanosecondTimestampsRoundTripAndSortDistinctly(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	// Both pairs are inside one microsecond. The event IDs deliberately sort in
	// the opposite order so truncation to microseconds cannot hide behind the
	// deterministic event_id tie-breaker.
	earlyTs := time.Date(2026, 1, 8, 14, 5, 7, 123456100, time.UTC)
	lateTs := earlyTs.Add(700 * time.Nanosecond)
	earlyObservedAt := time.Date(2026, 1, 8, 17, 5, 7, 987654100, time.UTC)
	lateObservedAt := earlyObservedAt.Add(700 * time.Nanosecond)
	if earlyTs.UnixMicro() != lateTs.UnixMicro() || earlyObservedAt.UnixMicro() != lateObservedAt.UnixMicro() {
		t.Fatal("test fixture timestamps must share their respective microseconds")
	}

	events := []timeline.Event{
		{
			EventID: "a-later", ObjectID: "object-later", Ts: lateTs,
			TsPrecision: "nanosecond", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObservedAt: &lateObservedAt, ObjectType: "file", Title: "later", Entity: "later",
			RawObject: `{}`, RecordKind: "assessment",
		},
		{
			EventID: "z-earlier", ObjectID: "object-earlier", Ts: earlyTs,
			TsPrecision: "nanosecond", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObservedAt: &earlyObservedAt, ObjectType: "file", Title: "earlier", Entity: "earlier",
			RawObject: `{}`, RecordKind: "assessment",
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write(%s) error = %v", event.EventID, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	var timestampType, observedAtType string
	if err := engine.db.QueryRow("SELECT typeof(ts), typeof(observed_at) FROM events LIMIT 1").Scan(&timestampType, &observedAtType); err != nil {
		t.Fatalf("inspect timestamp types: %v", err)
	}
	if timestampType != "TIMESTAMP_NS" || observedAtType != "TIMESTAMP_NS" {
		t.Fatalf("normalized timestamp types = ts:%s observed_at:%s, want TIMESTAMP_NS", timestampType, observedAtType)
	}

	for _, event := range events {
		got, err := engine.GetEventDetail(event.EventID)
		if err != nil {
			t.Fatalf("GetEventDetail(%s) error = %v", event.EventID, err)
		}
		if !got.Ts.Equal(event.Ts) {
			t.Errorf("%s Ts = %s, want %s", event.EventID, got.Ts.Format(time.RFC3339Nano), event.Ts.Format(time.RFC3339Nano))
		}
		if got.ObservedAt == nil || !got.ObservedAt.Equal(*event.ObservedAt) {
			t.Errorf("%s ObservedAt = %v, want %s", event.EventID, got.ObservedAt, event.ObservedAt.Format(time.RFC3339Nano))
		}
	}

	for _, test := range []struct {
		name   string
		sortBy string
	}{
		{name: "timeline"},
		{name: "observation", sortBy: "observation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEvents(EventsFilter{SortBy: test.sortBy, Limit: 10})
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			if len(result.Events) != 2 || result.Events[0].EventID != "z-earlier" || result.Events[1].EventID != "a-later" {
				t.Fatalf("event order = %#v, want z-earlier then a-later", result.Events)
			}
		})
	}

	earlyText := earlyTs.Format(time.RFC3339Nano)
	lateText := lateTs.Format(time.RFC3339Nano)
	for _, test := range []struct {
		name   string
		filter EventsFilter
		wantID string
	}{
		{name: "configured minimum", filter: EventsFilter{MinDate: lateText}, wantID: "a-later"},
		{name: "configured maximum", filter: EventsFilter{MaxDate: earlyText}, wantID: "z-earlier"},
		{name: "explicit from", filter: EventsFilter{From: lateText}, wantID: "a-later"},
		{name: "explicit to", filter: EventsFilter{To: earlyText}, wantID: "z-earlier"},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.filter.Limit = 10
			result, err := engine.GetEvents(test.filter)
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			if len(result.Events) != 1 || result.Events[0].EventID != test.wantID {
				t.Fatalf("bounded events = %#v, want only %s", result.Events, test.wantID)
			}
		})
	}

	anchored, err := engine.GetEvents(EventsFilter{
		AnchorEventID: "a-later", AnchorTimestamp: lateTs, Limit: 1,
	})
	if err != nil {
		t.Fatalf("GetEvents(nanosecond anchor) error = %v", err)
	}
	if len(anchored.Events) != 1 || anchored.Events[0].EventID != "a-later" {
		t.Fatalf("anchored events = %#v, want a-later", anchored.Events)
	}

	around, err := engine.GetEventsAroundTimeExcludingContext(t.Context(), lateTs, lateTs, lateTs, "a-later", 10, nil)
	if err != nil {
		t.Fatalf("GetEventsAroundTimeExcludingContext(nanosecond boundary) error = %v", err)
	}
	if len(around.Events) != 1 || around.Events[0].EventID != "a-later" {
		t.Fatalf("events around exact nanosecond = %#v, want a-later", around.Events)
	}

	hidden, err := engine.countHiddenEvents(t.Context(), EventsFilter{MinDate: lateText})
	if err != nil {
		t.Fatalf("countHiddenEvents(nanosecond boundary) error = %v", err)
	}
	if hidden != 1 {
		t.Fatalf("events hidden before %s = %d, want 1", lateText, hidden)
	}
}

func TestDuckDBViewReadsLegacyMicrosecondTimestamps(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	ts := time.Date(2025, 3, 2, 1, 2, 3, 123456000, time.UTC)
	observedAt := time.Date(2025, 3, 2, 4, 5, 6, 654321000, time.UTC)
	event := timeline.Event{
		EventID: "legacy-microsecond", ObjectID: "legacy-microsecond-object", Ts: ts,
		TsPrecision: "microsecond", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
		ObservedAt: &observedAt, ObjectType: "file", Title: "legacy", Entity: "legacy",
		RawObject: `{}`, RecordKind: "assessment",
	}
	if err := writer.Write(event); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	files, err := filepath.Glob(filepath.Join(eventsDir, "month=*", "*.parquet"))
	if err != nil || len(files) != 1 {
		t.Fatalf("Parquet files = %v, error = %v", files, err)
	}
	legacyPath := filepath.Join(filepath.Dir(files[0]), "legacy-microsecond.parquet")
	escape := func(path string) string { return strings.ReplaceAll(path, "'", "''") }
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	_, err = db.Exec(fmt.Sprintf(`
		COPY (
			SELECT * REPLACE (
				CAST(ts AS TIMESTAMP WITH TIME ZONE) AS ts,
				CAST(observed_at AS TIMESTAMP WITH TIME ZONE) AS observed_at
			)
			FROM read_parquet('%s')
		) TO '%s' (FORMAT PARQUET)
	`, escape(files[0]), escape(legacyPath)))
	_ = db.Close()
	if err != nil {
		t.Fatalf("create legacy microsecond Parquet fixture: %v", err)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatalf("remove nanosecond fixture: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine(legacy microsecond case) error = %v", err)
	}
	defer engine.Close()
	var timestampType, observedAtType string
	if err := engine.db.QueryRow("SELECT typeof(ts), typeof(observed_at) FROM events LIMIT 1").Scan(&timestampType, &observedAtType); err != nil {
		t.Fatalf("inspect legacy timestamp types: %v", err)
	}
	if timestampType != "TIMESTAMP" || observedAtType != "TIMESTAMP" {
		t.Fatalf("legacy timestamp types = ts:%s observed_at:%s, want range-preserving TIMESTAMP", timestampType, observedAtType)
	}
	got, err := engine.GetEventDetail(event.EventID)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	if !got.Ts.Equal(ts) {
		t.Fatalf("Ts = %s, want %s", got.Ts.Format(time.RFC3339Nano), ts.Format(time.RFC3339Nano))
	}
	if got.ObservedAt == nil || !got.ObservedAt.Equal(observedAt) {
		t.Fatalf("ObservedAt = %v, want %s", got.ObservedAt, observedAt.Format(time.RFC3339Nano))
	}
}

func TestFilteredCountsExcludeEachFacetsOwnSelection(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	baseTime := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID: "base", ObjectID: "facet-scope-base", Ts: baseTime,
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-a",
		},
		{
			EventID: "object-alternative", ObjectID: "facet-scope-object", Ts: baseTime.Add(time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "registry key", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-a",
		},
		{
			EventID: "time-kind-alternative", ObjectID: "facet-scope-time-kind", Ts: baseTime.Add(2 * time.Second),
			TsPrecision: "second", TimeKind: "CREATED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-a",
		},
		{
			EventID: "time-basis-alternative", ObjectID: "facet-scope-time-basis", Ts: baseTime.Add(3 * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisOccurrence,
			ObjectType: "file", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-a",
		},
		{
			EventID: "record-kind-alternative", ObjectID: "facet-scope-record-kind", Ts: baseTime.Add(4 * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "message", Score: 70, Hostname: "host-a",
		},
		{
			EventID: "hostname-alternative", ObjectID: "facet-scope-hostname", Ts: baseTime.Add(5 * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-b",
		},
		{
			EventID: "outside-shared-scope", ObjectID: "facet-scope-outside", Ts: baseTime.Add(6 * time.Second),
			TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "process", Title: "facet-scope", Entity: "facet-scope", RawObject: `{}`,
			RecordKind: "assessment", Score: 70, Hostname: "host-b",
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write(%s) error = %v", event.EventID, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	filter := EventsFilter{
		ObjectTypes: []string{"file"}, ObjectTypeMode: "include",
		TimeKinds: []string{"MODIFIED"}, TimeKindMode: "include",
		TimeBases: []string{timeline.TimeBasisArtifact}, TimeBasisMode: "include",
		RecordKinds: []string{"assessment"}, RecordKindMode: "include",
		Search: "facet-scope", MinScore: 50, Hostnames: []string{"host-a"},
	}

	counts, err := engine.GetFilteredCountsWithFilter(filter)
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() error = %v", err)
	}
	if len(counts.ObjectTypes) != 2 || counts.ObjectTypes["file"] != 1 || counts.ObjectTypes["registry key"] != 1 {
		t.Fatalf("object type counts = %#v, want selected value and alternative", counts.ObjectTypes)
	}
	if len(counts.TimeKinds) != 2 || counts.TimeKinds["MODIFIED"] != 1 || counts.TimeKinds["CREATED"] != 1 {
		t.Fatalf("time kind counts = %#v, want selected value and alternative", counts.TimeKinds)
	}
	if len(counts.TimeBases) != 2 || counts.TimeBases[timeline.TimeBasisArtifact] != 1 || counts.TimeBases[timeline.TimeBasisOccurrence] != 1 {
		t.Fatalf("time basis counts = %#v, want selected value and alternative", counts.TimeBases)
	}
	if len(counts.RecordKinds) != 2 || counts.RecordKinds["assessment"] != 1 || counts.RecordKinds["message"] != 1 {
		t.Fatalf("record kind counts = %#v, want selected value and alternative", counts.RecordKinds)
	}
	if len(counts.Hostnames) != 2 || counts.Hostnames["host-a"] != 1 || counts.Hostnames["host-b"] != 1 {
		t.Fatalf("hostname counts = %#v, want selected value and alternative", counts.Hostnames)
	}

	filter.Limit = 10
	list, err := engine.GetEvents(filter)
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(list.Events) != 1 || list.Events[0].EventID != "base" {
		t.Fatalf("filtered event list = %#v, want only base", list.Events)
	}
	buckets, err := engine.GetBucketsWithFilterContext(t.Context(), "hour", filter)
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext() error = %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 1 || buckets[0].HostnameCounts["host-a"] != 1 {
		t.Fatalf("filtered histogram = %#v, want only base", buckets)
	}

	multiHostFilter := filter
	multiHostFilter.Hostnames = nil
	buckets, err = engine.GetBucketsWithFilterContext(t.Context(), "hour", multiHostFilter)
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext(multi-host) error = %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 2 || buckets[0].HostnameCounts["host-a"] != 1 || buckets[0].HostnameCounts["host-b"] != 1 {
		t.Fatalf("multi-host histogram = %#v, want stable per-host counts", buckets)
	}
	typeBuckets, err := engine.GetBucketsByTypeWithFilterContext(t.Context(), "hour", multiHostFilter)
	if err != nil {
		t.Fatalf("GetBucketsByTypeWithFilterContext(multi-host) error = %v", err)
	}
	if len(typeBuckets) != 1 || typeBuckets[0].Total != 2 || typeBuckets[0].TypeCounts["file"] != 2 ||
		typeBuckets[0].HostnameCounts["host-a"] != 1 || typeBuckets[0].HostnameCounts["host-b"] != 1 {
		t.Fatalf("multi-host type histogram = %#v, want stable per-host counts", typeBuckets)
	}
	scoreBuckets, err := engine.GetBucketsByScoreWithFilterContext(t.Context(), "hour", multiHostFilter)
	if err != nil {
		t.Fatalf("GetBucketsByScoreWithFilterContext(multi-host) error = %v", err)
	}
	if len(scoreBuckets) != 1 || scoreBuckets[0].Count != 2 || scoreBuckets[0].SumScore != 140 ||
		scoreBuckets[0].HostnameCounts["host-a"] != 1 || scoreBuckets[0].HostnameCounts["host-b"] != 1 {
		t.Fatalf("multi-host score histogram = %#v, want stable per-host counts", scoreBuckets)
	}
}

func TestDetectionBearingFilterRequiresStructurallyNonEmptyReasons(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	baseTime := time.Date(2026, 1, 8, 15, 0, 0, 0, time.UTC)
	reasons := []struct {
		id         string
		raw        string
		recordKind string
	}{
		{id: "missing", raw: ""},
		{id: "empty-array", raw: " [ ] "},
		{id: "empty-object", raw: `{}`},
		{id: "malformed", raw: `[{`},
		{id: "array-detection", raw: `[{"signature":{"score":70}}]`},
		{id: "object-detection", raw: `{"signature":{"score":70}}`},
		{id: "import-diagnostic", raw: `{"import_diagnostic":{"kind":"malformed_json"}}`, recordKind: "diagnostic"},
	}
	for index, fixture := range reasons {
		recordKind := fixture.recordKind
		if recordKind == "" {
			recordKind = "assessment"
		}
		if err := writer.Write(timeline.Event{
			EventID: fixture.id, ObjectID: "detection-scope-" + fixture.id,
			Ts: baseTime.Add(time.Duration(index) * time.Second), TsPrecision: "second",
			TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisArtifact,
			ObjectType: "file", Title: "detection-scope", Entity: "detection-scope",
			RawObject: `{}`, RawReasons: fixture.raw, RecordKind: recordKind, Hostname: "host-a",
		}); err != nil {
			t.Fatalf("Write(%s) error = %v", fixture.id, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	hasReasons := true
	filter := EventsFilter{DetectionBearing: &hasReasons, Search: "detection-scope", Limit: 10}
	result, err := engine.GetEvents(filter)
	if err != nil {
		t.Fatalf("GetEvents(detection-bearing) error = %v", err)
	}
	if len(result.Events) != 2 {
		t.Fatalf("detection-bearing events = %#v, want non-empty array and object only", result.Events)
	}
	counts, err := engine.GetFilteredCountsWithFilter(filter)
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter(detection-bearing) error = %v", err)
	}
	if counts.ObjectTypes["file"] != 2 || counts.Hostnames["host-a"] != 2 {
		t.Fatalf("detection-bearing facets = %#v, want two events", counts)
	}
	buckets, err := engine.GetBucketsWithFilterContext(t.Context(), "hour", filter)
	if err != nil {
		t.Fatalf("GetBucketsWithFilterContext(detection-bearing) error = %v", err)
	}
	if len(buckets) != 1 || buckets[0].Count != 2 {
		t.Fatalf("detection-bearing histogram = %#v, want two events", buckets)
	}

	hasReasons = false
	result, err = engine.GetEvents(filter)
	if err != nil {
		t.Fatalf("GetEvents(non-detection-bearing) error = %v", err)
	}
	if len(result.Events) != 5 {
		t.Fatalf("non-detection-bearing events = %#v, want empty and invalid reasons", result.Events)
	}
}

func TestDuckDBViewProjectsMissingSemanticColumnsForLegacyCase(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	ts := time.Date(2025, 3, 2, 1, 0, 0, 0, time.UTC)
	if err := writer.Write(timeline.Event{
		EventID: "legacy-event", ObjectID: "legacy-object", Ts: ts, TsPrecision: "second",
		TimeKind: "CREATED", ObjectType: "file", Title: "legacy", Entity: "legacy", RawObject: `{}`,
	}); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	files, err := filepath.Glob(filepath.Join(eventsDir, "month=*", "*.parquet"))
	if err != nil || len(files) != 1 {
		t.Fatalf("Parquet files = %v, error = %v", files, err)
	}
	legacyPath := filepath.Join(filepath.Dir(files[0]), "legacy.parquet")
	escape := func(path string) string { return strings.ReplaceAll(path, "'", "''") }
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	_, err = db.Exec(fmt.Sprintf(`
		COPY (
			SELECT event_id, object_id, CAST(ts AS TIMESTAMP WITH TIME ZONE) AS ts, ts_precision, time_kind, object_type,
			       title, entity, raw_object, raw_reasons, raw_references, score,
			       hostname, level, raw_record
			FROM read_parquet('%s')
		) TO '%s' (FORMAT PARQUET)
	`, escape(files[0]), escape(legacyPath)))
	if err != nil {
		_ = db.Close()
		t.Fatalf("create legacy Parquet fixture: %v", err)
	}
	legacySentinelDir := filepath.Join(eventsDir, "month=1601-01-01")
	if err := os.MkdirAll(legacySentinelDir, 0o755); err != nil {
		_ = db.Close()
		t.Fatalf("create legacy sentinel partition: %v", err)
	}
	legacySentinelPath := filepath.Join(legacySentinelDir, "legacy.parquet")
	_, err = db.Exec(fmt.Sprintf(`
		COPY (
			SELECT 'legacy-sentinel'::VARCHAR AS event_id,
			       'legacy-sentinel-object'::VARCHAR AS object_id,
			       TIMESTAMPTZ '1601-01-01 00:00:00+00' AS ts,
			       'second'::VARCHAR AS ts_precision,
			       'CREATED'::VARCHAR AS time_kind,
			       'file'::VARCHAR AS object_type,
			       'legacy sentinel'::VARCHAR AS title,
			       'legacy sentinel'::VARCHAR AS entity,
			       '{}'::VARCHAR AS raw_object,
			       NULL::VARCHAR AS raw_reasons,
			       NULL::VARCHAR AS raw_references,
			       0::BIGINT AS score,
			       NULL::VARCHAR AS hostname,
			       NULL::VARCHAR AS level,
			       NULL::VARCHAR AS raw_record
		) TO '%s' (FORMAT PARQUET)
	`, escape(legacySentinelPath)))
	_ = db.Close()
	if err != nil {
		t.Fatalf("create legacy sentinel Parquet fixture: %v", err)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatalf("remove current-schema fixture: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine(legacy case) error = %v", err)
	}
	defer engine.Close()
	got, err := engine.GetEventDetail("legacy-event")
	if err != nil {
		t.Fatalf("GetEventDetail(legacy event) error = %v", err)
	}
	if got.ObservedAt != nil || got.TimeBasis != "" || got.RecordKind != "" || got.SourceFile != "" || got.SourceLine != 0 {
		t.Fatalf("legacy semantic defaults = %#v, want nil/empty/zero", got)
	}
	if !got.Ts.Equal(ts) {
		t.Fatalf("legacy microsecond Ts = %s, want %s", got.Ts.Format(time.RFC3339Nano), ts.Format(time.RFC3339Nano))
	}

	sentinelTs := time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)
	got, err = engine.GetEventDetail("legacy-sentinel")
	if err != nil {
		t.Fatalf("GetEventDetail(legacy sentinel) error = %v", err)
	}
	if !got.Ts.Equal(sentinelTs) {
		t.Fatalf("legacy sentinel Ts = %s, want %s", got.Ts.Format(time.RFC3339Nano), sentinelTs.Format(time.RFC3339Nano))
	}

	result, err := engine.GetEvents(EventsFilter{
		SortBy:               "timestamp",
		NonChronologicalLast: true,
		Limit:                10,
	})
	if err != nil {
		t.Fatalf("GetEvents(legacy case) error = %v", err)
	}
	if len(result.Events) != 2 || result.Events[0].EventID != "legacy-event" || result.Events[1].EventID != "legacy-sentinel" {
		t.Fatalf("legacy event order = %#v, want dated event then pre-nanosecond sentinel", result.Events)
	}
}

func TestGetEventsSortsByObservationWithNullsLast(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	early := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	for _, event := range []timeline.Event{
		{EventID: "unobserved", ObjectID: "unobserved", Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision, TimeKind: timeline.UntimedTimeKind, TimeBasis: timeline.TimeBasisNone, ObjectType: "message", Title: "unobserved", RawObject: `{}`, RecordKind: "message"},
		{EventID: "late", ObjectID: "late", Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision, TimeKind: timeline.UntimedTimeKind, TimeBasis: timeline.TimeBasisNone, ObservedAt: &late, ObjectType: "message", Title: "late", RawObject: `{}`, RecordKind: "message"},
		{EventID: "early", ObjectID: "early", Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision, TimeKind: timeline.UntimedTimeKind, TimeBasis: timeline.TimeBasisNone, ObservedAt: &early, ObjectType: "message", Title: "early", RawObject: `{}`, RecordKind: "message"},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write(%s) error = %v", event.EventID, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	for _, test := range []struct {
		name       string
		descending bool
		want       []string
	}{
		{name: "ascending", want: []string{"early", "late", "unobserved"}},
		{name: "descending", descending: true, want: []string{"late", "early", "unobserved"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEvents(EventsFilter{SortBy: "observation", SortDescending: test.descending, Limit: 10})
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			got := make([]string, len(result.Events))
			for i := range result.Events {
				got[i] = result.Events[i].EventID
			}
			if fmt.Sprint(got) != fmt.Sprint(test.want) {
				t.Fatalf("event order = %v, want %v", got, test.want)
			}
		})
	}
}
