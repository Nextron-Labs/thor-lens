package mcp

import (
	"context"
	"strconv"
	"testing"
)

func TestSearchEventsSupportsExplicitScoreDescendingOrder(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"include_untimed": true,
		"sort_by":         "score",
		"sort_descending": true,
		"limit":           10,
	}))
	var response struct {
		Events      []EventResponse `json:"events"`
		DataVersion uint64          `json:"data_version"`
	}
	decodeToolResult(t, mustCall(t, result, err), &response)
	if len(response.Events) < 2 {
		t.Fatalf("events = %d, want at least two ordered findings", len(response.Events))
	}
	if response.DataVersion == 0 {
		t.Fatal("search_events omitted the pagination data version")
	}
	for index := 1; index < len(response.Events); index++ {
		if response.Events[index-1].Score < response.Events[index].Score {
			t.Fatalf("scores are not descending at %d: %g before %g", index, response.Events[index-1].Score, response.Events[index].Score)
		}
	}
}

func TestSearchEventsRejectsMismatchedPaginationDataVersion(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"data_version": "999999",
	}))
	if err != nil {
		t.Fatalf("handleSearchEvents() transport error = %v", err)
	}
	if result == nil || !result.IsError {
		t.Fatalf("result = %#v, want changed-data tool error", result)
	}
}

func TestSearchEventsAcceptsDeterministicDiscoveryOrder(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"sort_by":         "discovery",
		"sort_descending": true,
		"limit":           1,
	}))
	if err != nil {
		t.Fatalf("handleSearchEvents() transport error = %v", err)
	}
	var first struct {
		Events           []EventResponse `json:"events"`
		HasMore          bool            `json:"has_more"`
		NextOffset       int             `json:"next_offset"`
		DataVersion      uint64          `json:"data_version"`
		ExclusionVersion string          `json:"exclusion_version"`
	}
	decodeToolResult(t, mustCall(t, result, err), &first)
	if len(first.Events) != 1 || !first.HasMore || first.NextOffset != 1 || first.DataVersion == 0 || first.ExclusionVersion == "" {
		t.Fatalf("first discovery page = %#v, want one event and a versioned next page", first)
	}

	result, err = handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"sort_by":           "discovery",
		"sort_descending":   true,
		"data_version":      strconv.FormatUint(first.DataVersion, 10),
		"exclusion_version": first.ExclusionVersion,
		"limit":             1,
		"offset":            first.NextOffset,
	}))
	var second struct {
		Events []EventResponse `json:"events"`
	}
	decodeToolResult(t, mustCall(t, result, err), &second)
	if len(second.Events) != 1 || second.Events[0].EventID == first.Events[0].EventID {
		t.Fatalf("second discovery page = %#v, want one distinct event after %#v", second, first.Events)
	}
}

func TestSearchEventsRejectsPaginationAfterExclusionFiltersChange(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"limit": 1,
	}))
	var first struct {
		DataVersion      uint64 `json:"data_version"`
		ExclusionVersion string `json:"exclusion_version"`
		NextOffset       int    `json:"next_offset"`
	}
	decodeToolResult(t, mustCall(t, result, err), &first)
	if first.ExclusionVersion == "" {
		t.Fatal("first search page omitted exclusion-filter version")
	}
	if _, _, err := handler.annotations.AddExclusionFilter("new-between-pages", "entity"); err != nil {
		t.Fatalf("AddExclusionFilter() error = %v", err)
	}

	result, err = handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"data_version":      strconv.FormatUint(first.DataVersion, 10),
		"exclusion_version": first.ExclusionVersion,
		"limit":             1,
		"offset":            first.NextOffset,
	}))
	if err != nil {
		t.Fatalf("handleSearchEvents() transport error = %v", err)
	}
	if result == nil || !result.IsError {
		t.Fatalf("result = %#v, want changed-exclusion tool error", result)
	}
}

func TestSearchEventsRejectsUnknownSortOrder(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"sort_by": "random",
	}))
	if err != nil {
		t.Fatalf("handleSearchEvents() transport error = %v", err)
	}
	if result == nil || !result.IsError {
		t.Fatalf("result = %#v, want tool error", result)
	}
}
