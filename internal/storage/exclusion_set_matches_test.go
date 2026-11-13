package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// CountExclusionSetMatchesContext counts what the patterns hide together: a
// row that several match counts once, it agrees with
// CountExclusionMatchesContext for one pattern, and the rows the event list
// keeps under the same patterns are the others.
func TestCountExclusionSetMatchesCountsEachHiddenRowOnce(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	ts := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	for _, event := range []struct {
		id, entity string
		score      int
	}{
		{"a", `C:\Temp\dropper.exe`, 92},
		{"b", `C:\Temp\notes.txt`, 40},
		{"c", `C:\Windows\explorer.exe`, 10},
		{"untimed", `C:\Temp\cache.db`, 55},
	} {
		row := timeline.Event{
			EventID: event.id, ObjectID: event.id, Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: "file", Entity: event.entity, Title: event.entity, Score: event.score,
		}
		if event.id == "untimed" {
			row.Ts, row.TsPrecision, row.TimeKind = timeline.UntimedTimestamp(), timeline.UntimedTsPrecision, timeline.UntimedTimeKind
		}
		if err := writer.Write(row); err != nil {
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
	ctx := context.Background()
	maxScore := func(score float64) *float64 { return &score }

	for _, test := range []struct {
		name     string
		patterns []string
		hidden   int64
		maxScore *float64
	}{
		{"no patterns", nil, 0, nil},
		{"one pattern, timed and untimed rows", []string{`c:\temp\`}, 3, maxScore(92)},
		{"overlapping patterns", []string{`C:\Temp\`, "dropper", ".exe"}, 4, maxScore(92)},
		{"no match", []string{"no-such-file"}, 0, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := engine.CountExclusionSetMatchesContext(ctx, test.patterns)
			if err != nil {
				t.Fatalf("CountExclusionSetMatchesContext() error = %v", err)
			}
			if got.TotalRows != 4 || got.HiddenRows != test.hidden || !sameScore(got.MaxHiddenScore, test.maxScore) {
				t.Fatalf("CountExclusionSetMatchesContext(%q) = %d of %d hidden, highest %v; want %d of 4, highest %v",
					test.patterns, got.HiddenRows, got.TotalRows, scoreText(got.MaxHiddenScore), test.hidden, scoreText(test.maxScore))
			}
			kept, err := engine.GetEventsContext(ctx, EventsFilter{IncludeUntimed: true, ExclusionPatterns: test.patterns})
			if err != nil {
				t.Fatalf("GetEventsContext() error = %v", err)
			}
			if kept.Total != got.TotalRows-got.HiddenRows {
				t.Fatalf("the event list keeps %d rows under %q, want the %d not hidden", kept.Total, test.patterns, got.TotalRows-got.HiddenRows)
			}
			if len(test.patterns) != 1 {
				return
			}
			single, err := engine.CountExclusionMatchesContext(ctx, test.patterns[0])
			if err != nil {
				t.Fatalf("CountExclusionMatchesContext() error = %v", err)
			}
			if single.TotalRows != got.TotalRows || single.HiddenRows != got.HiddenRows || !sameScore(single.MaxHiddenScore, got.MaxHiddenScore) {
				t.Fatalf("CountExclusionMatchesContext(%q) = %+v, want what the set counts", test.patterns[0], *single)
			}
		})
	}
}

func sameScore(a, b *float64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func scoreText(score *float64) any {
	if score == nil {
		return "none"
	}
	return *score
}
