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
	_ "github.com/marcboeker/go-duckdb"
)

func TestLegacyParquetSchemaCompatibility(t *testing.T) {
	caseDir := t.TempDir()
	writeLegacyParquet(t, caseDir)

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	columns, err := engine.GetSchema()
	if err != nil {
		t.Fatalf("GetSchema() error = %v", err)
	}
	for _, name := range []string{"score", "hostname", "level", "raw_record"} {
		if !hasColumn(columns, name) {
			t.Fatalf("normalized schema missing %q column: %#v", name, columns)
		}
	}

	result, err := engine.GetEvents(EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 1 {
		t.Fatalf("GetEvents() returned %d events, want 1", len(result.Events))
	}
	evt := result.Events[0]
	if evt.Score != 0 {
		t.Fatalf("legacy event Score = %v, want 0", evt.Score)
	}
	if evt.Hostname != "" {
		t.Fatalf("legacy event Hostname = %q, want empty string", evt.Hostname)
	}
	if evt.Level != "" {
		t.Fatalf("legacy event Level = %q, want empty string", evt.Level)
	}
	detail, err := engine.GetEventDetail(evt.EventID)
	if err != nil {
		t.Fatalf("GetEventDetail() legacy error = %v", err)
	}
	if detail.RawRecord != "" {
		t.Fatalf("legacy event RawRecord = %q, want empty string", detail.RawRecord)
	}

	hostnames, err := engine.GetHostnameCounts()
	if err != nil {
		t.Fatalf("GetHostnameCounts() error = %v", err)
	}
	if hostnames["(unknown)"] != 1 {
		t.Fatalf("GetHostnameCounts()[unknown] = %d, want 1", hostnames["(unknown)"])
	}

	buckets, err := engine.GetBucketsByScore("", "", "day", "")
	if err != nil {
		t.Fatalf("GetBucketsByScore() error = %v", err)
	}
	if len(buckets) != 1 {
		t.Fatalf("GetBucketsByScore() returned %d buckets, want 1", len(buckets))
	}
	if buckets[0].MaxScore != 0 || buckets[0].SumScore != 0 {
		t.Fatalf("legacy score bucket = max %v sum %v, want 0/0", buckets[0].MaxScore, buckets[0].SumScore)
	}
}

func TestSearchTreatsLikeMetaCharactersLiterally(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	for _, evt := range []timeline.Event{
		{
			EventID:     "event-underscore",
			ObjectID:    "object-underscore",
			Ts:          base,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "evil_1.exe",
			Entity:      `C:\Temp\evil_1.exe`,
			RawObject:   `{"path":"C:\\Temp\\evil_1.exe"}`,
			Score:       50,
		},
		{
			EventID:     "event-letter",
			ObjectID:    "object-letter",
			Ts:          base.Add(time.Second),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "evilX1.exe",
			Entity:      `C:\Temp\evilX1.exe`,
			RawObject:   `{"path":"C:\\Temp\\evilX1.exe"}`,
			Score:       50,
		},
	} {
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write event: %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	result, err := engine.GetEvents(EventsFilter{Search: "evil_1.exe", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 1 {
		t.Fatalf("GetEvents() returned %d events, want literal underscore match only", len(result.Events))
	}
	if result.Events[0].EventID != "event-underscore" {
		t.Fatalf("matched event = %q, want event-underscore", result.Events[0].EventID)
	}
}

func TestGetEventsUsesCanonicalEntityExtraction(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID:     "env-event",
			ObjectID:    "env-object",
			Ts:          base,
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "environment variable",
			Title:       "env",
			RawObject:   `{"type":"environment variable","variable":"TEMP","value":"C:\\Temp"}`,
		},
		{
			EventID:     "handle-event",
			ObjectID:    "handle-object",
			Ts:          base.Add(time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "process handle",
			Title:       "handle: Key",
			RawObject:   `{"type":"process handle","name":"\\REGISTRY\\MACHINE\\SOFTWARE","handle":364,"handle_type":"Key"}`,
			RawRecord:   `{"id":"handle-object","object":{"type":"process handle"}}`,
		},
		{
			EventID:     "connection-event",
			ObjectID:    "connection-object",
			Ts:          base.Add(2 * time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "process connection",
			Title:       "connection",
			Entity:      "0.0.0.0",
			RawObject:   `{"type":"process connection","ip":"0.0.0.0","port":49665,"remote_ip":"0.0.0.0","status":"LISTEN"}`,
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write event: %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	result, err := engine.GetEvents(EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != len(events) {
		t.Fatalf("GetEvents() returned %d events, want %d", len(result.Events), len(events))
	}

	wantEntities := map[string]string{
		"env-event":        `TEMP=C:\Temp`,
		"handle-event":     `\REGISTRY\MACHINE\SOFTWARE`,
		"connection-event": "0.0.0.0:49665",
	}
	for _, event := range result.Events {
		if event.Entity != wantEntities[event.EventID] {
			t.Errorf("event %q Entity = %q, want %q", event.EventID, event.Entity, wantEntities[event.EventID])
		}
		if event.RawObject != "" {
			t.Errorf("summary event %q exposed raw object", event.EventID)
		}
	}

	detail, err := engine.GetEventDetail("handle-event")
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	if detail.Entity != wantEntities["handle-event"] {
		t.Fatalf("detail Entity = %q, want %q", detail.Entity, wantEntities["handle-event"])
	}
	if detail.RawObject == "" {
		t.Fatal("detail did not include raw object")
	}
	if detail.RawRecord != events[1].RawRecord {
		t.Fatalf("detail RawRecord = %q, want %q", detail.RawRecord, events[1].RawRecord)
	}
}

func TestGetEventsAroundTimeBalancesDenseWindow(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	center := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	writeEvent := func(eventID string, ts time.Time) {
		t.Helper()
		evt := timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          ts,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      `C:\Temp\` + eventID,
			RawObject:   fmt.Sprintf(`{"path":"C:\\Temp\\%s"}`, eventID),
		}
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write %s: %v", eventID, err)
		}
	}

	for secondsAway := 1; secondsAway <= 12; secondsAway++ {
		writeEvent(fmt.Sprintf("before-%02d", secondsAway), center.Add(-time.Duration(secondsAway)*time.Second))
	}
	writeEvent("pivot", center)
	for secondsAway := 1; secondsAway <= 4; secondsAway++ {
		writeEvent(fmt.Sprintf("after-%02d", secondsAway), center.Add(time.Duration(secondsAway)*time.Second))
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	result, err := engine.GetEventsAroundTime(
		center,
		center.Add(-time.Minute),
		center.Add(time.Minute),
		"pivot",
		5,
	)
	if err != nil {
		t.Fatalf("GetEventsAroundTime() error = %v", err)
	}
	if result.Total != 17 || !result.HasMore {
		t.Fatalf("metadata = total %d, has_more %v; want 17, true", result.Total, result.HasMore)
	}

	wantIDs := []string{"before-02", "before-01", "pivot", "after-01", "after-02"}
	if len(result.Events) != len(wantIDs) {
		t.Fatalf("GetEventsAroundTime() returned %d events, want %d", len(result.Events), len(wantIDs))
	}
	for i, wantID := range wantIDs {
		if result.Events[i].EventID != wantID {
			t.Errorf("event[%d] = %q, want %q; events = %#v", i, result.Events[i].EventID, wantID, result.Events)
		}
		if i > 0 && result.Events[i].Ts.Before(result.Events[i-1].Ts) {
			t.Errorf("events are not chronological: %s precedes %s", result.Events[i].EventID, result.Events[i-1].EventID)
		}
	}
}

func TestGetEventsAroundTimeTimestampOnlyPrefersExactCenter(t *testing.T) {
	center := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	for _, event := range []timeline.Event{
		{EventID: "before", ObjectID: "before", Ts: center.Add(-time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
		{EventID: "exact", ObjectID: "exact", Ts: center, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
		{EventID: "after", ObjectID: "after", Ts: center.Add(time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write event: %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	offsetCenter := center.In(time.FixedZone("UTC+2", 2*60*60))
	result, err := engine.GetEventsAroundTime(offsetCenter, offsetCenter.Add(-time.Minute), offsetCenter.Add(time.Minute), "", 1)
	if err != nil {
		t.Fatalf("GetEventsAroundTime() error = %v", err)
	}
	if len(result.Events) != 1 || result.Events[0].EventID != "exact" {
		t.Fatalf("events = %#v, want exact-center event", result.Events)
	}
}

func TestUntimedEventsAreSearchableButExcludedFromBuckets(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	timedTs := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID:     "timed-event",
			ObjectID:    "timed-object",
			Ts:          timedTs,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "timed.exe",
			Entity:      `C:\Temp\timed.exe`,
			RawObject:   `{"path":"C:\\Temp\\timed.exe"}`,
			Score:       10,
		},
		{
			EventID:     "untimed-event",
			ObjectID:    "untimed-object",
			Ts:          timeline.UntimedTimestamp(),
			TsPrecision: timeline.UntimedTsPrecision,
			TimeKind:    timeline.UntimedTimeKind,
			ObjectType:  "named pipe",
			Title:       "pipe",
			Entity:      `\\.\pipe\evil`,
			RawObject:   `{"type":"named pipe","pipe":"\\\\.\\pipe\\evil","marker":"critical-pipe"}`,
			Score:       80,
		},
	}
	for _, evt := range events {
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write event: %v", err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	result, err := engine.GetEvents(EventsFilter{Search: "critical-pipe", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 1 {
		t.Fatalf("GetEvents() returned %d events, want untimed raw_object match", len(result.Events))
	}
	if result.Events[0].EventID != "untimed-event" {
		t.Fatalf("matched event = %q, want untimed-event", result.Events[0].EventID)
	}

	defaultView, err := engine.GetEvents(EventsFilter{
		MinDate:        DefaultMinDate,
		MaxDate:        "2030-01-01T00:00:00Z",
		IncludeUntimed: true,
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("GetEvents() default view error = %v", err)
	}
	if len(defaultView.Events) != 2 {
		t.Fatalf("GetEvents() default view returned %d events, want timed and untimed", len(defaultView.Events))
	}
	defaultCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		MinDate:        DefaultMinDate,
		MaxDate:        "2030-01-01T00:00:00Z",
		IncludeUntimed: true,
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() default view error = %v", err)
	}
	if defaultCounts.ObjectTypes["file"] != 1 || defaultCounts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("default object type counts = %#v, want timed and untimed", defaultCounts.ObjectTypes)
	}

	explicitRange, err := engine.GetEvents(EventsFilter{
		From:           "1960-01-01T00:00:00Z",
		To:             "1980-01-01T00:00:00Z",
		IncludeUntimed: true,
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("GetEvents() explicit range error = %v", err)
	}
	if len(explicitRange.Events) != 0 {
		t.Fatalf("explicit range returned %#v, want no placeholder untimed event", explicitRange.Events)
	}
	explicitCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		From:           "1960-01-01T00:00:00Z",
		To:             "1980-01-01T00:00:00Z",
		IncludeUntimed: true,
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() explicit range error = %v", err)
	}
	if len(explicitCounts.ObjectTypes) != 0 || len(explicitCounts.TimeKinds) != 0 {
		t.Fatalf("explicit range counts = %#v, want empty", explicitCounts)
	}

	untimedCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		MinDate:        DefaultMinDate,
		IncludeUntimed: true,
		TimeKinds:      []string{timeline.UntimedTimeKind},
		TimeKindMode:   "include",
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() untimed error = %v", err)
	}
	if len(untimedCounts.ObjectTypes) != 1 || untimedCounts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("untimed object type counts = %#v, want named pipe only", untimedCounts.ObjectTypes)
	}

	hidden, err := engine.GetEvents(EventsFilter{
		Search:  "critical-pipe",
		MinDate: DefaultMinDate,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with MinDate error = %v", err)
	}
	if len(hidden.Events) != 0 {
		t.Fatalf("GetEvents() with MinDate returned %d events, want 0", len(hidden.Events))
	}
	if hidden.HiddenByTimeRange != 1 {
		t.Fatalf("HiddenByTimeRange = %d, want 1", hidden.HiddenByTimeRange)
	}

	hiddenWithScore, err := engine.GetEvents(EventsFilter{
		Search:   "critical-pipe",
		MinDate:  DefaultMinDate,
		MinScore: 90,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with hidden score filter error = %v", err)
	}
	if hiddenWithScore.HiddenByTimeRange != 0 {
		t.Fatalf("score-filtered HiddenByTimeRange = %d, want 0", hiddenWithScore.HiddenByTimeRange)
	}

	hiddenWithExclusion, err := engine.GetEvents(EventsFilter{
		Search:            "critical-pipe",
		MinDate:           DefaultMinDate,
		ExclusionPatterns: []string{"critical-pipe"},
		Limit:             10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with hidden exclusion filter error = %v", err)
	}
	if hiddenWithExclusion.HiddenByTimeRange != 0 {
		t.Fatalf("exclusion-filtered HiddenByTimeRange = %d, want 0", hiddenWithExclusion.HiddenByTimeRange)
	}

	buckets, err := engine.GetBucketsByType("", "", "day", "1970-01-01T00:00:00Z")
	if err != nil {
		t.Fatalf("GetBucketsByType() error = %v", err)
	}
	if len(buckets) != 1 {
		t.Fatalf("GetBucketsByType() returned %d buckets, want only timed bucket", len(buckets))
	}
	wantBucket := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if buckets[0].Bucket != wantBucket {
		t.Fatalf("bucket = %q, want %q", buckets[0].Bucket, wantBucket)
	}
}

func writeLegacyParquet(t *testing.T, caseDir string) {
	t.Helper()

	partDir := filepath.Join(caseDir, "events", "date=2026-01-08")
	if err := os.MkdirAll(partDir, 0755); err != nil {
		t.Fatalf("create legacy parquet dir: %v", err)
	}

	parquetPath := filepath.Join(partDir, "part-0000.parquet")
	escapedPath := strings.ReplaceAll(parquetPath, "'", "''")

	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatalf("open DuckDB writer: %v", err)
	}
	defer db.Close()

	query := fmt.Sprintf(`
		COPY (
			SELECT
				'event-1'::VARCHAR AS event_id,
				'object-1'::VARCHAR AS object_id,
				TIMESTAMP '2026-01-08 14:05:07' AS ts,
				'second'::VARCHAR AS ts_precision,
				'MODIFIED'::VARCHAR AS time_kind,
				'file'::VARCHAR AS object_type,
				'evil.exe'::VARCHAR AS title,
				'C:\Temp\evil.exe'::VARCHAR AS entity,
				'{"type":"file","path":"C:\\Temp\\evil.exe"}'::VARCHAR AS raw_object,
				NULL::VARCHAR AS raw_reasons,
				NULL::VARCHAR AS raw_references
		) TO '%s' (FORMAT PARQUET)
	`, escapedPath)

	if _, err := db.Exec(query); err != nil {
		t.Fatalf("write legacy parquet: %v", err)
	}
}

func hasColumn(columns []ColumnInfo, name string) bool {
	for _, col := range columns {
		if col.Name == name {
			return true
		}
	}
	return false
}
