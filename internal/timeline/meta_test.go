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

func TestSplitSampleScanID(t *testing.T) {
	for _, test := range []struct {
		scanID, base, sample string
		ok                   bool
	}{
		{"S-e6Zf4XwENfo-3", "S-e6Zf4XwENfo", "3", true},
		{"S-e6Zf4XwENfo-1002", "S-e6Zf4XwENfo", "1002", true},
		// The split is at the last hyphen, so a base may hold one.
		{"S-abc-12-7", "S-abc-12", "7", true},
		{"S-e6Zf4XwENfo", "", "", false},
		{"S-e6Zf4XwENfo-", "", "", false},
		{"S-e6Zf4XwENfo-3a", "", "", false},
		{"S-e6Zf4XwENfo--3", "S-e6Zf4XwENfo-", "3", true},
		{"-3", "", "", false},
		{"S-1234567890123456789", "", "", false},
		{"", "", "", false},
	} {
		base, sample, ok := SplitSampleScanID(test.scanID)
		if base != test.base || sample != test.sample || ok != test.ok {
			t.Errorf("SplitSampleScanID(%q) = %q, %q, %t; want %q, %q, %t",
				test.scanID, base, sample, ok, test.base, test.sample, test.ok)
		}
	}
}

func TestSampleScanIDSources(t *testing.T) {
	var none *IngestionMeta
	if got := none.SampleScanIDSources(); got != nil {
		t.Errorf("no metadata: %v, want nil", got)
	}
	meta := &IngestionMeta{Sources: []IngestionSourceMeta{
		{SourceEvidence: SourceEvidence{Name: "web-01_S-a.jsonl", ScanID: "S-a", SampleScanIDs: true}},
		{SourceEvidence: SourceEvidence{Name: "host_scan.jsonl", ScanID: "scan"}},
	}}
	got := meta.SampleScanIDSources()
	if len(got) != 1 || got["web-01_S-a.jsonl"] != "S-a" {
		t.Errorf("sources = %v, want only the one with sample scan IDs", got)
	}
}
