package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func TestMCPEventStatisticsUsesExactPivotAndSeparatesPopulationCohorts(t *testing.T) {
	handler := newPopulationContractHandler(t)

	var response eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"event_id":           "aaaaaaaaaaaaaaaa",
		"distribution_limit": 1,
		"sample_limit":       10,
	}, &response)

	if response.Selector.Mode != "pivot_exact" || response.Selector.SemanticClaim != "shared_characteristics_only" {
		t.Fatalf("selector = %#v", response.Selector)
	}
	if len(response.Selector.Exact) != 2 || response.Selector.Exact[0].Field != "entity" || response.Selector.Exact[1].Field != "object_type" {
		t.Fatalf("effective exact fingerprint = %#v", response.Selector.Exact)
	}
	if response.Matches.TimelineRows != 3 || response.Matches.SourceRecords != 2 || response.Matches.AffectedScans != 2 || response.Matches.AffectedHosts != 2 {
		t.Fatalf("separate population numerators = %#v", response.Matches)
	}
	eligible := populationMCPTestCohort(t, response.Cohorts, "completed_eligible")
	if eligible.TotalScans != 2 || eligible.MatchingScans != 1 || eligible.ScanRatio == nil || *eligible.ScanRatio != 0.5 || eligible.TotalHosts != 1 || eligible.MatchingHosts != 1 || eligible.HostRatio == nil || *eligible.HostRatio != 1 || !eligible.AbsenceIsNegativeEvidence || eligible.RatioMeaning != "prevalence" {
		t.Fatalf("eligible cohort = %#v", eligible)
	}
	receiving := populationMCPTestCohort(t, response.Cohorts, "receiving_observed_so_far")
	if receiving.TotalScans != 1 || receiving.MatchingScans != 1 || receiving.RatioMeaning != "observed_so_far_only" || receiving.AbsenceIsNegativeEvidence {
		t.Fatalf("receiving cohort = %#v", receiving)
	}
	if response.PopulationContext.ObservedHosts != 4 || response.PopulationContext.ObservedScans != 5 || response.PopulationContext.TrackedScans != 4 || response.PopulationContext.UntrackedScans != 1 || response.PopulationContext.HostsWithMultipleScans != 1 || !response.PopulationContext.DatasetChanging {
		t.Fatalf("population context = %#v", response.PopulationContext)
	}
	sha := populationMCPTestDistribution(t, response.Distributions, "sha256")
	if len(sha.Values) != 1 || len(sha.RareValues) != 1 || sha.Values[0].Value == sha.RareValues[0].Value {
		t.Fatalf("bounded dominant/rare SHA-256 values = %#v / %#v", sha.Values, sha.RareValues)
	}
	if len(response.RepresentativeSamples) != 2 {
		t.Fatalf("representative source records = %d, want 2", len(response.RepresentativeSamples))
	}
	if response.OutputBounds.MaxStringBytes != maxPopulationDisplayStringBytes || response.OutputBounds.TruncatedValues != 0 {
		t.Fatalf("population output bounds = %#v", response.OutputBounds)
	}

	var legacyEntityPivot eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "dddddddddddddddd"}, &legacyEntityPivot)
	if legacyEntityPivot.Matches.SourceRecords != 1 || len(legacyEntityPivot.Condition.ExactPredicates) != 2 || legacyEntityPivot.Condition.ExactPredicates[0].Field != "entity" || legacyEntityPivot.Condition.ExactPredicates[0].Value != "legacy-stored-entity" {
		t.Fatalf("stored-entity pivot = %#v", legacyEntityPivot)
	}

	var hashPivot eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"event_id":     "aaaaaaaaaaaaaaaa",
		"match_fields": []interface{}{"object_type", "object.hashes.sha256"},
	}, &hashPivot)
	if hashPivot.Matches.TimelineRows != 2 || hashPivot.Matches.SourceRecords != 1 || hashPivot.Matches.AffectedHosts != 1 || len(hashPivot.Condition.ExactPredicates) != 2 || hashPivot.Condition.ExactPredicates[0].Field != "object.hashes.sha256" {
		t.Fatalf("scalar object-path pivot = %#v", hashPivot)
	}
}

func TestMCPPopulationToolsSupportExplicitConditionsHostsAndScanListing(t *testing.T) {
	handler := newPopulationContractHandler(t)

	var explicit eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": map[string]any{
			"query": "TeamViewer",
			"exact": map[string]any{"object_type": "FILE"},
		},
	}, &explicit)
	if explicit.Selector.Mode != "explicit_filter" || explicit.Selector.SemanticClaim != "filter_matches_only" || explicit.Selector.Warning == "" {
		t.Fatalf("explicit selector semantics = %#v", explicit.Selector)
	}
	if explicit.Matches.SourceRecords != 2 || explicit.Matches.AffectedHosts != 2 {
		t.Fatalf("explicit condition matches = %#v", explicit.Matches)
	}
	var mixedCasePath eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": map[string]any{"exact": map[string]any{"object.ProductName": "TEAMVIEWER"}},
	}, &mixedCasePath)
	if mixedCasePath.Matches.SourceRecords != 2 || mixedCasePath.Matches.AffectedHosts != 2 || len(mixedCasePath.Condition.ExactPredicates) != 1 || mixedCasePath.Condition.ExactPredicates[0].Field != "object.ProductName" {
		t.Fatalf("mixed-case object path = %#v", mixedCasePath)
	}

	var firstPage findHostsResponse
	callRegisteredPopulationTool(t, handler, "find_hosts", map[string]any{
		"event_id": "aaaaaaaaaaaaaaaa",
		"limit":    1,
	}, &firstPage)
	if firstPage.Total != 2 || firstPage.Count != 1 || !firstPage.HasMore || firstPage.NextOffset == nil || *firstPage.NextOffset != 1 || firstPage.Hosts[0].Hostname != "HOST-A" {
		t.Fatalf("first affected-host page = %#v", firstPage)
	}
	var secondPage findHostsResponse
	callRegisteredPopulationTool(t, handler, "find_hosts", map[string]any{
		"event_id": "aaaaaaaaaaaaaaaa",
		"limit":    1,
		"offset":   1,
	}, &secondPage)
	if secondPage.Count != 1 || secondPage.Hosts[0].Hostname != "HOST-B" || secondPage.HasMore {
		t.Fatalf("second affected-host page = %#v", secondPage)
	}

	var host hostPopulationResponse
	hostResult := callRegisteredPopulationTool(t, handler, "get_host", map[string]any{
		"hostname":      "host-a",
		"finding_limit": 10,
	}, &host)
	if host.Hostname != "HOST-A" || host.Counts.TimelineRows != 3 || host.Counts.SourceRecords != 2 || host.ScanCount != 2 || !host.HasMultipleScans || len(host.ImportantFindings) != 1 {
		t.Fatalf("host summary = %#v", host)
	}
	if !strings.Contains(strings.Join(host.OutputBounds.BoundedFields, ","), "important_findings[].entity") {
		t.Fatalf("host output bound labels = %#v", host.OutputBounds.BoundedFields)
	}
	allowedHostDistributions := map[string]bool{"object_type": true, "module": true, "score_band": true}
	if len(host.Distributions) != len(allowedHostDistributions) {
		t.Fatalf("compact host distributions = %#v", host.Distributions)
	}
	for _, distribution := range host.Distributions {
		if !allowedHostDistributions[distribution.Dimension] {
			t.Fatalf("unexpected host distribution %q", distribution.Dimension)
		}
		if len(distribution.Values) > maxHostDistributionValues || len(distribution.RareValues) > maxHostDistributionValues {
			t.Fatalf("unbounded host distribution = %#v", distribution)
		}
	}
	text := hostResult.Content[0].(mcpgo.TextContent).Text
	if len(text) > 12_000 {
		t.Fatalf("compact host fallback response = %d bytes, want <= 12000", len(text))
	}

	var scans listScansResponse
	callRegisteredPopulationTool(t, handler, "list_scans", nil, &scans)
	if scans.Total != 5 || scans.Summary.Tracked != 4 || scans.Summary.Untracked != 1 || scans.Summary.States[string(storage.ScanStateReceiving)] != 1 || scans.Summary.States[string(storage.ScanStateUnknown)] != 1 {
		t.Fatalf("scan list summary = %#v", scans)
	}
	shared := 0
	for _, scan := range scans.Scans {
		if scan.ScanID == "shared-scan" {
			shared++
		}
		if scan.Hostname == "HOST-D" && (scan.Tracked || scan.State != string(storage.ScanStateUnknown) || scan.PopulationEligible != nil || scan.StateBasis != "events_only_untracked") {
			t.Fatalf("event-only scan was assigned unsupported completeness: %#v", scan)
		}
	}
	if shared != 2 {
		t.Fatalf("shared scan ID collapsed across hosts: %d entries", shared)
	}

	var receiving listScansResponse
	callRegisteredPopulationTool(t, handler, "list_scans", map[string]any{"states": []interface{}{"receiving"}}, &receiving)
	if receiving.Total != 1 || receiving.Scans[0].Hostname != "HOST-B" || receiving.Scans[0].StateBasis != "ingestion_open_completion_not_observed" {
		t.Fatalf("receiving scan filter = %#v", receiving)
	}
}

func TestMCPEventStatisticsObservesCompletionTransitionAtNextGeneration(t *testing.T) {
	handler := newPopulationContractHandler(t)

	var before eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}, &before)
	if populationMCPTestCohort(t, before.Cohorts, "completed_eligible").MatchingScans != 1 {
		t.Fatalf("before completion cohorts = %#v", before.Cohorts)
	}

	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.Ingestion.Lifecycle = "published"
	for index := range meta.Ingestion.Scans {
		if meta.Ingestion.Scans[index].Hostname == "HOST-B" {
			meta.Ingestion.Scans[index].FinishObserved = true
			meta.Ingestion.Scans[index].PopulationEligible = true
			meta.Ingestion.Scans[index].Coverage = "count_consistent"
		}
	}
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}

	var after eventStatisticsResponse
	result := callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}, &after)
	eligible := populationMCPTestCohort(t, after.Cohorts, "completed_eligible")
	if eligible.TotalScans != 3 || eligible.MatchingScans != 2 || eligible.ScanRatio == nil || *eligible.ScanRatio != float64(2)/3 || eligible.TotalHosts != 2 || eligible.MatchingHosts != 2 || eligible.HostRatio == nil || *eligible.HostRatio != 1 || after.PopulationContext.DatasetChanging {
		t.Fatalf("after completion population = cohort %#v context %#v", eligible, after.PopulationContext)
	}
	if result.Meta == nil || result.Meta.AdditionalFields[mcpDataVersionField] != uint64(2) || after.DataVersion != 2 {
		t.Fatalf("completion generation metadata = result %#v response %d", result.Meta, after.DataVersion)
	}
}

func TestMCPPopulationContractKeepsRepeatedScansAndHostsSeparate(t *testing.T) {
	handler := newPopulationContractHandler(t)

	var response eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}, &response)
	eligible := populationMCPTestCohort(t, response.Cohorts, "completed_eligible")
	if eligible.TotalScans != 2 || eligible.MatchingScans != 1 || eligible.TotalHosts != 1 || eligible.MatchingHosts != 1 {
		t.Fatalf("repeated-scan denominator = %#v", eligible)
	}
	if eligible.ScanRatio == nil || *eligible.ScanRatio != 0.5 || eligible.HostRatio == nil || *eligible.HostRatio != 1 {
		t.Fatalf("scan/host prevalence ratios = %#v", eligible)
	}
	if response.PopulationContext.HostsWithMultipleScans != 1 {
		t.Fatalf("hosts_with_multiple_scans = %d, want 1", response.PopulationContext.HostsWithMultipleScans)
	}
}

func TestMCPPopulationDenominatorWaitsForMaterializedReceiverRecords(t *testing.T) {
	handler := newPopulationContractHandler(t)
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.Ingestion.MaterializedRecords = meta.Ingestion.Records - 1
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}

	var lagging eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}, &lagging)
	eligible := populationMCPTestCohort(t, lagging.Cohorts, "completed_eligible")
	ineligible := populationMCPTestCohort(t, lagging.Cohorts, "completed_ineligible")
	if eligible.TotalScans != 0 || eligible.MatchingScans != 0 || ineligible.TotalScans != 3 || ineligible.MatchingScans != 1 {
		t.Fatalf("lagging materialization cohorts = eligible %#v ineligible %#v", eligible, ineligible)
	}

	meta, err = timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.Ingestion.MaterializedRecords = meta.Ingestion.Records
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}

	var caughtUp eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}, &caughtUp)
	eligible = populationMCPTestCohort(t, caughtUp.Cohorts, "completed_eligible")
	if eligible.TotalScans != 2 || eligible.MatchingScans != 1 || eligible.ScanRatio == nil || *eligible.ScanRatio != 0.5 {
		t.Fatalf("caught-up materialization cohort = %#v", eligible)
	}
}

func TestMCPGetHostAppliesScoreBeforeBoundingImportantFindings(t *testing.T) {
	handler := newPopulationContractHandler(t)

	var host hostPopulationResponse
	callRegisteredPopulationTool(t, handler, "get_host", map[string]any{
		"hostname":      "HOST-C",
		"min_score":     80,
		"finding_limit": 1,
	}, &host)
	if len(host.ImportantFindings) != 1 || host.ImportantFindings[0].Score != 95 {
		t.Fatalf("score-qualified important findings = %#v", host.ImportantFindings)
	}
	if !host.ImportantFindingsMayMore {
		t.Fatal("important_findings_may_have_more = false, want true for the second qualifying source record")
	}
}

func TestMCPPopulationSelectorRejectsAmbiguousOrScoreOnlyConditions(t *testing.T) {
	handler := newPopulationContractHandler(t)
	tool := handler.server.GetTool("get_event_statistics")
	if tool == nil {
		t.Fatal("get_event_statistics is not registered")
	}
	for name, args := range map[string]map[string]any{
		"neither":                   {},
		"both":                      {"event_id": "aaaaaaaaaaaaaaaa", "condition": map[string]any{"query": "TeamViewer"}},
		"score-only":                {"condition": map[string]any{"min_score": 70}},
		"non-string-query":          {"condition": map[string]any{"query": 42, "exact": map[string]any{"object_type": "file"}}},
		"non-string-exact":          {"condition": map[string]any{"exact": map[string]any{"object_type": 42}}},
		"unsafe-object-path":        {"condition": map[string]any{"exact": map[string]any{"object.hashes[0]": "bad"}}},
		"oversized-exact":           {"condition": map[string]any{"exact": map[string]any{"entity": strings.Repeat("x", maxPopulationExactValueBytes+1)}}},
		"condition-with-pivot-only": {"condition": map[string]any{"query": "TeamViewer"}, "match_fields": []interface{}{"entity"}},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := tool.Handler(context.Background(), callArgs(args))
			result = mustCall(t, result, err)
			if !result.IsError {
				t.Fatalf("invalid selector succeeded: %#v", result)
			}
		})
	}
}

// TestMCPPopulationConditionRefusesContradictoryExactFields pins that two
// condition.exact keys naming one field with different values are refused.
// The predicates are combined with AND, so they could match no event, and
// the empty result would read as an absence.
func TestMCPPopulationConditionRefusesContradictoryExactFields(t *testing.T) {
	handler := newPopulationContractHandler(t)
	tool := handler.server.GetTool("get_event_statistics")
	if tool == nil {
		t.Fatal("get_event_statistics is not registered")
	}
	for name, test := range map[string]struct {
		exact map[string]any
		field string
		keys  []any
	}{
		"column in two cases":      {map[string]any{"title": "TeamViewer finding", "Title": "Other finding"}, "title", []any{"Title", "title"}},
		"column with space":        {map[string]any{"module": "Files", " module ": "Registry"}, "module", []any{" module ", "module"}},
		"object prefix in 2 cases": {map[string]any{"object.ProductName": "TeamViewer", "OBJECT.ProductName": "Other"}, "object.ProductName", []any{"OBJECT.ProductName", "object.ProductName"}},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := tool.Handler(context.Background(), callArgs(map[string]any{"condition": map[string]any{"exact": test.exact}}))
			result = mustCall(t, result, err)
			if !result.IsError {
				var response eventStatisticsResponse
				decodeToolResult(t, result, &response)
				t.Fatalf("contradictory exact fields %v succeeded with predicates %v and %d source records", test.exact, response.Condition.ExactPredicates, response.Matches.SourceRecords)
			}
			var refusal map[string]any
			decodeToolError(t, result, &refusal)
			keys, _ := refusal["keys"].([]any)
			if refusal["error"] != "condition.exact gives one field two values" || refusal["field"] != test.field || len(keys) != 2 || keys[0] != test.keys[0] || keys[1] != test.keys[1] {
				t.Fatalf("refusal = %#v, want field %q and keys %v", refusal, test.field, test.keys)
			}
		})
	}
}

func TestMCPPopulationResultEnforcesByteBound(t *testing.T) {
	result := populationToolResult(map[string]string{"value": strings.Repeat("x", maxPopulationResponseBytes)})
	if result == nil || !result.IsError || result.StructuredContent != nil {
		t.Fatalf("oversized population result = %#v", result)
	}
	var response map[string]interface{}
	decodeToolError(t, result, &response)
	if response["error"] != "Population result exceeds the safe MCP response bound" {
		t.Fatalf("oversized population error = %#v", response)
	}
}

func TestMCPPopulationEvidenceTruncatesLongDisplayValuesExplicitly(t *testing.T) {
	long := strings.Repeat("界", maxPopulationDisplayStringBytes)
	distributions := []storage.PopulationDistribution{
		{Dimension: "title", Values: []storage.PopulationDistributionValue{{Value: long}}},
		{Dimension: "entity", RareValues: []storage.PopulationDistributionValue{{Value: long}}},
		{Dimension: "path", Values: []storage.PopulationDistributionValue{{Value: long}}},
		{Dimension: "module", Values: []storage.PopulationDistributionValue{{Value: long}}},
	}
	samples := []storage.PopulationRepresentative{{EventID: "aaaaaaaaaaaaaaaa", Title: long, Entity: long, SourceFile: long}}

	boundedDistributions, boundedSamples, bounds := boundPopulationEvidence(distributions, samples, "representative_samples[]")
	if bounds.TruncatedValues != 6 || bounds.MaxStringBytes != maxPopulationDisplayStringBytes {
		t.Fatalf("output truncation metadata = %#v", bounds)
	}
	if !strings.Contains(strings.Join(bounds.BoundedFields, ","), "representative_samples[].source_file") {
		t.Fatalf("bounded field labels = %#v", bounds.BoundedFields)
	}
	for _, value := range []string{
		boundedDistributions[0].Values[0].Value,
		boundedDistributions[1].RareValues[0].Value,
		boundedDistributions[2].Values[0].Value,
		boundedSamples[0].Title,
		boundedSamples[0].Entity,
		boundedSamples[0].SourceFile,
	} {
		if len(value) > maxPopulationDisplayStringBytes || !strings.Contains(value, "...[truncated sha256=") || !strings.Contains(value, " bytes=") {
			t.Fatalf("bounded display value (%d bytes) = %q", len(value), value)
		}
	}
	if boundedDistributions[3].Values[0].Value != long {
		t.Fatal("non-target module distribution was unexpectedly changed")
	}
	warnings := populationOutputWarnings([]string{"base warning"}, bounds)
	if len(warnings) != 2 || !strings.Contains(warnings[1], "6 long title/entity/path/source-file") {
		t.Fatalf("truncation warnings = %#v", warnings)
	}
}

func TestMCPPopulationToolsAdvertiseReadOnlyClosedWorldContracts(t *testing.T) {
	handler := newPopulationContractHandler(t)
	for _, name := range []string{"get_event_statistics", "find_hosts", "get_host", "list_scans"} {
		t.Run(name, func(t *testing.T) {
			registered := handler.server.GetTool(name)
			if registered == nil {
				t.Fatalf("%s is not registered", name)
			}
			annotations := registered.Tool.Annotations
			if annotations.ReadOnlyHint == nil || !*annotations.ReadOnlyHint {
				t.Fatalf("readOnlyHint = %#v, want true", annotations.ReadOnlyHint)
			}
			if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
				t.Fatalf("destructiveHint = %#v, want false", annotations.DestructiveHint)
			}
			if annotations.IdempotentHint == nil || !*annotations.IdempotentHint {
				t.Fatalf("idempotentHint = %#v, want true", annotations.IdempotentHint)
			}
			if annotations.OpenWorldHint == nil || *annotations.OpenWorldHint {
				t.Fatalf("openWorldHint = %#v, want false", annotations.OpenWorldHint)
			}
			if registered.Tool.OutputSchema.Type != "object" || len(registered.Tool.OutputSchema.Properties) == 0 {
				t.Fatalf("output schema = %#v", registered.Tool.OutputSchema)
			}
			if _, ok := registered.Tool.OutputSchema.Properties["data_version"]; !ok {
				t.Fatalf("output schema has no data_version property: %#v", registered.Tool.OutputSchema.Properties)
			}
		})
	}

	statistics := handler.server.GetTool("get_event_statistics").Tool.InputSchema.Properties
	matchFields, ok := statistics["match_fields"].(map[string]any)
	if !ok || matchFields["maxItems"] != 4 || matchFields["uniqueItems"] != true {
		t.Fatalf("match_fields schema = %#v", statistics["match_fields"])
	}
	items, ok := matchFields["items"].(map[string]any)
	if !ok || items["type"] != "string" {
		t.Fatalf("match_fields items schema = %#v", matchFields["items"])
	}

	scans := handler.server.GetTool("list_scans").Tool.InputSchema.Properties
	states, ok := scans["states"].(map[string]any)
	if !ok || states["uniqueItems"] != true {
		t.Fatalf("states schema = %#v", scans["states"])
	}
	stateItems, ok := states["items"].(map[string]any)
	if !ok {
		t.Fatalf("states items schema = %#v", states["items"])
	}
	values, ok := stateItems["enum"].([]string)
	if !ok || len(values) != 4 {
		t.Fatalf("states enum = %#v", stateItems["enum"])
	}
}

func TestMCPPopulationContextSurfacesDegradedScanEvidence(t *testing.T) {
	handler := newPopulationContractHandler(t)
	// A cancelled call fails the scan evidence query under its lease.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	ctx, release := leasedContext(t, handler, cancelled)
	defer release()

	population := handler.populationContext(ctx)
	if population.ScanEvidenceStatus != "metadata_only_degraded" || population.DenominatorScope != "not_available_due_to_scan_evidence_query_failure" {
		t.Fatalf("degraded population context = %#v", population)
	}
	if !strings.Contains(population.Warning, "metadata-only") {
		t.Fatalf("degraded population warning = %q", population.Warning)
	}
}

func newPopulationContractHandler(t *testing.T) *Handler {
	t.Helper()
	caseDir := filepath.Join(t.TempDir(), "case")
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	teamViewerPath := `C:\Program Files\TeamViewer\TeamViewer_Service.exe`
	events := []timeline.Event{
		populationMCPTestEvent("aaaaaaaaaaaaaaaa", "object-a", base, "CREATED", "HOST-A", "shared-scan", "a.jsonl", 1, 90, teamViewerPath, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		populationMCPTestEvent("aaaaaaaaaaaaaaab", "object-a", base.Add(time.Minute), "MODIFIED", "HOST-A", "shared-scan", "a.jsonl", 1, 90, teamViewerPath, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		populationMCPTestEvent("bbbbbbbbbbbbbbbb", "object-b", base.Add(2*time.Minute), "MODIFIED", "HOST-B", "shared-scan", "b.jsonl", 1, 70, teamViewerPath, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
		populationMCPTestEvent("cccccccccccccccc", "object-c", base.Add(3*time.Minute), "MODIFIED", "HOST-C", "scan-c", "c.jsonl", 1, 60, `C:\Temp\Other.exe`, "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"),
		populationMCPTestEvent("dddddddddddddddd", "object-d", base.Add(4*time.Minute), "MODIFIED", "HOST-D", "scan-d", "d.jsonl", 1, 40, `C:\Temp\EventOnly.exe`, "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"),
		populationMCPTestEvent("1111111111111111", "object-old-a", base.Add(7*time.Minute), "MODIFIED", "HOST-A", "scan-a-previous", "a-old.jsonl", 1, 20, `C:\Temp\OldBaseline.exe`, "1111111111111111111111111111111111111111111111111111111111111111"),
	}
	// Preserve one legacy row whose stored entity differs from the canonical
	// entity derived for display from raw_object. Population pivots must compare
	// the representation stored in the events table so the pivot matches itself.
	events[4].Entity = "legacy-stored-entity"
	highC1 := populationMCPTestEvent("eeeeeeeeeeeeeeee", "object-e", base.Add(5*time.Minute), "MODIFIED", "HOST-C", "scan-c", "c.jsonl", 2, 95, `C:\Temp\RareHigh.exe`, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee")
	highC1.RawReasons = `[]`
	highC2 := populationMCPTestEvent("ffffffffffffffff", "object-f", base.Add(6*time.Minute), "MODIFIED", "HOST-C", "scan-c", "c.jsonl", 3, 85, `C:\Temp\RareHigh2.exe`, "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
	highC2.RawReasons = `[]`
	events = append(events, highC1, highC2)
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	first := base.Add(-time.Minute)
	last := base.Add(5 * time.Minute)
	meta := &timeline.CaseMeta{
		CaseName: "population-contract", SourceFile: "network", ImportTime: base, ToolVersion: "test",
		InputLines: 7, TimelineRows: 8, SourceRecords: 7,
		ObjectTypeCounts: map[string]int64{"file": 8}, Hostnames: []string{"HOST-A", "HOST-B", "HOST-C", "HOST-D"},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, Lifecycle: "open", Health: "healthy", Records: 7, MaterializedRecords: 7,
			FirstReceivedAt: &first, LastReceivedAt: &last,
			Scans: []timeline.IngestionScanMeta{
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "shared-scan", Records: 1, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-A", ScanID: "scan-a-previous", Records: 1, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_consistent", PopulationEligible: true},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-B", ScanID: "shared-scan", Records: 1, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "in_progress"},
				{ScanEvidence: timeline.ScanEvidence{Hostname: "HOST-C", ScanID: "scan-c", Records: 3, FinishObserved: true, FirstReceivedAt: &first, LastReceivedAt: &last}, Coverage: "count_mismatch", PopulationEligible: false},
			},
		},
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func populationMCPTestEvent(eventID, objectID string, ts time.Time, timeKind, hostname, scanID, sourceFile string, sourceLine int64, score int, path, sha256 string) timeline.Event {
	productName := "Other"
	if strings.Contains(strings.ToLower(path), "teamviewer") {
		productName = "TeamViewer"
	}
	raw, _ := json.Marshal(map[string]interface{}{
		"type": "file", "path": path, "ProductName": productName, "hashes": map[string]interface{}{"sha256": sha256},
	})
	rawObject := string(raw)
	title := "Other finding"
	if strings.Contains(strings.ToLower(path), "teamviewer") {
		title = "TeamViewer finding"
	}
	return timeline.Event{
		EventID: eventID, ObjectID: objectID, Ts: ts, TsPrecision: "second", TimeKind: timeKind,
		TimeBasis: timeline.TimeBasisArtifact, ObjectType: "file", Title: title, Entity: path,
		RawObject: rawObject, RawReasons: `[{"signature":{"score":80}}]`, RawRecord: rawObject,
		Score: score, Hostname: hostname, Level: "Warning", Module: "Files", ScanID: scanID,
		RecordKind: "assessment", SourceFile: sourceFile, SourceLine: sourceLine,
	}
}

func callRegisteredPopulationTool(t *testing.T, handler *Handler, name string, args map[string]any, target any) *mcpgo.CallToolResult {
	t.Helper()
	tool := handler.server.GetTool(name)
	if tool == nil {
		t.Fatalf("%s is not registered", name)
	}
	result, err := tool.Handler(context.Background(), callArgs(args))
	result = mustCall(t, result, err)
	decodeToolResult(t, result, target)
	if result.StructuredContent == nil {
		t.Fatalf("%s returned no structuredContent", name)
	}
	return result
}

func populationMCPTestCohort(t *testing.T, cohorts []populationCohortResponse, key string) populationCohortResponse {
	t.Helper()
	for _, cohort := range cohorts {
		if cohort.Key == key {
			return cohort
		}
	}
	t.Fatalf("cohort %q not found in %#v", key, cohorts)
	return populationCohortResponse{}
}

func populationMCPTestDistribution(t *testing.T, distributions []storage.PopulationDistribution, dimension string) storage.PopulationDistribution {
	t.Helper()
	for _, distribution := range distributions {
		if distribution.Dimension == dimension {
			return distribution
		}
	}
	t.Fatalf("distribution %q not found in %#v", dimension, distributions)
	return storage.PopulationDistribution{}
}
