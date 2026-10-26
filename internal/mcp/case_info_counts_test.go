package mcp

import (
	"encoding/json"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

type caseInfoCounts struct {
	SourceRecords       int64 `json:"source_records"`
	TimelineTimedRows   int64 `json:"timeline_timed_rows"`
	ObservationOnlyRows int64 `json:"observation_only_rows"`
	FullyUntimedRows    int64 `json:"fully_untimed_rows"`
}

// TestGetCaseInfoReportsRecordedAndDerivedCounts pins the record and row
// counts of get_case_info. Metadata written before the importer counted
// source records and split the rows by time has neither, and get_case_info
// derives them as /api/meta and the case list do.
func TestGetCaseInfoReportsRecordedAndDerivedCounts(t *testing.T) {
	handler := newContractHandler(t)
	for _, test := range []struct {
		name   string
		counts timeline.CaseMeta
		want   caseInfoCounts
	}{
		{
			name: "counts recorded by the importer",
			counts: timeline.CaseMeta{
				InputLines: 4, SourceRecords: 3, TimelineRows: 6, UntimedRows: 2,
				TimelineTimedRows: 4, ObservationOnlyRows: 1, FullyUntimedRows: 1,
			},
			want: caseInfoCounts{SourceRecords: 3, TimelineTimedRows: 4, ObservationOnlyRows: 1, FullyUntimedRows: 1},
		},
		{
			name:   "no source records and no time split",
			counts: timeline.CaseMeta{InputLines: 4, TimelineRows: 6, UntimedRows: 2},
			want:   caseInfoCounts{SourceRecords: 4, TimelineTimedRows: 4, FullyUntimedRows: 2},
		},
		{
			name:   "no source records",
			counts: timeline.CaseMeta{InputLines: 5, TimelineRows: 3, TimelineTimedRows: 3},
			want:   caseInfoCounts{SourceRecords: 5, TimelineTimedRows: 3},
		},
		{
			name:   "no time split",
			counts: timeline.CaseMeta{InputLines: 3, SourceRecords: 2, TimelineRows: 5, UntimedRows: 1},
			want:   caseInfoCounts{SourceRecords: 2, TimelineTimedRows: 4, FullyUntimedRows: 1},
		},
		{
			name:   "observation-only rows are a recorded time split",
			counts: timeline.CaseMeta{InputLines: 2, SourceRecords: 2, TimelineRows: 2, UntimedRows: 2, ObservationOnlyRows: 2},
			want:   caseInfoCounts{SourceRecords: 2, ObservationOnlyRows: 2},
		},
		{
			name: "no rows",
			want: caseInfoCounts{},
		},
		{
			// The import summary already counts it this way.
			name:   "blank lines are not source records",
			counts: timeline.CaseMeta{InputLines: 6, BlankLines: 2, TimelineRows: 4},
			want:   caseInfoCounts{SourceRecords: 4, TimelineTimedRows: 4},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			writeCaseInfoCounts(t, handler, test.counts)
			result := dispatchTool(t, handler, "get_case_info", nil)
			if result.IsError || result.RPCError != "" {
				t.Fatalf("get_case_info = %.300q", result.Text)
			}
			var got caseInfoCounts
			if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
				t.Fatalf("decode get_case_info: %v", err)
			}
			if got != test.want {
				t.Fatalf("get_case_info counts = %+v, want %+v", got, test.want)
			}
		})
	}
}

// writeCaseInfoCounts replaces the record and row counts in the case
// metadata of handler with those of counts.
func writeCaseInfoCounts(t *testing.T, handler *Handler, counts timeline.CaseMeta) {
	t.Helper()
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.InputLines = counts.InputLines
	meta.BlankLines = counts.BlankLines
	meta.SourceRecords = counts.SourceRecords
	meta.TimelineRows = counts.TimelineRows
	meta.UntimedRows = counts.UntimedRows
	meta.TimelineTimedRows = counts.TimelineTimedRows
	meta.ObservationOnlyRows = counts.ObservationOnlyRows
	meta.FullyUntimedRows = counts.FullyUntimedRows
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}
}
