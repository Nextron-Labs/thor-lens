package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

type relatedExclusionsResponse struct {
	relatedRankingResponse
	ExclusionsApplied     *bool    `json:"exclusions_applied"`
	ExclusionsHidingPivot []string `json:"exclusions_hiding_pivot"`
}

func findRelatedWithExclusions(t *testing.T, handler *Handler, args map[string]any) relatedExclusionsResponse {
	t.Helper()
	var response relatedExclusionsResponse
	result, err := handler.handleFindRelatedEvents(context.Background(), callArgs(args))
	decodeToolResult(t, mustCall(t, result, err), &response)
	return response
}

// Saved exclusion filters hide noise from the entity and temporal branches, as
// they do in search_events and the web UI timeline. Reference matches are
// never hidden, and entity matches ignore a filter that hides the pivot.
func TestFindRelatedAppliesSavedExclusionsToInferredMatches(t *testing.T) {
	pivotTime := time.Date(2026, 1, 13, 10, 0, 0, 0, time.UTC)
	at := func(offset time.Duration) string { return pivotTime.Add(offset).Format(time.RFC3339) }
	vendorFile := func(objectID, path, vendor string, offset time.Duration, references string) string {
		return fmt.Sprintf(`{"id":%q,"object":{"type":"file","path":%q,"vendor":%q},"timestamps":{"MODIFIED":%q},"reasons":null,"references":%s}`,
			objectID, path, vendor, at(offset), references)
	}
	lines := []string{
		vendorFile("pivot-object", `C:\Cases\pivot.exe`, "SharedVendor", 0, `[{"target_id":"noise-target"}]`),
		fileAuditLine("noise-target", `C:\Noise\target.dll`, at(-72*time.Hour), ""),
		fileAuditLine("noise-near", `C:\Noise\near.bin`, at(30*time.Second), ""),
		fileAuditLine("clean-near", `C:\Cases\clean.bin`, at(time.Minute), ""),
		vendorFile("vendor-near", `C:\Cases\vendor.bin`, "SharedVendor", 2*time.Minute, "null"),
		fileAuditLine("entity-clean", `C:\Cases\pivot.exe`, at(3*time.Hour), ""),
		vendorFile("entity-noise", `C:\Cases\pivot.exe`, "NoiseVendor", 2*time.Hour, "null"),
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	pivotID := eventIDForObject(t, handler, "pivot-object")
	addFilters := func(patterns ...string) {
		for _, pattern := range patterns {
			if _, _, err := handler.annotations.AddExclusionFilter(pattern, "entity"); err != nil {
				t.Fatalf("AddExclusionFilter(%q) error = %v", pattern, err)
			}
		}
	}
	addFilters(`\Noise\`, "NoiseVendor")
	args := map[string]any{"event_id": pivotID, "time_window_minutes": 5, "limit": 50}

	filtered := findRelatedWithExclusions(t, handler, args)
	if got := filtered.ReferenceMatches.objectIDs(); !equalStrings(got, []string{"noise-target"}) {
		t.Errorf("reference matches = %v, want the reference although a filter hides it", got)
	}
	if got := filtered.EntityMatches.objectIDs(); !equalStrings(got, []string{"entity-clean"}) {
		t.Errorf("entity matches = %v, want only entity-clean; entity-noise is hidden by NoiseVendor", got)
	}
	if got := filtered.TemporalMatches.objectIDs(); !equalStrings(got, []string{"clean-near", "vendor-near"}) {
		t.Errorf("temporal matches = %v, want clean-near and vendor-near; noise-near is hidden by \\Noise\\", got)
	}
	if filtered.ExclusionsApplied == nil || !*filtered.ExclusionsApplied || len(filtered.ExclusionsHidingPivot) != 0 {
		t.Errorf("exclusions_applied = %v, exclusions_hiding_pivot = %v; want true and none",
			filtered.ExclusionsApplied, filtered.ExclusionsHidingPivot)
	}

	// respect_exclusions is a declared argument: call through the dispatcher.
	unfilteredArgs := map[string]any{"respect_exclusions": false}
	for key, value := range args {
		unfilteredArgs[key] = value
	}
	call := dispatchTool(t, handler, "find_related_events", unfilteredArgs)
	if call.IsError || call.RPCError != "" {
		t.Fatalf("find_related_events with respect_exclusions=false failed: %s %s", call.RPCError, call.Text)
	}
	var unfiltered relatedExclusionsResponse
	if err := json.Unmarshal([]byte(call.Text), &unfiltered); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if got := unfiltered.EntityMatches.objectIDs(); !equalStrings(got, []string{"entity-noise", "entity-clean"}) {
		t.Errorf("unfiltered entity matches = %v, want entity-noise and entity-clean", got)
	}
	if got := unfiltered.TemporalMatches.objectIDs(); !equalStrings(got, []string{"noise-near", "clean-near", "vendor-near"}) {
		t.Errorf("unfiltered temporal matches = %v, want noise-near, clean-near and vendor-near", got)
	}
	if unfiltered.ExclusionsApplied == nil || *unfiltered.ExclusionsApplied {
		t.Errorf("unfiltered exclusions_applied = %v, want false", unfiltered.ExclusionsApplied)
	}

	// pivot.exe hides the pivot through its entity, SharedVendor through its
	// raw object. Applied to entity matches, pivot.exe would hide entity-clean,
	// so entity matches ignore both; temporal matches still apply them, and
	// SharedVendor hides vendor-near.
	addFilters("pivot.exe", "SharedVendor")
	pivotHidden := findRelatedWithExclusions(t, handler, args)
	if got := pivotHidden.EntityMatches.objectIDs(); !equalStrings(got, []string{"entity-clean"}) {
		t.Errorf("entity matches with pivot-hiding filters = %v, want entity-clean", got)
	}
	if got := pivotHidden.TemporalMatches.objectIDs(); !equalStrings(got, []string{"clean-near"}) {
		t.Errorf("temporal matches with pivot-hiding filters = %v, want clean-near", got)
	}
	hiding := append([]string(nil), pivotHidden.ExclusionsHidingPivot...)
	sort.Strings(hiding)
	if want := []string{"SharedVendor", "pivot.exe"}; !equalStrings(hiding, want) {
		t.Errorf("exclusions_hiding_pivot = %v, want %v", pivotHidden.ExclusionsHidingPivot, want)
	}
}
