package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestGetLogLineNeighborhoodIncludesTimedAndUntimedRowsByLineDistance(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	originA := `[{"target_id":"File:C:\\Logs\\access.log","relation_name":"origin","relation_type":"derived from"}]`
	originAB := `[{"target_id":"File:C:\\Logs\\other.log","relation_name":"origin"},{"target_id":"FILE:C:\\LOGS\\ACCESS.LOG","relation_name":"origin"}]`
	parentOnly := `[{"target_id":"File:C:\\Logs\\access.log","relation_name":"parent"}]`
	for _, event := range []timeline.Event{
		untimedLogLineEvent("pivot-id-kept", "pivot-object", 10, "pivot", originA),
		untimedLogLineEvent("before-id-kept", "before-object", 9, "before", originA),
		untimedLogLineEvent("after-id-kept", "after-object", 11, "after", originAB),
		untimedLogLineEvent("later-id-kept", "later-object", 12, "later", originA),
		untimedLogLineEvent("outside-radius", "outside-object", 20, "outside", originA),
		untimedLogLineEvent("different-origin", "different-object", 10, "different", `[{"target_id":"File:C:\\Logs\\different.log","relation_name":"origin"}]`),
		untimedLogLineEvent("parent-only", "parent-object", 10, "parent", parentOnly),
		{
			EventID:       "timed-log-line",
			ObjectID:      "timed-object",
			Ts:            time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC),
			TsPrecision:   "second",
			TimeKind:      "LOG_TIME",
			ObjectType:    "log line",
			RawObject:     `{"type":"log line","line_index":10,"line":"timed"}`,
			RawReferences: originA,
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

	result, err := engine.GetLogLineNeighborhood("pivot-id-kept", 2, 10, false)
	if err != nil {
		t.Fatalf("GetLogLineNeighborhood() error = %v", err)
	}
	if result.Pivot.EventID != "pivot-id-kept" || result.PivotLineIndex != 10 || result.PivotLine != "pivot" {
		t.Fatalf("pivot metadata = %#v", result)
	}
	if len(result.OriginIDs) != 1 || result.OriginIDs[0] != `file:c:\logs\access.log` {
		t.Fatalf("origin IDs = %#v", result.OriginIDs)
	}
	if result.Total != 4 || result.HasMore || result.IncludesPivot {
		t.Fatalf("result bounds = total %d, has_more %v, includes_pivot %v", result.Total, result.HasMore, result.IncludesPivot)
	}

	wantIDs := []string{"timed-log-line", "before-id-kept", "after-id-kept", "later-id-kept"}
	wantOffsets := []int64{0, -1, 1, 2}
	for i, neighbor := range result.Neighbors {
		if neighbor.Event.EventID != wantIDs[i] {
			t.Fatalf("neighbor %d event ID = %q, want %q", i, neighbor.Event.EventID, wantIDs[i])
		}
		if neighbor.LineOffset != wantOffsets[i] || neighbor.LineDistance != absInt64(wantOffsets[i]) {
			t.Fatalf("neighbor %d offset/distance = %d/%d", i, neighbor.LineOffset, neighbor.LineDistance)
		}
		if len(neighbor.SharedOriginIDs) != 1 || neighbor.SharedOriginIDs[0] != `file:c:\logs\access.log` {
			t.Fatalf("neighbor %d shared origins = %#v", i, neighbor.SharedOriginIDs)
		}
	}

	// A timed row is an equally valid pivot and still returns untimed source
	// lines from the same origin.
	timedResult, err := engine.GetLogLineNeighborhood("timed-log-line", 1, 10, false)
	if err != nil {
		t.Fatalf("GetLogLineNeighborhood(timed pivot) error = %v", err)
	}
	if timedResult.Pivot.TimeKind != "LOG_TIME" || timedResult.Total != 3 {
		t.Fatalf("timed pivot result = %#v", timedResult)
	}
	wantTimedPivotNeighbors := []string{"pivot-id-kept", "before-id-kept", "after-id-kept"}
	for i, eventID := range wantTimedPivotNeighbors {
		if timedResult.Neighbors[i].Event.EventID != eventID {
			t.Fatalf("timed pivot neighbor %d = %q, want %q", i, timedResult.Neighbors[i].Event.EventID, eventID)
		}
	}
}

func TestGetUntimedLogLineNeighborhoodCompatibilityWrapperLimitAndIncludePivot(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	origin := `[{"target_id":"File:/var/log/access.log","relation_name":"origin"}]`
	for _, event := range []timeline.Event{
		untimedLogLineEvent("line-4", "object-4", 4, "four", origin),
		untimedLogLineEvent("line-5", "object-5", 5, "five", origin),
		untimedLogLineEvent("line-6", "object-6", 6, "six", origin),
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

	result, err := engine.GetUntimedLogLineNeighborhood("line-5", 1, 1, true)
	if err != nil {
		t.Fatalf("GetUntimedLogLineNeighborhood() error = %v", err)
	}
	if result.Total != 3 || !result.HasMore || !result.IncludesPivot || len(result.Neighbors) != 1 {
		t.Fatalf("bounded result = %#v", result)
	}
	if got := result.Neighbors[0]; got.Event.EventID != "line-5" || got.LineOffset != 0 || got.LineDistance != 0 {
		t.Fatalf("first result = %#v, want included pivot", got)
	}
}

func TestGetLogLineNeighborhoodRejectsPivotWithoutOrigin(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	for _, event := range []timeline.Event{
		untimedLogLineEvent("no-origin", "no-origin-object", 1, "line", `[]`),
		{
			EventID:     "not-log-line",
			ObjectID:    "not-log-line-object",
			Ts:          time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC),
			TsPrecision: "second",
			TimeKind:    "CREATED",
			ObjectType:  "file",
		},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("Write(%q) error = %v", event.EventID, err)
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

	_, err = engine.GetLogLineNeighborhood("no-origin", 10, 10, false)
	if !errors.Is(err, ErrLogLinePivotMissingOrigin) {
		t.Fatalf("error = %v, want ErrLogLinePivotMissingOrigin", err)
	}
	_, err = engine.GetLogLineNeighborhood("not-log-line", 10, 10, false)
	if !errors.Is(err, ErrLogLinePivotNotLogLine) || !errors.Is(err, ErrLogLinePivotNotUntimed) {
		t.Fatalf("error = %v, want new sentinel and compatibility alias", err)
	}
}

func TestParseOriginReferenceIDsSupportsScalarAndPluralRelationNames(t *testing.T) {
	got := parseOriginReferenceIDs(`{"target_id":"File:C:\\Logs\\Access.log","relation_names":["derived from","ORIGIN"]}`)
	if len(got) != 1 || got[0] != `file:c:\logs\access.log` {
		t.Fatalf("origin IDs = %#v", got)
	}
}

func untimedLogLineEvent(eventID, objectID string, lineIndex int64, line, references string) timeline.Event {
	return timeline.Event{
		EventID:       eventID,
		ObjectID:      objectID,
		Ts:            timeline.UntimedTimestamp(),
		TsPrecision:   timeline.UntimedTsPrecision,
		TimeKind:      timeline.UntimedTimeKind,
		ObjectType:    "log line",
		Title:         line,
		Entity:        line,
		RawObject:     `{"type":"log line","line_index":` + formatInt64(lineIndex) + `,"line":"` + line + `"}`,
		RawReferences: references,
	}
}

func formatInt64(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
