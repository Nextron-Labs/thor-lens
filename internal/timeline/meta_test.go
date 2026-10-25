package timeline

import "testing"

func TestCaseMetaNormalizedSourceCounts(t *testing.T) {
	for _, test := range []struct {
		name string
		meta CaseMeta
		want SourceCounts
	}{
		{
			name: "counts recorded by the importer",
			meta: CaseMeta{
				InputLines: 4, SourceRecords: 3, TimelineRows: 6, UntimedRows: 2,
				TimelineTimedRows: 4, ObservationOnlyRows: 1, FullyUntimedRows: 1,
			},
			want: SourceCounts{SourceRecords: 3, TimelineTimedRows: 4, FullyUntimedRows: 1},
		},
		{
			name: "no source records and no time split",
			meta: CaseMeta{InputLines: 4, TimelineRows: 6, UntimedRows: 2},
			want: SourceCounts{SourceRecords: 4, TimelineTimedRows: 4, FullyUntimedRows: 2},
		},
		{
			name: "blank lines are not source records",
			meta: CaseMeta{InputLines: 6, BlankLines: 2, TimelineRows: 4},
			want: SourceCounts{SourceRecords: 4, TimelineTimedRows: 4},
		},
		{
			name: "no time split",
			meta: CaseMeta{InputLines: 3, SourceRecords: 2, TimelineRows: 5, UntimedRows: 1},
			want: SourceCounts{SourceRecords: 2, TimelineTimedRows: 4, FullyUntimedRows: 1},
		},
		{
			name: "observation-only rows are a recorded time split",
			meta: CaseMeta{InputLines: 2, SourceRecords: 2, TimelineRows: 2, UntimedRows: 2, ObservationOnlyRows: 2},
			want: SourceCounts{SourceRecords: 2},
		},
		{
			name: "no rows",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := test.meta
			if got := meta.NormalizedSourceCounts(); got != test.want {
				t.Fatalf("NormalizedSourceCounts() = %+v, want %+v", got, test.want)
			}
			if meta.SourceRecords != test.meta.SourceRecords || meta.TimelineTimedRows != test.meta.TimelineTimedRows ||
				meta.FullyUntimedRows != test.meta.FullyUntimedRows {
				t.Fatalf("NormalizedSourceCounts() changed the metadata to %+v", meta)
			}
		})
	}
}
