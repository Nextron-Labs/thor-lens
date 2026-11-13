package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// exclusionMatches is what the preview and the hidden-rows route answer.
type exclusionMatches struct {
	Pattern        string   `json:"pattern"`
	HiddenEvents   int64    `json:"hidden_events"`
	TotalEvents    int64    `json:"total_events"`
	HiddenMaxScore *float64 `json:"hidden_max_score"`
	CountBasis     string   `json:"count_basis"`
}

func hiddenScore(value float64) *float64 { return &value }

// The preview counts the timeline rows one pattern would hide, as
// add_exclusion_filter reports them, without saving it. The saved filters do
// not change the count. The fixture's rows are file-0.exe (score 70),
// file-1.exe (80) and file-2.exe (90), all under C:\Temp.
func TestPreviewExclusionFilterCountsWithoutSaving(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	addExclusionFilter(t, routes, `{"pattern":"file-2.exe"}`)

	for _, test := range []struct {
		pattern string
		want    exclusionMatches
	}{
		{" file-1.exe ", exclusionMatches{Pattern: "file-1.exe", HiddenEvents: 1, TotalEvents: 3, HiddenMaxScore: hiddenScore(80)}},
		{`C:\Temp\`, exclusionMatches{Pattern: `C:\Temp\`, HiddenEvents: 3, TotalEvents: 3, HiddenMaxScore: hiddenScore(90)}},
		{"FILE-0", exclusionMatches{Pattern: "FILE-0", HiddenEvents: 1, TotalEvents: 3, HiddenMaxScore: hiddenScore(70)}},
		{"no-such-file", exclusionMatches{Pattern: "no-such-file", HiddenEvents: 0, TotalEvents: 3}},
	} {
		t.Run(test.pattern, func(t *testing.T) {
			var got exclusionMatches
			requireRouteOK(t, routes, http.MethodGet, "/api/exclusion-filters/preview?pattern="+url.QueryEscape(test.pattern), "", &got)
			test.want.CountBasis = "timeline_rows"
			if !sameExclusionMatches(got, test.want) {
				t.Fatalf("preview %q = %s, want %s", test.pattern, describeMatches(got), describeMatches(test.want))
			}
		})
	}
	if filters := listExclusionFilters(t, routes); len(filters) != 1 || filters[0].Pattern != "file-2.exe" {
		t.Fatalf("filters after the previews = %#v, want only file-2.exe", filters)
	}
}

func TestPreviewExclusionFilterValidatesThePattern(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	for _, test := range []struct{ name, query, message string }{
		{"missing pattern", "", "exclusion pattern is required"},
		{"blank pattern", "?pattern=%20%20", "exclusion pattern is required"},
		{"1001 characters", "?pattern=" + strings.Repeat("q", 1001), "exclusion pattern is 1001 bytes after trimming blanks; the limit is 1000"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireRouteError(t, routes, http.MethodGet, "/api/exclusion-filters/preview"+test.query, "", http.StatusBadRequest, test.message)
		})
	}
}

// The hidden-rows route counts the rows the saved filters hide together: a
// row that two filters match counts once.
func TestExclusionFiltersHiddenCountsTheSavedFiltersTogether(t *testing.T) {
	_, routes, _ := newRouteTestServer(t)
	hidden := func() exclusionMatches {
		t.Helper()
		var got exclusionMatches
		requireRouteOK(t, routes, http.MethodGet, "/api/exclusion-filters/hidden", "", &got)
		return got
	}

	if got, want := hidden(), (exclusionMatches{TotalEvents: 3, CountBasis: "timeline_rows"}); !sameExclusionMatches(got, want) {
		t.Fatalf("hidden without filters = %s, want %s", describeMatches(got), describeMatches(want))
	}
	addExclusionFilter(t, routes, `{"pattern":"file-1"}`)
	addExclusionFilter(t, routes, `{"pattern":"file-1.exe"}`)
	if got, want := hidden(), (exclusionMatches{HiddenEvents: 1, TotalEvents: 3, HiddenMaxScore: hiddenScore(80), CountBasis: "timeline_rows"}); !sameExclusionMatches(got, want) {
		t.Fatalf("hidden by two filters on one row = %s, want %s", describeMatches(got), describeMatches(want))
	}
	addExclusionFilter(t, routes, `{"pattern":"file-0"}`)
	if got, want := hidden(), (exclusionMatches{HiddenEvents: 2, TotalEvents: 3, HiddenMaxScore: hiddenScore(80), CountBasis: "timeline_rows"}); !sameExclusionMatches(got, want) {
		t.Fatalf("hidden by three filters = %s, want %s", describeMatches(got), describeMatches(want))
	}
}

func sameExclusionMatches(got, want exclusionMatches) bool {
	if (got.HiddenMaxScore == nil) != (want.HiddenMaxScore == nil) {
		return false
	}
	if got.HiddenMaxScore != nil && *got.HiddenMaxScore != *want.HiddenMaxScore {
		return false
	}
	got.HiddenMaxScore, want.HiddenMaxScore = nil, nil
	return got == want
}

func describeMatches(matches exclusionMatches) string {
	maxScore := "null"
	if matches.HiddenMaxScore != nil {
		maxScore = fmt.Sprint(*matches.HiddenMaxScore)
	}
	return fmt.Sprintf("{pattern %q, hidden %d of %d, highest score %s, basis %q}",
		matches.Pattern, matches.HiddenEvents, matches.TotalEvents, maxScore, matches.CountBasis)
}
