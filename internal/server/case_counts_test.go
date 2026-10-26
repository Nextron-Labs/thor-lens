package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

type caseCounts struct {
	SourceRecords       int64 `json:"source_records"`
	TimelineTimedRows   int64 `json:"timeline_timed_rows"`
	ObservationOnlyRows int64 `json:"observation_only_rows"`
	FullyUntimedRows    int64 `json:"fully_untimed_rows"`
}

// caseCountsCases are the record and row counts that /api/meta and the case
// list report. Metadata written before the importer counted source records
// and split the rows by time has neither, and both surfaces derive them.
var caseCountsCases = []struct {
	name string
	meta timeline.CaseMeta
	want caseCounts
}{
	{
		name: "counts recorded by the importer",
		meta: timeline.CaseMeta{
			InputLines: 4, SourceRecords: 3, TimelineRows: 6, UntimedRows: 2,
			TimelineTimedRows: 4, ObservationOnlyRows: 1, FullyUntimedRows: 1,
		},
		want: caseCounts{SourceRecords: 3, TimelineTimedRows: 4, ObservationOnlyRows: 1, FullyUntimedRows: 1},
	},
	{
		name: "no source records and no time split",
		meta: timeline.CaseMeta{InputLines: 4, TimelineRows: 6, UntimedRows: 2},
		want: caseCounts{SourceRecords: 4, TimelineTimedRows: 4, FullyUntimedRows: 2},
	},
	{
		name: "no source records",
		meta: timeline.CaseMeta{InputLines: 5, TimelineRows: 3, TimelineTimedRows: 3},
		want: caseCounts{SourceRecords: 5, TimelineTimedRows: 3},
	},
	{
		name: "no time split",
		meta: timeline.CaseMeta{InputLines: 3, SourceRecords: 2, TimelineRows: 5, UntimedRows: 1},
		want: caseCounts{SourceRecords: 2, TimelineTimedRows: 4, FullyUntimedRows: 1},
	},
	{
		name: "observation-only rows are a recorded time split",
		meta: timeline.CaseMeta{InputLines: 2, SourceRecords: 2, TimelineRows: 2, UntimedRows: 2, ObservationOnlyRows: 2},
		want: caseCounts{SourceRecords: 2, ObservationOnlyRows: 2},
	},
	{
		name: "no rows",
		want: caseCounts{},
	},
	{
		// The import summary already counts it this way.
		name: "blank lines are not source records",
		meta: timeline.CaseMeta{InputLines: 6, BlankLines: 2, TimelineRows: 4},
		want: caseCounts{SourceRecords: 4, TimelineTimedRows: 4},
	},
}

func TestHandleMetaReportsRecordedAndDerivedCounts(t *testing.T) {
	for _, test := range caseCountsCases {
		t.Run(test.name, func(t *testing.T) {
			meta := test.meta
			handler := newMetaTestHandler(t, &meta)
			recorder := httptest.NewRecorder()
			handler.HandleMeta(recorder, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
			}
			var got caseCounts
			if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if got != test.want {
				t.Fatalf("/api/meta counts = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestCaseSummaryReportsRecordedAndDerivedCounts(t *testing.T) {
	for _, test := range caseCountsCases {
		t.Run(test.name, func(t *testing.T) {
			meta := test.meta
			summary := summaryFromMeta("case", &meta, caseListIngestionLists)
			got := caseCounts{
				SourceRecords:       summary.SourceRecords,
				TimelineTimedRows:   summary.TimelineTimedRows,
				ObservationOnlyRows: summary.ObservationOnlyRows,
				FullyUntimedRows:    summary.FullyUntimedRows,
			}
			if got != test.want {
				t.Fatalf("case summary counts = %+v, want %+v", got, test.want)
			}
		})
	}
}
