package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type referenceCapToolResponse struct {
	ReferenceMatches struct {
		Events  []referenceRelatedResponse `json:"events"`
		Count   int                        `json:"count"`
		Warning string                     `json:"warning"`
	} `json:"reference_matches"`
}

// referenceCapFixture returns audit-trail lines for a source event that
// references targetCount distinct targets (ref-target-000, ref-target-001,
// ...), the events for the first and the last target, and one event that
// shares each of those two targets with the source.
func referenceCapFixture(targetCount int) string {
	references := make([]string, targetCount)
	for i := range references {
		references[i] = fmt.Sprintf(`{"target_id":"ref-target-%03d","relation_name":"artifact","relation_type":"relates to"}`, i)
	}
	first := "ref-target-000"
	last := fmt.Sprintf("ref-target-%03d", targetCount-1)
	lines := []string{
		`{"id":"ref-source","object":{"type":"file","path":"C:\\Cases\\source.bin"},"timestamps":{},"reasons":null,"references":[` + strings.Join(references, ",") + `]}`,
		`{"id":"` + first + `","object":{"type":"file","path":"C:\\Cases\\first.bin"},"timestamps":{},"reasons":null,"references":null}`,
		`{"id":"` + last + `","object":{"type":"file","path":"C:\\Cases\\last.bin"},"timestamps":{},"reasons":null,"references":null}`,
		`{"id":"shares-first","object":{"type":"file","path":"C:\\Cases\\shares-first.bin"},"timestamps":{},"reasons":null,"references":[{"target_id":"` + first + `","relation_name":"artifact"}]}`,
		`{"id":"shares-last","object":{"type":"file","path":"C:\\Cases\\shares-last.bin"},"timestamps":{},"reasons":null,"references":[{"target_id":"` + last + `","relation_name":"artifact"}]}`,
	}
	return strings.Join(lines, "\n") + "\n"
}

func findRelatedReferenceMatches(t *testing.T, targetCount int) referenceCapToolResponse {
	t.Helper()
	handler := newContractHandlerFromContent(t, referenceCapFixture(targetCount), "")
	var response referenceCapToolResponse
	result, err := handler.handleFindRelatedEvents(context.Background(), callArgs(map[string]any{
		"event_id": eventIDForObject(t, handler, "ref-source"),
		"limit":    50,
	}))
	decodeToolResult(t, mustCall(t, result, err), &response)
	return response
}

func referenceMatchTypesByObject(response referenceCapToolResponse) map[string][]string {
	matches := make(map[string][]string, len(response.ReferenceMatches.Events))
	for _, event := range response.ReferenceMatches.Events {
		matches[event.ObjectID] = event.MatchTypes
	}
	return matches
}

// A source event with an unusually long reference list must not turn into
// correlation lookups with that many IDs, and the response must say which
// part of the list was searched instead of truncating silently.
func TestFindRelatedEventsCapsReferenceTargetsAndSaysSo(t *testing.T) {
	response := findRelatedReferenceMatches(t, 70)
	matches := referenceMatchTypesByObject(response)

	if types := matches["ref-target-000"]; !containsString(types, referenceSourceTarget) {
		t.Errorf("first target match types = %q, want %q", types, referenceSourceTarget)
	}
	if types := matches["shares-first"]; !containsString(types, referenceSharedTarget) {
		t.Errorf("event sharing the first target: match types = %q, want %q", types, referenceSharedTarget)
	}
	for _, objectID := range []string{"ref-target-069", "shares-last"} {
		if types, ok := matches[objectID]; ok {
			t.Errorf("%s was matched (%q) although its target is beyond the first 64 searched targets", objectID, types)
		}
	}
	warning := response.ReferenceMatches.Warning
	for _, want := range []string{"70", "64", referenceSourceTarget, referenceSharedTarget} {
		if !strings.Contains(warning, want) {
			t.Errorf("reference_matches.warning = %q, want it to mention %q", warning, want)
		}
	}
}

func TestFindRelatedEventsSearchesEveryReferenceTargetUpToTheCap(t *testing.T) {
	for _, targetCount := range []int{3, 64} {
		t.Run(fmt.Sprintf("%d targets", targetCount), func(t *testing.T) {
			response := findRelatedReferenceMatches(t, targetCount)
			matches := referenceMatchTypesByObject(response)
			last := fmt.Sprintf("ref-target-%03d", targetCount-1)
			for objectID, matchType := range map[string]string{
				"ref-target-000": referenceSourceTarget,
				last:             referenceSourceTarget,
				"shares-first":   referenceSharedTarget,
				"shares-last":    referenceSharedTarget,
			} {
				if types := matches[objectID]; !containsString(types, matchType) {
					t.Errorf("%s match types = %q, want %q", objectID, types, matchType)
				}
			}
			if response.ReferenceMatches.Warning != "" {
				t.Errorf("reference_matches.warning = %q, want none", response.ReferenceMatches.Warning)
			}
		})
	}
}
