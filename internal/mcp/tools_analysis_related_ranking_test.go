package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// relatedBranchSummary is one branch of a find_related_events result. HasMore
// is a pointer so that a missing field is told apart from false.
type relatedBranchSummary struct {
	Events []struct {
		ObjectID   string `json:"object_id"`
		MatchBasis string `json:"match_basis"`
	} `json:"events"`
	Count   int    `json:"count"`
	HasMore *bool  `json:"has_more"`
	Reason  string `json:"reason"`
}

type relatedRankingResponse struct {
	ReferenceMatches relatedBranchSummary `json:"reference_matches"`
	EntityMatches    relatedBranchSummary `json:"entity_matches"`
	TemporalMatches  relatedBranchSummary `json:"temporal_matches"`
	TotalRelated     int                  `json:"total_related"`
}

func (b relatedBranchSummary) objectIDs() []string {
	ids := make([]string, len(b.Events))
	for i, event := range b.Events {
		ids[i] = event.ObjectID
	}
	return ids
}

func (b relatedBranchSummary) matchBases() []string {
	bases := make([]string, len(b.Events))
	for i, event := range b.Events {
		bases[i] = event.MatchBasis
	}
	return bases
}

func findRelated(t *testing.T, handler *Handler, args map[string]any) relatedRankingResponse {
	t.Helper()
	var response relatedRankingResponse
	result, err := callTool(handler, "find_related_events", args)
	decodeToolResult(t, mustCall(t, result, err), &response)
	return response
}

func fileAuditLine(objectID, path, modified, references string) string {
	if references == "" {
		references = "null"
	}
	return fmt.Sprintf(`{"id":%q,"object":{"type":"file","path":%q},"timestamps":{"MODIFIED":%q},"reasons":null,"references":%s}`,
		objectID, path, modified, references)
}

// An entity with more rows than the limit must contribute the rows nearest to
// the pivot, not the earliest rows of the case. Events that only mention the
// entity text come after every event of the entity itself.
func TestFindRelatedEntityMatchesAreNearestNotEarliest(t *testing.T) {
	start := time.Date(2026, 1, 13, 0, 0, 0, 0, time.UTC)
	lines := make([]string, 0, 84)
	for i := 0; i < 80; i++ {
		modified := start.Add(time.Duration(i) * 10 * time.Minute).Format(time.RFC3339)
		lines = append(lines, fileAuditLine(fmt.Sprintf("entity-%02d", i+1), `C:\Cases\shared.exe`, modified, ""))
	}
	pivotTime := start.Add(69 * 10 * time.Minute)
	lone := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	lines = append(lines,
		// Their paths contain the entity text, so they are text matches only.
		fileAuditLine("shared-copy", `C:\Cases\shared.exe.bak`, pivotTime.Add(5*time.Minute).Format(time.RFC3339), ""),
		fileAuditLine("lone-copy", `C:\Cases\lone.dll.bak`, lone.Add(time.Hour).Format(time.RFC3339), ""),
		fileAuditLine("lone-1", `C:\Cases\lone.dll`, lone.Format(time.RFC3339), ""),
		fileAuditLine("lone-2", `C:\Cases\lone.dll`, lone.Add(2*time.Hour).Format(time.RFC3339), ""),
	)
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")

	// The rows are ten minutes apart, so a one-minute window leaves the
	// temporal branch empty and every slot goes to entity matches. The exact
	// matches fill all four, so the nearer text match is not listed.
	response := findRelated(t, handler, map[string]any{
		"event_id":            eventIDForObject(t, handler, "entity-70"),
		"time_window_minutes": 1,
		"limit":               4,
	})
	want := []string{"entity-69", "entity-71", "entity-68", "entity-72"}
	if got := response.EntityMatches.objectIDs(); !equalStrings(got, want) {
		t.Errorf("entity matches = %v, want the four rows nearest the pivot %v", got, want)
	}
	if got, want := response.EntityMatches.matchBases(), []string{"exact_entity", "exact_entity", "exact_entity", "exact_entity"}; !equalStrings(got, want) {
		t.Errorf("entity match_basis = %v, want %v", got, want)
	}
	if response.TemporalMatches.Count != 0 {
		t.Errorf("temporal matches = %v, want none in a one-minute window", response.TemporalMatches.objectIDs())
	}

	// With room left, the text match follows the exact match, although it is
	// nearer to the pivot.
	response = findRelated(t, handler, map[string]any{
		"event_id":            eventIDForObject(t, handler, "lone-1"),
		"time_window_minutes": 1,
		"limit":               4,
	})
	if got, want := response.EntityMatches.objectIDs(), []string{"lone-2", "lone-copy"}; !equalStrings(got, want) {
		t.Errorf("entity matches of lone-1 = %v, want %v", got, want)
	}
	if got, want := response.EntityMatches.matchBases(), []string{"exact_entity", "text"}; !equalStrings(got, want) {
		t.Errorf("entity match_basis of lone-1 = %v, want %v", got, want)
	}
}

// Every branch says whether it left matching events out.
func TestFindRelatedReportsTruncation(t *testing.T) {
	pivotTime := time.Date(2026, 1, 13, 10, 0, 0, 0, time.UTC)
	at := func(offset time.Duration) string { return pivotTime.Add(offset).Format(time.RFC3339) }
	lines := []string{
		fileAuditLine("pivot-object", `C:\Cases\pivot.exe`, at(0), `[{"target_id":"ref-target"}]`),
		fileAuditLine("ref-target", `C:\Cases\target.dll`, at(-72*time.Hour), ""),
		fileAuditLine("referrer", `C:\Cases\referrer.lnk`, at(-96*time.Hour), `[{"target_id":"pivot-object"}]`),
	}
	// Six rows of the pivot's entity, hours away, and six other rows within
	// minutes of the pivot.
	for i, offset := range []time.Duration{-3, -2, -1, 1, 2, 3} {
		lines = append(lines,
			fileAuditLine(fmt.Sprintf("entity-%d", i+1), `C:\Cases\pivot.exe`, at(offset*time.Hour), ""),
			fileAuditLine(fmt.Sprintf("near-%d", i+1), fmt.Sprintf(`C:\Cases\near-%d.bin`, i+1), at(offset*time.Minute), ""),
		)
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	pivotID := eventIDForObject(t, handler, "pivot-object")

	type branchWant struct {
		count   int
		hasMore bool
	}
	for _, test := range []struct {
		limit, referenceLimit       int
		reference, entity, temporal branchWant
	}{
		// Everything fits: no branch left anything out.
		{limit: 50, reference: branchWant{2, false}, entity: branchWant{6, false}, temporal: branchWant{6, false}},
		// Two reference matches leave three slots for the other branches.
		{limit: 5, reference: branchWant{2, false}, entity: branchWant{2, true}, temporal: branchWant{1, true}},
		// The reference matches alone exceed the limit; the other branches are
		// not searched, so they may hold more.
		{limit: 1, reference: branchWant{1, true}, entity: branchWant{0, true}, temporal: branchWant{0, true}},
		// reference_limit keeps room for the other branches: one reference
		// match, and the other two slots taken in turn.
		{limit: 3, referenceLimit: 1, reference: branchWant{1, true}, entity: branchWant{1, true}, temporal: branchWant{1, true}},
		// A reference_limit the matches do not reach changes nothing.
		{limit: 5, referenceLimit: 4, reference: branchWant{2, false}, entity: branchWant{2, true}, temporal: branchWant{1, true}},
		// A reference_limit above limit is limit.
		{limit: 1, referenceLimit: 50, reference: branchWant{1, true}, entity: branchWant{0, true}, temporal: branchWant{0, true}},
	} {
		name := fmt.Sprintf("limit %d", test.limit)
		arguments := map[string]any{"event_id": pivotID, "time_window_minutes": 30, "limit": test.limit}
		if test.referenceLimit > 0 {
			name += fmt.Sprintf(" reference_limit %d", test.referenceLimit)
			arguments["reference_limit"] = test.referenceLimit
		}
		t.Run(name, func(t *testing.T) {
			response := findRelated(t, handler, arguments)
			for _, branch := range []struct {
				name string
				got  relatedBranchSummary
				want branchWant
			}{
				{"reference_matches", response.ReferenceMatches, test.reference},
				{"entity_matches", response.EntityMatches, test.entity},
				{"temporal_matches", response.TemporalMatches, test.temporal},
			} {
				if branch.got.Count != branch.want.count {
					t.Errorf("%s.count = %d (%v), want %d", branch.name, branch.got.Count, branch.got.objectIDs(), branch.want.count)
				}
				if branch.got.HasMore == nil {
					t.Errorf("%s.has_more is missing", branch.name)
				} else if *branch.got.HasMore != branch.want.hasMore {
					t.Errorf("%s.has_more = %v, want %v", branch.name, *branch.got.HasMore, branch.want.hasMore)
				}
			}
			if test.limit == 1 && response.EntityMatches.Reason == "" {
				t.Errorf("entity_matches.reason is empty, want why the branch was not searched")
			}
			if test.limit > 1 && (response.EntityMatches.Reason != "" || response.TemporalMatches.Reason != "") {
				t.Errorf("entity_matches.reason = %q, temporal_matches.reason = %q, want none for searched branches",
					response.EntityMatches.Reason, response.TemporalMatches.Reason)
			}
		})
	}
}
