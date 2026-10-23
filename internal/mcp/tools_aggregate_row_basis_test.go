package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// rowBasisAuditLines holds timed rows dated after the bucket tools' minimum
// date, rows dated 1985 (old or timestomped files) and untimed rows, each in
// two object types.
var rowBasisAuditLines = []string{
	`{"id":"file:recent-a","object":{"type":"file","path":"C:\\recent-a.exe"},"timestamps":{"MODIFIED":"2026-01-08T10:00:00Z"},"reasons":[{"signature":{"score":70}}]}`,
	`{"id":"file:recent-b","object":{"type":"file","path":"C:\\recent-b.exe"},"timestamps":{"MODIFIED":"2026-01-09T12:00:00Z"},"reasons":null}`,
	`{"id":"process:recent","object":{"type":"process","name":"recent.exe","command_line":"recent.exe"},"timestamps":{"CREATED":"2026-01-09T12:30:00Z"},"reasons":null}`,
	`{"id":"file:old","object":{"type":"file","path":"C:\\old.exe"},"timestamps":{"MODIFIED":"1985-03-01T08:00:00Z"},"reasons":null}`,
	`{"id":"process:old","object":{"type":"process","name":"old.exe","command_line":"old.exe"},"timestamps":{"CREATED":"1985-04-02T09:00:00Z"},"reasons":null}`,
	`{"id":"file:untimed","object":{"type":"file","path":"C:\\untimed.exe"},"timestamps":{},"reasons":null}`,
	`{"id":"process:untimed","object":{"type":"process","name":"untimed.exe","command_line":"untimed.exe"},"timestamps":{},"reasons":null}`,
}

type bucketToolExcluded struct {
	UntimedRows       int64  `json:"untimed_rows"`
	BeforeMinDateRows int64  `json:"before_min_date_rows"`
	MinDate           string `json:"min_date"`
}

type bucketToolResponse struct {
	Buckets []struct {
		Count int64 `json:"count"` // get_time_buckets, get_buckets_by_score
		Total int64 `json:"total"` // get_buckets_by_type
	} `json:"buckets"`
	CountBasis string              `json:"count_basis"`
	Excluded   *bucketToolExcluded `json:"excluded"`
}

// TestBucketTotalsReconcileWithExcludedCounts checks that every row the
// bucket tools leave out is accounted for: bucket rows plus the excluded
// untimed and pre-minimum-date rows equal what get_filtered_counts counts for
// the same range. Without the excluded counts an agent cannot tell that a
// histogram omits the 1985 rows that timeline triage looks for.
func TestBucketTotalsReconcileWithExcludedCounts(t *testing.T) {
	handler := newContractHandlerFromContent(t, strings.Join(rowBasisAuditLines, "\n")+"\n", "")
	const wideFrom, wideTo = "1900-01-01T00:00:00Z", "2100-01-01T00:00:00Z"

	tests := []struct {
		tool string
		args map[string]any
		// objectType selects the get_filtered_counts entry to reconcile with;
		// empty means all object types.
		objectType  string
		wantUntimed int64
		wantBefore  int64
	}{
		{"get_time_buckets", map[string]any{"bucket": "day"}, "", 2, 2},
		{"get_time_buckets", map[string]any{"bucket": "day", "object_type": "file"}, "file", 1, 1},
		{"get_buckets_by_type", map[string]any{"bucket": "day"}, "", 2, 2},
		{"get_buckets_by_score", map[string]any{"bucket": "day"}, "", 2, 2},
		// An explicit range already leaves untimed rows out of get_filtered_counts.
		{"get_time_buckets", map[string]any{"bucket": "year", "from": wideFrom, "to": wideTo}, "", 0, 2},
		{"get_buckets_by_type", map[string]any{"bucket": "year", "from": wideFrom, "to": wideTo}, "", 0, 2},
		{"get_buckets_by_score", map[string]any{"bucket": "year", "from": wideFrom, "to": wideTo}, "", 0, 2},
		// A range that starts after the minimum date has nothing before it.
		{"get_time_buckets", map[string]any{"bucket": "day", "from": "2026-01-01T00:00:00Z", "to": "2026-12-31T00:00:00Z"}, "", 0, 0},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s_%v", test.tool, test.args), func(t *testing.T) {
			countArgs := map[string]any{}
			for _, key := range []string{"from", "to"} {
				if value, ok := test.args[key]; ok {
					countArgs[key] = value
				}
			}
			counts := dispatchTool(t, handler, "get_filtered_counts", countArgs)
			if counts.IsError || counts.RPCError != "" {
				t.Fatalf("get_filtered_counts %v failed: %#v", countArgs, counts)
			}
			var filtered struct {
				ObjectTypes map[string]int64 `json:"object_types"`
			}
			if err := json.Unmarshal([]byte(counts.Text), &filtered); err != nil {
				t.Fatalf("decode get_filtered_counts: %v", err)
			}
			var wantRows int64
			for objectType, count := range filtered.ObjectTypes {
				if test.objectType == "" || objectType == test.objectType {
					wantRows += count
				}
			}

			result := dispatchTool(t, handler, test.tool, test.args)
			if result.IsError || result.RPCError != "" {
				t.Fatalf("%s %v failed: %#v", test.tool, test.args, result)
			}
			var response bucketToolResponse
			if err := json.Unmarshal([]byte(result.Text), &response); err != nil {
				t.Fatalf("decode %s: %v", test.tool, err)
			}
			var bucketRows int64
			for _, bucket := range response.Buckets {
				bucketRows += bucket.Count + bucket.Total
			}

			if response.Excluded == nil {
				t.Fatalf("%s %v has no excluded counts: its buckets hold %d of the %d %s that get_filtered_counts counts",
					test.tool, test.args, bucketRows, wantRows, response.CountBasis)
			}
			want := bucketToolExcluded{UntimedRows: test.wantUntimed, BeforeMinDateRows: test.wantBefore, MinDate: "2000-01-01T00:00:00Z"}
			if *response.Excluded != want {
				t.Errorf("excluded = %+v, want %+v", *response.Excluded, want)
			}
			if got := bucketRows + response.Excluded.UntimedRows + response.Excluded.BeforeMinDateRows; got != wantRows {
				t.Errorf("bucket rows %d + excluded %+v = %d, want get_filtered_counts' %d", bucketRows, *response.Excluded, got, wantRows)
			}
		})
	}
}

type summarizeResponse struct {
	TotalEvents     int64 `json:"total_events"`
	HighScoreCount  int64 `json:"high_score_count"`
	HighScoreEvents []struct {
		Score float64 `json:"score"`
	} `json:"high_score_events"`
	PeakActivity *struct {
		Bucket   string  `json:"bucket"`
		Count    int64   `json:"count"`
		MaxScore float64 `json:"max_score"`
	} `json:"peak_activity"`
	TextSummary string `json:"text_summary"`
}

func summarizeDay(t *testing.T, handler *Handler) summarizeResponse {
	t.Helper()
	result := dispatchTool(t, handler, "summarize_time_range", map[string]any{
		"from": "2026-01-08T00:00:00Z", "to": "2026-01-09T00:00:00Z",
	})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("summarize_time_range failed: %#v", result)
	}
	var response summarizeResponse
	if err := json.Unmarshal([]byte(result.Text), &response); err != nil {
		t.Fatalf("decode summarize_time_range: %v", err)
	}
	return response
}

// scoredFileLine returns an audit row for one file; a zero score means
// unscored.
func scoredFileLine(name, ts string, score int) string {
	reasons := "null"
	if score > 0 {
		reasons = fmt.Sprintf(`[{"signature":{"score":%d}}]`, score)
	}
	return fmt.Sprintf(`{"id":"file:%s","object":{"type":"file","path":"C:\\%s.exe"},"timestamps":{"MODIFIED":%q},"reasons":%s}`,
		name, name, ts, reasons)
}

// TestSummarizeHighScoreTotalNotCapped checks that high_score_count is the
// number of rows at or above 50 in the range, not the size of the ten-row
// sample in high_score_events, and that the text names the inclusive filter.
func TestSummarizeHighScoreTotalNotCapped(t *testing.T) {
	lines := make([]string, 0, 16)
	for i := 0; i < 13; i++ {
		lines = append(lines, scoredFileLine(fmt.Sprintf("high-%02d", i), fmt.Sprintf("2026-01-08T10:%02d:00Z", i), 60+i))
	}
	lines = append(lines,
		scoredFileLine("at-threshold", "2026-01-08T11:00:00Z", 50),
		scoredFileLine("below-threshold", "2026-01-08T11:05:00Z", 49),
		scoredFileLine("unscored", "2026-01-08T11:10:00Z", 0),
	)
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")

	response := summarizeDay(t, handler)
	if response.TotalEvents != 16 {
		t.Fatalf("total_events = %d, want 16", response.TotalEvents)
	}
	if response.HighScoreCount != 14 {
		t.Errorf("high_score_count = %d, want the 14 rows with score >= 50", response.HighScoreCount)
	}
	if len(response.HighScoreEvents) != 10 || response.HighScoreEvents[0].Score != 72 {
		t.Errorf("high_score_events = %+v, want the ten highest, starting at 72", response.HighScoreEvents)
	}
	if want := "High-score events (score >= 50): 14, top 10 listed\n"; !strings.Contains(response.TextSummary, want) {
		t.Errorf("text_summary = %q, want it to contain %q", response.TextSummary, want)
	}
}

// TestSummarizePeakByVolumeWhenUnscored checks that peak_activity is the
// hour with the most rows. It used to be the hour with the highest score,
// which for unscored evidence is simply the first hour.
func TestSummarizePeakByVolumeWhenUnscored(t *testing.T) {
	burst := func(prefix string, count, score int) []string {
		lines := make([]string, 0, count)
		for i := 0; i < count; i++ {
			lines = append(lines, scoredFileLine(fmt.Sprintf("%s-%02d", prefix, i), fmt.Sprintf("2026-01-08T12:%02d:00Z", i), score))
		}
		return lines
	}
	tests := []struct {
		name      string
		lines     []string
		wantCount int64
		wantMax   float64
		wantText  string
	}{
		{
			name:      "unscored",
			lines:     append([]string{scoredFileLine("lone", "2026-01-08T10:00:00Z", 0)}, burst("burst", 30, 0)...),
			wantCount: 30,
			wantText:  "Peak activity at: 2026-01-08T12:00:00Z (30 events, max score 0.0)\n",
		},
		{
			name:      "a single high score elsewhere",
			lines:     append([]string{scoredFileLine("lone", "2026-01-08T10:00:00Z", 90)}, burst("burst", 30, 0)...),
			wantCount: 30,
			wantText:  "Peak activity at: 2026-01-08T12:00:00Z (30 events, max score 0.0)\n",
		},
		{
			name: "equal volume goes to the higher score",
			lines: append([]string{
				scoredFileLine("early-a", "2026-01-08T10:00:00Z", 0),
				scoredFileLine("early-b", "2026-01-08T10:01:00Z", 0),
			}, burst("burst", 2, 40)...),
			wantCount: 2,
			wantMax:   40,
			wantText:  "Peak activity at: 2026-01-08T12:00:00Z (2 events, max score 40.0)\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := newContractHandlerFromContent(t, strings.Join(test.lines, "\n")+"\n", "")
			response := summarizeDay(t, handler)
			if response.PeakActivity == nil {
				t.Fatalf("peak_activity is missing: %s", response.TextSummary)
			}
			if response.PeakActivity.Bucket != "2026-01-08T12:00:00Z" || response.PeakActivity.Count != test.wantCount || response.PeakActivity.MaxScore != test.wantMax {
				t.Errorf("peak_activity = %+v, want bucket 2026-01-08T12:00:00Z with %d rows and max score %.0f",
					*response.PeakActivity, test.wantCount, test.wantMax)
			}
			if !strings.Contains(response.TextSummary, test.wantText) {
				t.Errorf("text_summary = %q, want it to contain %q", response.TextSummary, test.wantText)
			}
		})
	}
}
