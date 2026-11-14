package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// countWindowLines are timed rows before, inside and after an analyst window
// from 2026-01-09 to today plus seven days, and untimed rows.
var countWindowLines = append(append([]string(nil), rowBasisAuditLines...),
	`{"id":"file:future","object":{"type":"file","path":"C:\\future.exe"},"timestamps":{"MODIFIED":"2106-02-07T06:28:15Z"},"reasons":null}`,
)

// newCountWindowHandler returns a handler whose case keeps the analyst's
// Timeline window in ui_config.json: from 2026-01-09, at most seven days
// ahead of today.
func newCountWindowHandler(t *testing.T) *Handler {
	t.Helper()
	handler := newContractHandlerFromContent(t, strings.Join(countWindowLines, "\n")+"\n", "")
	config := `{"timeline_min_date":"2026-01-09T00:00:00Z","timeline_future_days":7}`
	if err := os.WriteFile(filepath.Join(handler.caseDir, "ui_config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return handler
}

// countSum adds the counts of a count tool's reply, wherever the tool puts
// them.
func countSum(t *testing.T, tool, text string) int64 {
	t.Helper()
	var reply struct {
		Counts []struct {
			Count int64 `json:"count"`
		} `json:"counts"`
		HostnameCounts map[string]int64 `json:"hostname_counts"`
		ObjectTypes    map[string]int64 `json:"object_types"`
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		t.Fatalf("decode %s: %v", tool, err)
	}
	var sum int64
	for _, count := range reply.Counts {
		sum += count.Count
	}
	for _, count := range reply.HostnameCounts {
		sum += count
	}
	for _, count := range reply.ObjectTypes {
		sum += count
	}
	return sum
}

// get_case_info reports the analyst's Timeline window beside the data
// bounds, so an agent can tell which rows the web UI's default view shows.
func TestCaseInfoReportsTheAnalystWindow(t *testing.T) {
	handler := newCountWindowHandler(t)
	before := time.Now().UTC()
	result := dispatchTool(t, handler, "get_case_info", nil)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_case_info failed: %#v", result)
	}
	var info struct {
		MinTs         *time.Time `json:"min_ts"`
		MaxTs         *time.Time `json:"max_ts"`
		AnalystWindow *struct {
			MinDate    string `json:"min_date"`
			MaxDate    string `json:"max_date"`
			FutureDays int    `json:"future_days"`
		} `json:"analyst_window"`
	}
	if err := json.Unmarshal([]byte(result.Text), &info); err != nil {
		t.Fatalf("decode get_case_info: %v", err)
	}
	if info.AnalystWindow == nil {
		t.Fatalf("get_case_info has no analyst_window: %.600s", result.Text)
	}
	window := *info.AnalystWindow
	maxDate, err := time.Parse(time.RFC3339, window.MaxDate)
	if window.MinDate != "2026-01-09T00:00:00Z" || window.FutureDays != 7 || err != nil ||
		maxDate.Before(before.AddDate(0, 0, 7).Truncate(time.Second)) || maxDate.After(time.Now().UTC().AddDate(0, 0, 7)) {
		t.Fatalf("analyst_window = %+v, want min_date 2026-01-09T00:00:00Z, future_days 7 and max_date today plus seven days", window)
	}
	if info.MinTs == nil || info.MaxTs == nil || info.MinTs.Year() != 1985 || info.MaxTs.Year() != 2106 {
		t.Fatalf("data bounds min_ts %v, max_ts %v; want 1985 and 2106", info.MinTs, info.MaxTs)
	}
}

// The count and bucket tools count every row by default and, with window
// "analyst", only the untimed rows and the timed rows inside the analyst's
// window, as the web UI's default view does. The bucket tools no longer leave
// out the rows before 2000-01-01: by default they place every timed row.
func TestCountAndBucketToolsTakeTheAnalystWindow(t *testing.T) {
	handler := newCountWindowHandler(t)
	const all, inWindow = 8, 4 // 2 untimed + 2 rows of 2026-01-09

	for _, tool := range []string{"get_filtered_counts", "get_object_type_counts", "get_time_kind_counts", "get_hostname_counts"} {
		for _, test := range []struct {
			args map[string]any
			want int64
		}{
			{map[string]any{}, all},
			{map[string]any{"window": "all"}, all},
			{map[string]any{"window": "analyst"}, inWindow},
		} {
			result := dispatchTool(t, handler, tool, test.args)
			if result.IsError || result.RPCError != "" {
				t.Errorf("%s %v failed: %s%s", tool, test.args, result.Text, result.RPCError)
				continue
			}
			if got := countSum(t, tool, result.Text); got != test.want {
				t.Errorf("%s %v counts %d rows, want %d", tool, test.args, got, test.want)
			}
		}
	}

	type excluded struct {
		UntimedRows       int64  `json:"untimed_rows"`
		BeforeMinDateRows int64  `json:"before_min_date_rows"`
		AfterMaxDateRows  int64  `json:"after_max_date_rows"`
		MinDate           string `json:"min_date"`
	}
	for _, tool := range []string{"get_time_buckets", "get_buckets_by_type", "get_buckets_by_score"} {
		for _, test := range []struct {
			window       string
			wantBuckets  int64
			wantExcluded excluded
		}{
			{"all", 6, excluded{UntimedRows: 2}},
			{"analyst", 2, excluded{UntimedRows: 2, BeforeMinDateRows: 3, AfterMaxDateRows: 1, MinDate: "2026-01-09T00:00:00Z"}},
		} {
			args := map[string]any{"bucket": "year", "window": test.window}
			result := dispatchTool(t, handler, tool, args)
			if result.IsError || result.RPCError != "" {
				t.Errorf("%s %v failed: %s%s", tool, args, result.Text, result.RPCError)
				continue
			}
			var response struct {
				Buckets []struct {
					Count int64 `json:"count"`
					Total int64 `json:"total"`
				} `json:"buckets"`
				Excluded excluded `json:"excluded"`
			}
			if err := json.Unmarshal([]byte(result.Text), &response); err != nil {
				t.Fatalf("decode %s: %v", tool, err)
			}
			var rows int64
			for _, bucket := range response.Buckets {
				rows += bucket.Count + bucket.Total
			}
			if rows != test.wantBuckets || response.Excluded != test.wantExcluded {
				t.Errorf("%s window %s: %d bucket rows, excluded %+v; want %d and %+v",
					tool, test.window, rows, response.Excluded, test.wantBuckets, test.wantExcluded)
			}
		}
	}
}

// A window is all or analyst; anything else is refused before a query runs.
func TestCountWindowRejectsUnknownValues(t *testing.T) {
	handler := newCountWindowHandler(t)
	result := dispatchTool(t, handler, "get_filtered_counts", map[string]any{"window": "ui"})
	if !result.IsError || !strings.Contains(result.Text, "window") {
		t.Fatalf("get_filtered_counts window ui = %s, want a tool error that names window", fmt.Sprint(result.Text, result.RPCError))
	}
}
