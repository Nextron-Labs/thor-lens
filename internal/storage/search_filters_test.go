package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestGetEventsSupportsMaximumScoreUntimedAndCaseInsensitiveObjectType(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	for _, event := range []timeline.Event{
		searchFilterEvent("timed-zero", "Process", 0, base),
		searchFilterEvent("timed-five", "process", 5, base.Add(time.Minute)),
		searchFilterEvent("timed-sixty", "process", 60, base.Add(2*time.Minute)),
		{
			EventID:     "untimed-ten",
			ObjectID:    "untimed-ten-object",
			Ts:          timeline.UntimedTimestamp(),
			TsPrecision: timeline.UntimedTsPrecision,
			TimeKind:    timeline.UntimedTimeKind,
			ObjectType:  "PROCESS",
			Title:       "untimed process",
			Entity:      "untimed process",
			Score:       10,
		},
		{
			EventID:     "untimed-other-type",
			ObjectID:    "untimed-other-object",
			Ts:          timeline.UntimedTimestamp(),
			TsPrecision: timeline.UntimedTsPrecision,
			TimeKind:    timeline.UntimedTimeKind,
			ObjectType:  "log line",
			Title:       "untimed log line",
			Entity:      "untimed log line",
			Score:       0,
		},
	} {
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

	maxScore := 10.0
	result, err := engine.GetEvents(EventsFilter{
		From:                  base.Add(-time.Minute).Format(time.RFC3339),
		To:                    base.Add(3 * time.Minute).Format(time.RFC3339),
		IncludeUntimed:        true,
		IncludeUntimedInRange: true,
		ObjectType:            " process ",
		MaxScore:              &maxScore,
		Limit:                 10,
	})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	want := []string{"timed-zero", "timed-five", "untimed-ten"}
	if len(result.Events) != len(want) {
		t.Fatalf("events = %#v, want IDs %#v", result.Events, want)
	}
	for i, event := range result.Events {
		if event.EventID != want[i] {
			t.Fatalf("event %d = %q, want %q", i, event.EventID, want[i])
		}
	}

	maxScore = 0
	zeroOnly, err := engine.GetEvents(EventsFilter{
		From:       base.Add(-time.Minute).Format(time.RFC3339),
		To:         base.Add(3 * time.Minute).Format(time.RFC3339),
		ObjectType: "PROCESS",
		MaxScore:   &maxScore,
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("GetEvents(max score zero) error = %v", err)
	}
	if len(zeroOnly.Events) != 1 || zeroOnly.Events[0].EventID != "timed-zero" {
		t.Fatalf("max_score=0 events = %#v, want timed-zero only", zeroOnly.Events)
	}
}

func searchFilterEvent(eventID, objectType string, score int, timestamp time.Time) timeline.Event {
	return timeline.Event{
		EventID:     eventID,
		ObjectID:    eventID + "-object",
		Ts:          timestamp,
		TsPrecision: "second",
		TimeKind:    "STARTED",
		ObjectType:  objectType,
		Title:       eventID,
		Entity:      eventID,
		Score:       score,
	}
}
