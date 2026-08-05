package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestSearchMatchesSourceFileReferences(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 8, 3, 18, 54, 22, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID:       "trace-start-line",
			ObjectID:      "trace-start-object",
			Ts:            base.Add(-time.Second),
			TsPrecision:   "second",
			TimeKind:      "LOG_TIME_ANYDESK",
			ObjectType:    "log line",
			Title:         "log",
			Entity:        "Process started at 2026-08-03. PID 3596.",
			RawObject:     `{"type":"log line","line_index":5,"line":"Process started at 2026-08-03. PID 3596."}`,
			RawReferences: `[{"target_id":"File:/Users/wpadmin/AppData/Roaming/AnyDesk/ad.trace","relation_name":"origin","relation_type":"derived from"}]`,
		},
		{
			EventID:       "trace-line",
			ObjectID:      "trace-line-object",
			Ts:            base,
			TsPrecision:   "second",
			TimeKind:      "LOG_TIME_ANYDESK",
			ObjectType:    "log line",
			Title:         "log",
			Entity:        "Installation cancelled. Invalid parameters.",
			RawObject:     `{"type":"log line","line_index":14,"line":"Installation cancelled. Invalid parameters."}`,
			RawReferences: `[{"target_id":"File:/Users/wpadmin/AppData/Roaming/AnyDesk/ad.trace","relation_name":"origin","relation_type":"derived from"}]`,
		},
		{
			EventID:       "literal-source-line",
			ObjectID:      "literal-source-object",
			Ts:            base.Add(time.Second),
			TsPrecision:   "second",
			TimeKind:      "LOG_TIME_APACHE",
			ObjectType:    "log line",
			Title:         "log",
			Entity:        "GET /index.html",
			RawObject:     `{"type":"log line","line_index":1,"line":"GET /index.html"}`,
			RawReferences: `[{"target_id":"File:/var/log/access_100%.log","relation_name":"origin"}]`,
		},
		{
			EventID:       "similar-source-line",
			ObjectID:      "similar-source-object",
			Ts:            base.Add(2 * time.Second),
			TsPrecision:   "second",
			TimeKind:      "LOG_TIME_APACHE",
			ObjectType:    "log line",
			Title:         "log",
			Entity:        "GET /other.html",
			RawObject:     `{"type":"log line","line_index":2,"line":"GET /other.html"}`,
			RawReferences: `[{"target_id":"File:/var/log/accessX1000.log","relation_name":"origin"}]`,
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write %q: %v", event.EventID, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	traceResult, err := engine.GetEvents(EventsFilter{
		Search:     "AD.TRACE",
		ObjectType: "log line",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("GetEvents(ad.trace) error = %v", err)
	}
	if len(traceResult.Events) != 2 || traceResult.Events[0].EventID != "trace-start-line" || traceResult.Events[1].EventID != "trace-line" {
		t.Fatalf("ad.trace events = %#v, want both source log lines", traceResult.Events)
	}

	literalResult, err := engine.GetEvents(EventsFilter{
		Search:     "access_100%.log",
		ObjectType: "log line",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("GetEvents(literal source) error = %v", err)
	}
	if len(literalResult.Events) != 1 || literalResult.Events[0].EventID != "literal-source-line" {
		t.Fatalf("literal source events = %#v, want literal-source-line", literalResult.Events)
	}

	hiddenResult, err := engine.GetEvents(EventsFilter{
		Search:     "ad.trace",
		ObjectType: "log line",
		MinDate:    base.Add(24 * time.Hour).Format(time.RFC3339),
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("GetEvents(hidden ad.trace) error = %v", err)
	}
	if len(hiddenResult.Events) != 0 || hiddenResult.HiddenByTimeRange != 2 {
		t.Fatalf("hidden ad.trace result = %#v, want no visible events and two hidden", hiddenResult)
	}
}
