package storage

import "testing"

func TestDecideTagRevert(t *testing.T) {
	tests := []struct {
		name  string
		facts tagRevertFacts
		want  tagRevertAction
	}{
		{"created by a run", tagRevertFacts{created: true, recorded: true}, tagRemove},
		{"another run claims it", tagRevertFacts{otherRunClaims: true, created: true, recorded: true}, tagPreserve},
		{"another run claims it, legacy records", tagRevertFacts{otherRunClaims: true}, tagPreserve},
		{"existed before any run claimed it", tagRevertFacts{recorded: true}, tagPreserve},
		{"legacy records only", tagRevertFacts{}, tagSkip},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := decideTagRevert(test.facts); got != test.want {
				t.Fatalf("decideTagRevert(%+v) = %v, want %v", test.facts, got, test.want)
			}
		})
	}
}

func TestDecideBookmarkRevert(t *testing.T) {
	label := func(value string) *string { return &value }
	// current is a bookmark the run labelled last.
	current := bookmarkRevertFacts{exists: true, label: "run label", latestRunID: "run-1", latestValue: "run label"}
	with := func(change func(*bookmarkRevertFacts)) bookmarkRevertFacts {
		facts := current
		change(&facts)
		return facts
	}
	tests := []struct {
		name  string
		facts bookmarkRevertFacts
		want  bookmarkRevert
	}{
		{
			name:  "bookmark gone",
			facts: bookmarkRevertFacts{latestRunID: "run-1", baseline: &bookmarkBaseline{}},
			want:  bookmarkRevert{action: bookmarkPassOver},
		},
		{
			name:  "no open record",
			facts: with(func(f *bookmarkRevertFacts) { f.latestRunID, f.latestValue = "", "" }),
			want:  bookmarkRevert{action: bookmarkPreserve},
		},
		{
			name: "another run labelled it later",
			facts: with(func(f *bookmarkRevertFacts) {
				f.label, f.latestRunID, f.latestValue = "later label", "run-2", "later label"
				f.otherRunLabel = label("later label")
			}),
			want: bookmarkRevert{action: bookmarkPreserve},
		},
		{
			name:  "relabelled without attribution",
			facts: with(func(f *bookmarkRevertFacts) { f.label = "relabelled" }),
			want:  bookmarkRevert{action: bookmarkPreserve},
		},
		{
			name: "another run's earlier label",
			facts: with(func(f *bookmarkRevertFacts) {
				f.otherRunLabel = label("earlier label")
				f.baseline = &bookmarkBaseline{}
			}),
			want: bookmarkRevert{action: bookmarkRestore, label: "earlier label"},
		},
		{
			name:  "label from before the changes",
			facts: with(func(f *bookmarkRevertFacts) { f.baseline = &bookmarkBaseline{exists: true, label: "before"} }),
			want:  bookmarkRevert{action: bookmarkRestore, label: "before"},
		},
		{
			name:  "empty label from before the changes",
			facts: with(func(f *bookmarkRevertFacts) { f.baseline = &bookmarkBaseline{exists: true} }),
			want:  bookmarkRevert{action: bookmarkRestore},
		},
		{
			name:  "no bookmark before the changes",
			facts: with(func(f *bookmarkRevertFacts) { f.baseline = &bookmarkBaseline{} }),
			want:  bookmarkRevert{action: bookmarkRemove},
		},
		{
			name:  "legacy records only",
			facts: current,
			want:  bookmarkRevert{action: bookmarkSkip},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := decideBookmarkRevert("run-1", test.facts); got != test.want {
				t.Fatalf("decideBookmarkRevert(%+v) = %+v, want %+v", test.facts, got, test.want)
			}
		})
	}
}
