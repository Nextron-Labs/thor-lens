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
