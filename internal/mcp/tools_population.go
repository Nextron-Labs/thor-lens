package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	defaultPopulationDistributionLimit = 8
	maxMCPPopulationDistributionLimit  = 20
	maxHostDistributionValues          = 8
	defaultPopulationSampleLimit       = 5
	maxMCPPopulationSampleLimit        = 20
	defaultFindHostsLimit              = 50
	maxFindHostsLimit                  = 200
	defaultHostFindingLimit            = 20
	maxHostFindingLimit                = 50
	maxPopulationExactValueBytes       = 4096
	maxPopulationDisplayStringBytes    = 512
	maxPopulationResponseBytes         = maxToolResultBytes
)

type populationSelectorResponse struct {
	Mode          string                             `json:"mode"`
	PivotEventID  string                             `json:"pivot_event_id,omitempty"`
	MatchFields   []string                           `json:"match_fields,omitempty"`
	Exact         []storage.PopulationExactPredicate `json:"exact,omitempty"`
	Query         string                             `json:"query,omitempty"`
	Comparison    string                             `json:"comparison"`
	SemanticClaim string                             `json:"semantic_claim"`
	Warning       string                             `json:"warning"`
}

type populationToolSelector struct {
	filter        storage.EventsFilter
	exact         []storage.PopulationExactPredicate
	response      populationSelectorResponse
	exclusionsSet bool
}

type populationOutputBounds struct {
	MaxStringBytes  int      `json:"max_string_bytes"`
	BoundedFields   []string `json:"bounded_fields"`
	TruncatedValues int      `json:"truncated_values"`
	MarkerFormat    string   `json:"marker_format"`
}

type populationCohortResponse struct {
	Key                       string                        `json:"key"`
	ScanState                 string                        `json:"scan_state"`
	PopulationEligible        bool                          `json:"population_eligible"`
	AbsenceIsNegativeEvidence bool                          `json:"absence_is_negative_evidence"`
	TotalScans                int64                         `json:"total_scans"`
	MatchingScans             int64                         `json:"matching_scans"`
	ScanRatio                 *float64                      `json:"scan_ratio,omitempty"`
	TotalHosts                int64                         `json:"total_hosts"`
	MatchingHosts             int64                         `json:"matching_hosts"`
	HostRatio                 *float64                      `json:"host_ratio,omitempty"`
	RatioMeaning              string                        `json:"ratio_meaning"`
	Matches                   storage.PopulationMatchCounts `json:"matches"`
}

type eventStatisticsResponse struct {
	DataVersion           uint64                               `json:"data_version"`
	Selector              populationSelectorResponse           `json:"selector"`
	Condition             storage.PopulationCondition          `json:"condition"`
	CountBases            storage.PopulationCountBases         `json:"count_bases"`
	Matches               storage.PopulationMatchCounts        `json:"matches"`
	Unattributed          storage.PopulationUnattributedCounts `json:"unattributed"`
	Cohorts               []populationCohortResponse           `json:"cohorts"`
	Distributions         []storage.PopulationDistribution     `json:"distributions"`
	RepresentativeSamples []storage.PopulationRepresentative   `json:"representative_samples"`
	ExclusionsApplied     bool                                 `json:"exclusions_applied"`
	OutputBounds          populationOutputBounds               `json:"output_bounds"`
	PopulationContext     populationContext                    `json:"population_context"`
	Warnings              []string                             `json:"warnings"`
	ResponseBudget        *responseBudgetNote                  `json:"response_budget,omitempty"`
}

type findHostsResponse struct {
	DataVersion       uint64                               `json:"data_version"`
	Selector          populationSelectorResponse           `json:"selector"`
	Condition         storage.PopulationCondition          `json:"condition"`
	CountBases        storage.PopulationCountBases         `json:"count_bases"`
	Hosts             []storage.PopulationHostSummary      `json:"hosts"`
	Count             int                                  `json:"count"`
	Total             int64                                `json:"total"`
	Offset            int                                  `json:"offset"`
	Limit             int                                  `json:"limit"`
	HasMore           bool                                 `json:"has_more"`
	NextOffset        *int                                 `json:"next_offset,omitempty"`
	Unattributed      storage.PopulationUnattributedCounts `json:"unattributed"`
	Cohorts           []populationCohortResponse           `json:"cohorts"`
	ExclusionsApplied bool                                 `json:"exclusions_applied"`
	PopulationContext populationContext                    `json:"population_context"`
	Warnings          []string                             `json:"warnings"`
	ResponseBudget    *responseBudgetNote                  `json:"response_budget,omitempty"`
}

type populationScanResponse struct {
	Hostname                      string     `json:"hostname"`
	ScanID                        string     `json:"scan_id"`
	Tracked                       bool       `json:"tracked"`
	State                         string     `json:"state"`
	StateBasis                    string     `json:"state_basis"`
	CompletionEvidence            string     `json:"completion_evidence,omitempty"`
	Coverage                      string     `json:"coverage,omitempty"`
	PopulationEligible            *bool      `json:"population_eligible"`
	ReceivedRecords               int64      `json:"received_records,omitempty"`
	QueryableTimelineRows         int64      `json:"queryable_timeline_rows"`
	QueryableSourceRecords        int64      `json:"queryable_source_records"`
	DetectionBearingSourceRecords int64      `json:"detection_bearing_source_records"`
	MaxScore                      float64    `json:"max_score"`
	FirstReceivedAt               *time.Time `json:"first_received_at,omitempty"`
	LastReceivedAt                *time.Time `json:"last_received_at,omitempty"`
	FinishObservedAt              *time.Time `json:"finish_observed_at,omitempty"`
}

type scanListSummary struct {
	States     map[string]int `json:"states"`
	Tracked    int            `json:"tracked"`
	Untracked  int            `json:"untracked"`
	Eligible   int            `json:"population_eligible"`
	Ineligible int            `json:"population_ineligible"`
}

type listScansResponse struct {
	DataVersion       uint64                               `json:"data_version"`
	CountBases        storage.PopulationCountBases         `json:"count_bases"`
	Scans             []populationScanResponse             `json:"scans"`
	Summary           scanListSummary                      `json:"summary"`
	Count             int                                  `json:"count"`
	Total             int                                  `json:"total"`
	Offset            int                                  `json:"offset"`
	Limit             int                                  `json:"limit"`
	HasMore           bool                                 `json:"has_more"`
	NextOffset        *int                                 `json:"next_offset,omitempty"`
	Unattributed      storage.PopulationUnattributedCounts `json:"unattributed"`
	PopulationContext populationContext                    `json:"population_context"`
	Warnings          []string                             `json:"warnings"`
	ResponseBudget    *responseBudgetNote                  `json:"response_budget,omitempty"`
}

type hostPopulationResponse struct {
	DataVersion              uint64                               `json:"data_version"`
	Hostname                 string                               `json:"hostname"`
	ScanID                   string                               `json:"scan_id,omitempty"`
	ScanCount                int                                  `json:"scan_count"`
	HasMultipleScans         bool                                 `json:"has_multiple_scans"`
	Counts                   storage.PopulationMatchCounts        `json:"counts"`
	Unattributed             storage.PopulationUnattributedCounts `json:"unattributed"`
	Scans                    []populationScanResponse             `json:"scans"`
	Cohorts                  []populationCohortResponse           `json:"cohorts"`
	Distributions            []storage.PopulationDistribution     `json:"distributions"`
	ImportantFindings        []storage.PopulationRepresentative   `json:"important_findings"`
	ImportantFindingsLimit   int                                  `json:"important_findings_limit"`
	ImportantFindingsMayMore bool                                 `json:"important_findings_may_have_more"`
	CountBases               storage.PopulationCountBases         `json:"count_bases"`
	ExclusionsApplied        bool                                 `json:"exclusions_applied"`
	OutputBounds             populationOutputBounds               `json:"output_bounds"`
	PopulationContext        populationContext                    `json:"population_context"`
	Warnings                 []string                             `json:"warnings"`
	ResponseBudget           *responseBudgetNote                  `json:"response_budget,omitempty"`
}

func (h *Handler) registerPopulationTools() {
	selectorOptions := populationSelectorToolOptions()

	statisticsOptions := append([]mcp.ToolOption{}, selectorOptions...)
	statisticsOptions = append(statisticsOptions,
		mcp.WithDescription("Measure how common an exact event characteristic or explicit filter is across hosts and scans. Returns distinct source-record, scan, and host counts; a completed eligible denominator; receiving/partial observed-so-far cohorts; dominant and rare attributes; and bounded samples. Shared characteristics are not forensic relationships."),
		mcp.WithNumber("distribution_limit", mcp.Description("Dominant and rare values per distribution (default 8, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationDistributionLimit)),
		mcp.WithNumber("sample_limit", mcp.Description("Representative source records (default 5, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationSampleLimit)),
		mcp.WithOutputSchema[eventStatisticsResponse](),
	)
	h.addTool(mcp.NewTool("get_event_statistics", statisticsOptions...), h.handleGetEventStatistics)

	findHostOptions := append([]mcp.ToolOption{}, selectorOptions...)
	findHostOptions = append(findHostOptions,
		mcp.WithDescription("Find affected hosts for an exact event characteristic or explicit filter without returning every matching event. Results are compact, paginated host summaries."),
		mcp.WithNumber("limit", mcp.Description("Host summaries per page (default 50, max 200)"), integerArgument(), mcp.Min(1), mcp.Max(maxFindHostsLimit)),
		mcp.WithNumber("offset", mcp.Description("Host pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		mcp.WithOutputSchema[findHostsResponse](),
	)
	h.addTool(mcp.NewTool("find_hosts", findHostOptions...), h.handleFindHosts)

	h.addTool(mcp.NewTool("get_host",
		mcp.WithDescription("Get a compact host-centric summary: scans and lifecycle state, source-record counts, score/module/object distributions, and bounded important findings. This does not return the entire host log."),
		mcp.WithString("hostname", mcp.Required(), mcp.Description("Exact hostname (case-insensitive)")),
		mcp.WithString("scan_id", mcp.Description("Optional scan ID; interpreted together with hostname")),
		mcp.WithNumber("min_score", mcp.Description("Minimum score for important_findings (default 50)"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("finding_limit", mcp.Description("Maximum important findings (default 20, max 50)"), integerArgument(), mcp.Min(1), mcp.Max(maxHostFindingLimit)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Apply saved case exclusion filters (default true)")),
		mcp.WithOutputSchema[hostPopulationResponse](),
		withNullableScanEligibility(),
	), h.handleGetHost)

	h.addTool(mcp.NewTool("list_scans",
		mcp.WithDescription("List observed composite (hostname, scan_id) identities and their defensible Lens state. Receiving means the ingestion lifecycle is open and no completion marker has been observed; it does not prove the THOR process is running."),
		mcp.WithString("hostname", mcp.Description("Optional exact hostname filter (case-insensitive)")),
		mcp.WithString("scan_id", mcp.Description("Optional exact scan ID filter; scan IDs are not globally unique")),
		mcp.WithArray("states", mcp.Description("Optional states: receiving, complete, partial, unknown"), mcp.WithStringEnumItems([]string{"receiving", "complete", "partial", "unknown"}), mcp.UniqueItems(true)),
		mcp.WithBoolean("population_eligible", mcp.Description("Optional exact eligibility filter; event-only unknown scans have no eligibility value")),
		mcp.WithNumber("limit", mcp.Description("Maximum scans per page (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		mcp.WithOutputSchema[listScansResponse](),
		withNullableScanEligibility(),
	), h.handleListScans)
}

// withNullableScanEligibility publishes scans[].population_eligible as boolean
// or null: an event-only scan has no lifecycle metadata, so its eligibility is
// unknown rather than false. The schema generator cannot emit a type list, so
// this option must follow WithOutputSchema. If the path moves, the null no
// longer validates and TestPopulationToolResultsConformToTheirOutputSchema fails.
func withNullableScanEligibility() mcp.ToolOption {
	return func(tool *mcp.Tool) {
		scans, _ := tool.OutputSchema.Properties["scans"].(map[string]any)
		items, _ := scans["items"].(map[string]any)
		properties, _ := items["properties"].(map[string]any)
		if eligible, ok := properties["population_eligible"].(map[string]any); ok {
			eligible["type"] = []any{"boolean", "null"}
			eligible["description"] = "Whether the scan counts toward the prevalence denominator; null for an event-only scan, whose eligibility is unknown"
		}
	}
}

// defaultPopulationPivotFields are the exact fields of a pivot without
// match_fields.
var defaultPopulationPivotFields = []string{"object_type", "entity"}

// populationExactFieldsDescription names the exact fields a selector accepts.
var populationExactFieldsDescription = strings.Join(storage.PopulationExactFields(), ", ") + ", or a safe scalar " + storage.PopulationObjectFieldSyntax

// populationConditionProperties is the input schema of the condition
// argument. Its keys are the only keys decodePopulationCondition accepts.
var populationConditionProperties = map[string]any{
	"query": map[string]any{"type": "string", "description": "Case-insensitive text filter; a text match is not semantic equivalence"},
	"exact": map[string]any{
		"type": "object", "description": "One to four exact characteristic predicates that must all match, one value per field; keys are " + populationExactFieldsDescription,
		"additionalProperties": map[string]any{"type": "string", "maxLength": maxPopulationExactValueBytes}, "maxProperties": 4,
	},
	"min_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
	"max_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
	"detection_bearing": map[string]any{"type": "boolean"},
}

func populationSelectorToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithString("event_id", mcp.Description("Pivot event. Mutually exclusive with condition. Defaults to exact object_type + the stored normalized entity used by population queries.")),
		mcp.WithArray("match_fields", mcp.Description("Optional exact pivot fields (1-4): "+populationExactFieldsDescription), mcp.WithStringItems(mcp.MinLength(1), mcp.MaxLength(270)), mcp.MinItems(1), mcp.MaxItems(4), mcp.UniqueItems(true)),
		mcp.WithObject("condition", mcp.Description("Explicit filter. Mutually exclusive with event_id and must contain query or exact predicates."), mcp.Properties(populationConditionProperties), mcp.AdditionalProperties(false)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Apply saved case exclusion filters (default true)")),
	}
}

func (h *Handler) handleGetEventStatistics(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selector, resultErr := h.parsePopulationSelector(ctx, request)
	if resultErr != nil {
		return resultErr, nil
	}
	distributionLimit, resultErr := parsePositiveBoundedArgument(request, "distribution_limit", defaultPopulationDistributionLimit, maxMCPPopulationDistributionLimit)
	if resultErr != nil {
		return resultErr, nil
	}
	sampleLimit, resultErr := parsePositiveBoundedArgument(request, "sample_limit", defaultPopulationSampleLimit, maxMCPPopulationSampleLimit)
	if resultErr != nil {
		return resultErr, nil
	}

	analysis, resultErr := h.runPopulationAnalysis(ctx, selector, storage.PopulationLimits{
		HostSummaries: 1, DistributionValues: distributionLimit, RepresentativeSamples: sampleLimit,
	})
	if resultErr != nil {
		return resultErr, nil
	}
	selector.response.Exact = analysis.Condition.ExactPredicates
	distributions, samples, outputBounds := boundPopulationEvidence(analysis.Distributions, analysis.RepresentativeSamples, "representative_samples[]")
	warnings := populationOutputWarnings(analysis.Warnings, outputBounds)
	response := eventStatisticsResponse{
		DataVersion: analysis.DataVersion, Selector: selector.response, Condition: analysis.Condition,
		CountBases: analysis.CountBases, Matches: analysis.Matches, Unattributed: analysis.Unattributed,
		Cohorts: populationCohortResponses(analysis.Cohorts), Distributions: distributions,
		RepresentativeSamples: samples, ExclusionsApplied: selector.exclusionsSet, OutputBounds: outputBounds,
		PopulationContext: h.populationContext(ctx), Warnings: warnings,
	}
	// Within a budget the lists get shorter; the counts, cohorts and warnings
	// always stay.
	var evidence populationEvidenceBudget
	fitResponseBudget(ctx, &response, func(_, maxBytes int) bool {
		var cut bool
		response.RepresentativeSamples, response.ResponseBudget, cut = evidence.shrink(response.Distributions, response.RepresentativeSamples, "representative_samples", maxBytes)
		return cut
	})
	return populationToolResult(response), nil
}

// populationEvidenceBudget cuts the lists of a population reply step by step
// to fit max_bytes: each step halves the samples and the values of every
// distribution, down to one dominant value and no samples, and the last step
// drops the rare values.
type populationEvidenceBudget struct {
	started                     bool
	values, samples             int
	listedValues, listedSamples int
	listedRare                  int
	withoutRare                 bool
}

// shrink applies the next step to distributions, in place, and to samples. It
// returns the shorter samples, the note that names every list it has cut, and
// false when no step is left.
func (budget *populationEvidenceBudget) shrink(distributions []storage.PopulationDistribution, samples []storage.PopulationRepresentative, sampleField string, maxBytes int) ([]storage.PopulationRepresentative, *responseBudgetNote, bool) {
	if !budget.started {
		budget.started = true
		for _, distribution := range distributions {
			budget.listedValues = max(budget.listedValues, len(distribution.Values))
			budget.listedRare = max(budget.listedRare, len(distribution.RareValues))
		}
		budget.values, budget.samples = max(budget.listedValues, budget.listedRare), len(samples)
		budget.listedSamples = len(samples)
	}
	switch {
	case budget.values > 1 || budget.samples > 0:
		budget.values, budget.samples = max(1, budget.values/2), halvedBudgetLimit(budget.samples)
	case !budget.withoutRare && budget.listedRare > 0:
		budget.withoutRare = true
	default:
		return samples, nil, false
	}
	rare := budget.values
	if budget.withoutRare {
		rare = 0
	}
	for index := range distributions {
		distributions[index].Values = firstEntries(distributions[index].Values, budget.values)
		distributions[index].RareValues = firstEntries(distributions[index].RareValues, rare)
	}
	samples = firstEntries(samples, budget.samples)

	note := &responseBudgetNote{
		MaxBytes: maxBytes, Cut: []responseBudgetCut{},
		Hint: "Lists were shortened to fit max_bytes; the counts and cohorts are complete. Narrow the condition or raise max_bytes for more values.",
	}
	for _, list := range []struct {
		field               string
		returned, available int
	}{
		{"distributions[].dominant_values", min(budget.values, budget.listedValues), budget.listedValues},
		{"distributions[].rare_values", min(rare, budget.listedRare), budget.listedRare},
		{sampleField, len(samples), budget.listedSamples},
	} {
		if list.returned < list.available {
			note.Cut = append(note.Cut, responseBudgetCut{Field: list.field, Unit: budgetUnitEntries, Returned: list.returned, Available: list.available})
		}
	}
	return samples, note, true
}

// firstEntries returns the first limit entries of values, and an empty list
// rather than nil for none: the output schemas declare arrays.
func firstEntries[T any](values []T, limit int) []T {
	if len(values) > limit {
		values = values[:limit]
	}
	if values == nil {
		return []T{}
	}
	return values
}

func (h *Handler) handleFindHosts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selector, resultErr := h.parsePopulationSelector(ctx, request)
	if resultErr != nil {
		return resultErr, nil
	}
	limit, resultErr := parsePositiveBoundedArgument(request, "limit", defaultFindHostsLimit, maxFindHostsLimit)
	if resultErr != nil {
		return resultErr, nil
	}
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}
	analysis, resultErr := h.runPopulationAnalysis(ctx, selector, storage.PopulationLimits{
		HostSummaries: limit, HostOffset: offset, DistributionValues: 1, RepresentativeSamples: 1,
	})
	if resultErr != nil {
		return resultErr, nil
	}
	selector.response.Exact = analysis.Condition.ExactPredicates
	var nextOffset *int
	if analysis.HostsHasMore {
		next := offset + len(analysis.Hosts)
		nextOffset = &next
	}
	return populationToolResult(findHostsResponse{
		DataVersion: analysis.DataVersion, Selector: selector.response, Condition: analysis.Condition,
		CountBases: analysis.CountBases, Hosts: analysis.Hosts, Count: len(analysis.Hosts), Total: analysis.HostsTotal,
		Offset: offset, Limit: limit, HasMore: analysis.HostsHasMore, NextOffset: nextOffset,
		Unattributed: analysis.Unattributed, Cohorts: populationCohortResponses(analysis.Cohorts),
		ExclusionsApplied: selector.exclusionsSet, PopulationContext: h.populationContext(ctx), Warnings: analysis.Warnings,
	}), nil
}

func (h *Handler) handleGetHost(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	hostname := strings.TrimSpace(mcp.ParseString(request, "hostname", ""))
	if hostname == "" {
		return toolError("hostname is required"), nil
	}
	scanID := strings.TrimSpace(mcp.ParseString(request, "scan_id", ""))
	minScore := mcp.ParseFloat64(request, "min_score", 50)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
	}
	findingLimit, resultErr := parsePositiveBoundedArgument(request, "finding_limit", defaultHostFindingLimit, maxHostFindingLimit)
	if resultErr != nil {
		return resultErr, nil
	}
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	scanList, err := h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	if err != nil {
		return toolError("Failed to list source scans", map[string]interface{}{"details": err.Error()}), nil
	}
	canonicalHostname := canonicalPopulationHostname(snapshot, scanList, hostname)
	filter := storage.EventsFilter{Hostname: canonicalHostname, IncludeUntimed: true}
	if scanID != "" {
		identity := storage.ScanIdentity{Hostname: canonicalHostname, ScanID: scanID}
		filter.Scan = &storage.ScanFilter{Active: true, Included: []storage.ScanIdentity{identity}, Known: []storage.ScanIdentity{identity}}
	}
	exclusionsSet, resultErr := h.applyPopulationExclusions(request, &filter)
	if resultErr != nil {
		return resultErr, nil
	}
	populationQuery := storage.PopulationQuery{
		Filter: filter, Meta: snapshot.meta.Ingestion, ExpectedGeneration: snapshot.generation,
		Limits: storage.PopulationLimits{HostSummaries: 1, DistributionValues: maxHostDistributionValues, RepresentativeSamples: 1},
	}
	analysis, err := h.analyzePopulationForSnapshot(ctx, snapshot, populationQuery)
	if err != nil {
		return toolError("Failed to summarize host", map[string]interface{}{"details": err.Error()}), nil
	}
	scans := filterPopulationScanResponses(scanList.Scans, canonicalHostname, scanID, nil, nil)
	hostExists := analysis.Matches.AffectedHosts > 0 || len(scans) > 0
	if scanID == "" {
		hostExists = hostExists || caseMetaHasHostname(snapshot.meta.Hostnames, hostname)
	}
	if !hostExists {
		return toolError("Host not found", map[string]interface{}{"hostname": hostname}), nil
	}
	if len(analysis.Hosts) > 0 {
		canonicalHostname = analysis.Hosts[0].Hostname
	} else if len(scans) > 0 {
		canonicalHostname = scans[0].Hostname
	}
	importantFilter := filter
	importantFilter.MinScore = minScore
	// Only the findings and their count are returned, not their distributions.
	importantQuery := storage.PopulationQuery{
		Filter: importantFilter, Meta: snapshot.meta.Ingestion, ExpectedGeneration: snapshot.generation,
		Limits:               storage.PopulationLimits{HostSummaries: 1, RepresentativeSamples: findingLimit},
		WithoutDistributions: true,
	}
	important, err := h.analyzePopulationForSnapshot(ctx, snapshot, importantQuery)
	if err != nil {
		return toolError("Failed to load important host findings", map[string]interface{}{"details": err.Error()}), nil
	}
	distributions, findings, outputBounds := boundPopulationEvidence(compactHostDistributions(analysis.Distributions), important.RepresentativeSamples, "important_findings[]")
	warnings := populationOutputWarnings(analysis.Warnings, outputBounds)
	response := hostPopulationResponse{
		DataVersion: analysis.DataVersion, Hostname: canonicalHostname, ScanID: scanID,
		ScanCount: len(scans), HasMultipleScans: len(scans) > 1, Counts: analysis.Matches,
		Unattributed: analysis.Unattributed, Scans: scans, Cohorts: populationCohortResponses(analysis.Cohorts),
		Distributions: distributions, ImportantFindings: findings, ImportantFindingsLimit: findingLimit,
		ImportantFindingsMayMore: important.Matches.SourceRecords > int64(len(findings)),
		CountBases:               analysis.CountBases, ExclusionsApplied: exclusionsSet, OutputBounds: outputBounds,
		PopulationContext: populationContextFromScanList(snapshot, scanList), Warnings: warnings,
	}
	var evidence populationEvidenceBudget
	fitResponseBudget(ctx, &response, func(_, maxBytes int) bool {
		listed := len(response.ImportantFindings)
		var cut bool
		response.ImportantFindings, response.ResponseBudget, cut = evidence.shrink(response.Distributions, response.ImportantFindings, "important_findings", maxBytes)
		response.ImportantFindingsMayMore = response.ImportantFindingsMayMore || len(response.ImportantFindings) < listed
		return cut
	})
	return populationToolResult(response), nil
}

func (h *Handler) handleListScans(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	list, err := h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	if err != nil {
		return toolError("Failed to list source scans", map[string]interface{}{"details": err.Error()}), nil
	}
	hostname := strings.TrimSpace(mcp.ParseString(request, "hostname", ""))
	scanID := strings.TrimSpace(mcp.ParseString(request, "scan_id", ""))
	states, resultErr := parseScanStateArray(request, "states")
	if resultErr != nil {
		return resultErr, nil
	}
	var eligible *bool
	if mcp.ParseArgument(request, "population_eligible", nil) != nil {
		value := mcp.ParseBoolean(request, "population_eligible", false)
		eligible = &value
	}
	filtered := filterPopulationScanResponses(list.Scans, hostname, scanID, states, eligible)
	limit, resultErr := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
	if resultErr != nil {
		return resultErr, nil
	}
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := filtered[offset:end]
	hasMore := end < total
	var nextOffset *int
	if hasMore {
		nextOffset = &end
	}
	return populationToolResult(listScansResponse{
		DataVersion: list.DataVersion, CountBases: list.CountBases, Scans: page,
		Summary: summarizePopulationScans(filtered), Count: len(page), Total: total,
		Offset: offset, Limit: limit, HasMore: hasMore, NextOffset: nextOffset,
		Unattributed: list.Unattributed, PopulationContext: populationContextFromScanList(snapshot, list), Warnings: list.Warnings,
	}), nil
}

func populationToolResult[T any](value T) *mcp.CallToolResult {
	fallback, err := json.Marshal(value)
	if err != nil {
		return toolError("Failed to encode tool response", map[string]interface{}{"details": err.Error()})
	}
	if len(fallback) > maxPopulationResponseBytes {
		return toolError("Population result exceeds the safe MCP response bound", map[string]interface{}{
			"response_bytes": len(fallback), "max_response_bytes": maxPopulationResponseBytes,
			"hint": "Use a narrower exact selector or lower the requested distribution, sample, host, or finding limit.",
		})
	}
	return mcp.NewToolResultStructured(value, string(fallback))
}

func compactHostDistributions(distributions []storage.PopulationDistribution) []storage.PopulationDistribution {
	allowed := map[string]struct{}{"object_type": {}, "module": {}, "score_band": {}}
	result := make([]storage.PopulationDistribution, 0, len(allowed))
	for _, distribution := range distributions {
		if _, ok := allowed[distribution.Dimension]; !ok {
			continue
		}
		if len(distribution.Values) > maxHostDistributionValues {
			distribution.Values = distribution.Values[:maxHostDistributionValues]
		}
		if len(distribution.RareValues) > maxHostDistributionValues {
			distribution.RareValues = distribution.RareValues[:maxHostDistributionValues]
		}
		result = append(result, distribution)
	}
	return result
}

func boundPopulationEvidence(distributions []storage.PopulationDistribution, samples []storage.PopulationRepresentative, sampleField string) ([]storage.PopulationDistribution, []storage.PopulationRepresentative, populationOutputBounds) {
	bounds := populationOutputBounds{
		MaxStringBytes: maxPopulationDisplayStringBytes,
		BoundedFields: []string{
			"distributions[title|entity|path].dominant_values[].value",
			"distributions[title|entity|path].rare_values[].value",
			sampleField + ".title",
			sampleField + ".entity",
			sampleField + ".source_file",
		},
		MarkerFormat: "<prefix>...[truncated sha256=<full-value-sha256> bytes=<original-bytes>]",
	}

	// Lists the output schema requires start non-nil: a nil slice encodes as
	// null, which a validating client rejects where the schema says array.
	boundedDistributions := make([]storage.PopulationDistribution, len(distributions))
	for index, distribution := range distributions {
		boundedDistributions[index] = distribution
		boundedDistributions[index].Values = append(make([]storage.PopulationDistributionValue, 0, len(distribution.Values)), distribution.Values...)
		boundedDistributions[index].RareValues = append([]storage.PopulationDistributionValue(nil), distribution.RareValues...)
		if distribution.Dimension != "title" && distribution.Dimension != "entity" && distribution.Dimension != "path" {
			continue
		}
		for valueIndex := range boundedDistributions[index].Values {
			boundedDistributions[index].Values[valueIndex].Value = boundPopulationDisplayString(boundedDistributions[index].Values[valueIndex].Value, &bounds)
		}
		for valueIndex := range boundedDistributions[index].RareValues {
			boundedDistributions[index].RareValues[valueIndex].Value = boundPopulationDisplayString(boundedDistributions[index].RareValues[valueIndex].Value, &bounds)
		}
	}

	boundedSamples := append(make([]storage.PopulationRepresentative, 0, len(samples)), samples...)
	for index := range boundedSamples {
		boundedSamples[index].Title = boundPopulationDisplayString(boundedSamples[index].Title, &bounds)
		boundedSamples[index].Entity = boundPopulationDisplayString(boundedSamples[index].Entity, &bounds)
		boundedSamples[index].SourceFile = boundPopulationDisplayString(boundedSamples[index].SourceFile, &bounds)
	}
	return boundedDistributions, boundedSamples, bounds
}

func boundPopulationDisplayString(value string, bounds *populationOutputBounds) string {
	bounded, truncated := truncateWithMarker(value, maxPopulationDisplayStringBytes)
	if truncated {
		bounds.TruncatedValues++
	}
	return bounded
}

func populationOutputWarnings(warnings []string, bounds populationOutputBounds) []string {
	result := append(make([]string, 0, len(warnings)+1), warnings...)
	if bounds.TruncatedValues > 0 {
		result = append(result, fmt.Sprintf("%d long title/entity/path/source-file value(s) were truncated for MCP output. Each marker includes the SHA-256 and original byte length; use a representative event_id with get_event to retrieve full event evidence.", bounds.TruncatedValues))
	}
	return result
}

func (h *Handler) parsePopulationSelector(ctx context.Context, request mcp.CallToolRequest) (*populationToolSelector, *mcp.CallToolResult) {
	eventID := strings.TrimSpace(mcp.ParseString(request, "event_id", ""))
	rawCondition := mcp.ParseArgument(request, "condition", nil)
	if (eventID == "") == (rawCondition == nil) {
		return nil, toolError("exactly one of event_id or condition is required", map[string]interface{}{
			"hint": "Use event_id for an exact pivot fingerprint, or condition for an explicit text/exact filter.",
		})
	}
	var selector *populationToolSelector
	var resultErr *mcp.CallToolResult
	if eventID != "" {
		selector, resultErr = h.pivotPopulationSelector(ctx, request, eventID)
	} else {
		selector, resultErr = conditionPopulationSelector(request, rawCondition)
	}
	if resultErr != nil {
		return nil, resultErr
	}
	exclusionsSet, resultErr := h.applyPopulationExclusions(request, &selector.filter)
	if resultErr != nil {
		return nil, resultErr
	}
	selector.exclusionsSet = exclusionsSet
	return selector, nil
}

// pivotPopulationSelector selects the events that share the pivot event's
// values of match_fields.
func (h *Handler) pivotPopulationSelector(ctx context.Context, request mcp.CallToolRequest, eventID string) (*populationToolSelector, *mcp.CallToolResult) {
	selector := &populationToolSelector{filter: storage.EventsFilter{IncludeUntimed: true}}
	if invalid := h.validateEventID(ctx, eventID); invalid != nil {
		return nil, invalid
	}
	event, err := h.query.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return nil, eventLookupError(eventID, err)
	}
	fields, arrayErr := parseStrictStringArray(request, "match_fields")
	if arrayErr != nil {
		return nil, arrayErr
	}
	if len(fields) == 0 {
		fields = defaultPopulationPivotFields
	}
	if len(fields) > 4 {
		return nil, toolError("match_fields accepts at most 4 fields")
	}
	seen := make(map[string]struct{}, len(fields))
	for _, rawField := range fields {
		field, fieldErr := storage.NormalizePopulationExactField(rawField)
		if fieldErr != nil {
			return nil, toolError("Invalid match field", map[string]interface{}{"field": rawField, "details": fieldErr.Error()})
		}
		if _, duplicate := seen[field]; duplicate {
			continue
		}
		value, err := populationPivotFieldValue(event, field)
		if err != nil {
			return nil, toolError("Pivot field is unavailable", map[string]interface{}{
				"event_id": eventID, "field": field, "details": err.Error(),
				"hint": "Choose one or more non-empty exact fields or scalar object paths. The default entity pivot requires a non-empty stored entity.",
			})
		}
		seen[field] = struct{}{}
		selector.exact = append(selector.exact, storage.PopulationExactPredicate{Field: field, Value: value})
		selector.response.MatchFields = append(selector.response.MatchFields, field)
	}
	selector.response.Mode = "pivot_exact"
	selector.response.PivotEventID = eventID
	selector.response.Comparison = "case_insensitive_trimmed_exact_values; object_path_keys_are_case_sensitive"
	selector.response.SemanticClaim = "shared_characteristics_only"
	selector.response.Warning = "Matches share the reported exact characteristics. This does not prove semantic equivalence or a forensic relationship."
	return selector, nil
}

// conditionPopulationSelector selects the events that match an explicit
// condition.
func conditionPopulationSelector(request mcp.CallToolRequest, rawCondition any) (*populationToolSelector, *mcp.CallToolResult) {
	if mcp.ParseArgument(request, "match_fields", nil) != nil {
		return nil, toolError("match_fields is only valid with event_id")
	}
	condition, resultErr := decodePopulationCondition(rawCondition)
	if resultErr != nil {
		return nil, resultErr
	}
	query := ""
	if condition.Query != nil {
		query = strings.TrimSpace(*condition.Query)
	}
	exact, resultErr := populationConditionExact(condition.Exact)
	if resultErr != nil {
		return nil, resultErr
	}
	if resultErr := condition.validate(query, len(exact)); resultErr != nil {
		return nil, resultErr
	}
	selector := &populationToolSelector{
		filter: storage.EventsFilter{IncludeUntimed: true, Search: query, MaxScore: condition.MaxScore, DetectionBearing: condition.DetectionBearing},
		exact:  exact,
		response: populationSelectorResponse{
			Mode: "explicit_filter", Query: query, Exact: append([]storage.PopulationExactPredicate(nil), exact...),
			Comparison:    "exact_values_are_case_insensitive_trimmed; object_path_keys_are_case_sensitive; query_is_case_insensitive_substring",
			SemanticClaim: "filter_matches_only",
			Warning:       "Matching this explicit filter does not establish semantic equivalence or a forensic relationship.",
		},
	}
	if condition.MinScore != nil {
		selector.filter.MinScore = *condition.MinScore
	}
	return selector, nil
}

// populationConditionArguments is the decoded condition argument; a nil
// field was absent or null. The exact values stay untyped, so a refusal can
// name the key whose value is not a string.
type populationConditionArguments struct {
	Query            *string        `json:"query"`
	Exact            map[string]any `json:"exact"`
	MinScore         *float64       `json:"min_score"`
	MaxScore         *float64       `json:"max_score"`
	DetectionBearing *bool          `json:"detection_bearing"`
}

// decodePopulationCondition decodes the condition argument. It refuses a key
// the input schema does not list before decoding: encoding/json matches keys
// case-insensitively, so it would read "Query" as query, or let it replace
// query.
func decodePopulationCondition(raw any) (populationConditionArguments, *mcp.CallToolResult) {
	var condition populationConditionArguments
	object, ok := raw.(map[string]any)
	if !ok {
		return condition, toolError("condition must be a JSON object")
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		if _, ok := populationConditionProperties[key]; !ok {
			return condition, toolError("condition contains an unsupported field", map[string]interface{}{"field": key})
		}
	}
	encoded, err := json.Marshal(object)
	if err == nil {
		err = json.Unmarshal(encoded, &condition)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return condition, toolError(fmt.Sprintf("condition.%s must be %s", typeErr.Field, jsonTypeName(typeErr.Type.Kind())))
	}
	if err != nil {
		return condition, toolError("condition must be a JSON object", map[string]interface{}{"details": err.Error()})
	}
	return condition, nil
}

// jsonTypeName names the JSON type that decodes into a Go value of kind.
func jsonTypeName(kind reflect.Kind) string {
	switch kind {
	case reflect.String:
		return "a string"
	case reflect.Float64:
		return "a number"
	case reflect.Bool:
		return "a boolean"
	default:
		return "a JSON object"
	}
}

// validate checks a condition's trimmed query and score bounds.
func (condition populationConditionArguments) validate(query string, exactPredicates int) *mcp.CallToolResult {
	minScore, maxScore := condition.MinScore, condition.MaxScore
	switch {
	case len(query) > 512:
		return toolError("condition.query must be 512 characters or fewer")
	case query == "" && exactPredicates == 0:
		return toolError("condition requires query or at least one exact predicate", map[string]interface{}{
			"hint": "Score bounds alone do not define a finding or characteristic.",
		})
	case minScore != nil && (*minScore < 0 || *minScore > 100):
		return toolError("condition.min_score must be between 0 and 100")
	case maxScore != nil && (*maxScore < 0 || *maxScore > 100):
		return toolError("condition.max_score must be between 0 and 100")
	case minScore != nil && maxScore != nil && *minScore > *maxScore:
		return toolError("condition.min_score must be less than or equal to condition.max_score")
	}
	return nil
}

// populationConditionExact normalizes the exact predicates of a condition.
// It reads the keys in order, so a refusal does not depend on map order.
// Two keys can name one field ("title" and "Title"): the second is dropped
// when it gives the same value and refused when it gives another, because
// the predicates must all match and two values for one field match nothing.
func populationConditionExact(values map[string]any) ([]storage.PopulationExactPredicate, *mcp.CallToolResult) {
	if len(values) > 4 {
		return nil, toolError("condition.exact accepts at most 4 predicates")
	}
	var exact []storage.PopulationExactPredicate
	// The first key of each field, with its value lower-cased as storage
	// compares predicate values.
	type namedValue struct{ key, lowerValue string }
	byField := make(map[string]namedValue, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value, ok := values[key].(string)
		value = strings.TrimSpace(value)
		if !ok || value == "" {
			return nil, toolError("condition.exact values must be non-empty strings", map[string]interface{}{"field": key})
		}
		if len(value) > maxPopulationExactValueBytes {
			return nil, toolError("condition.exact value is too long", map[string]interface{}{"field": key, "max_bytes": maxPopulationExactValueBytes})
		}
		field, fieldErr := storage.NormalizePopulationExactField(key)
		if fieldErr != nil {
			return nil, toolError("condition.exact contains an unsupported field", map[string]interface{}{"field": key, "details": fieldErr.Error()})
		}
		if earlier, named := byField[field]; named {
			if earlier.lowerValue != strings.ToLower(value) {
				return nil, toolError("condition.exact gives one field two values", map[string]interface{}{
					"field": field, "keys": []string{earlier.key, key},
					"hint": "Exact predicates must all match, so two values for one field match no event. Give each field one key.",
				})
			}
			continue
		}
		byField[field] = namedValue{key: key, lowerValue: strings.ToLower(value)}
		exact = append(exact, storage.PopulationExactPredicate{Field: field, Value: value})
	}
	return exact, nil
}

// populationPivotFieldValue reads an exact field of the pivot event. The
// field is normalized: storage.NormalizePopulationExactField returned it.
func populationPivotFieldValue(event *storage.EventRow, field string) (string, error) {
	var value string
	switch field {
	case "object_type":
		value = event.ObjectType
	case "title":
		value = event.Title
	case "entity":
		value = event.StoredEntity
	case "module":
		value = event.Module
	case "level":
		value = event.Level
	case "record_kind":
		value = event.RecordKind
	case "object_id":
		value = event.ObjectID
	default:
		path, ok := strings.CutPrefix(field, "object.")
		if !ok {
			return "", fmt.Errorf("unsupported exact field %q", field)
		}
		scalar, err := scalarAtObjectPath(event.RawObject, path)
		if err != nil {
			return "", err
		}
		value = scalar
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("field is empty")
	}
	if len(value) > maxPopulationExactValueBytes {
		return "", fmt.Errorf("field exceeds the %d-byte exact-pivot limit", maxPopulationExactValueBytes)
	}
	return value, nil
}

// scalarAtObjectPath returns the string, number or boolean at a path of
// dot-separated keys in a raw JSON object.
func scalarAtObjectPath(rawObject, path string) (string, error) {
	var current interface{}
	decoder := json.NewDecoder(strings.NewReader(rawObject))
	decoder.UseNumber()
	if err := decoder.Decode(&current); err != nil {
		return "", fmt.Errorf("raw object is not valid JSON")
	}
	for _, key := range strings.Split(path, ".") {
		mapping, ok := current.(map[string]interface{})
		if !ok {
			return "", fmt.Errorf("object path is not scalar")
		}
		current, ok = mapping[key]
		if !ok {
			return "", fmt.Errorf("object path does not exist")
		}
	}
	switch scalar := current.(type) {
	case string:
		return scalar, nil
	case json.Number:
		return scalar.String(), nil
	case bool:
		return fmt.Sprintf("%t", scalar), nil
	default:
		return "", fmt.Errorf("object path must resolve to a string, number, or boolean")
	}
}

func (h *Handler) applyPopulationExclusions(request mcp.CallToolRequest, filter *storage.EventsFilter) (bool, *mcp.CallToolResult) {
	respect := mcp.ParseBoolean(request, "respect_exclusions", true)
	if !respect {
		return false, nil
	}
	patterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		return false, toolError("Failed to load case exclusion filters", map[string]interface{}{"details": err.Error()})
	}
	filter.ExclusionPatterns = patterns
	return len(patterns) > 0, nil
}

func (h *Handler) runPopulationAnalysis(ctx context.Context, selector *populationToolSelector, limits storage.PopulationLimits) (*storage.PopulationAnalysis, *mcp.CallToolResult) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return nil, toolError("case metadata is unavailable")
	}
	query := storage.PopulationQuery{
		Filter: selector.filter, ExactPredicates: selector.exact, Meta: snapshot.meta.Ingestion,
		Limits: limits, ExpectedGeneration: snapshot.generation,
	}
	analysis, err := h.analyzePopulationForSnapshot(ctx, snapshot, query)
	if err != nil {
		return nil, toolError("Failed to analyze event population", map[string]interface{}{"details": err.Error()})
	}
	return analysis, nil
}

func (h *Handler) analyzePopulationForSnapshot(ctx context.Context, snapshot *mcpQuerySnapshot, query storage.PopulationQuery) (*storage.PopulationAnalysis, error) {
	return h.query.AnalyzePopulationWithLeaseContext(ctx, snapshot.lease, query)
}

func populationCohortResponses(cohorts []storage.PopulationCohort) []populationCohortResponse {
	result := make([]populationCohortResponse, 0, len(cohorts))
	for _, cohort := range cohorts {
		meaning := "positive_evidence_only"
		if cohort.AbsenceIsNegativeEvidence {
			meaning = "prevalence"
		} else if cohort.ScanState == string(storage.ScanStateReceiving) || cohort.ScanState == string(storage.ScanStatePartial) {
			meaning = "observed_so_far_only"
		}
		result = append(result, populationCohortResponse{
			Key: cohort.Key, ScanState: cohort.ScanState, PopulationEligible: cohort.PopulationEligible,
			AbsenceIsNegativeEvidence: cohort.AbsenceIsNegativeEvidence,
			TotalScans:                cohort.TotalScans, MatchingScans: cohort.Matches.AffectedScans,
			ScanRatio:  safeRatio(cohort.Matches.AffectedScans, cohort.TotalScans),
			TotalHosts: cohort.TotalHosts, MatchingHosts: cohort.Matches.AffectedHosts,
			HostRatio: safeRatio(cohort.Matches.AffectedHosts, cohort.TotalHosts), RatioMeaning: meaning,
			Matches: cohort.Matches,
		})
	}
	return result
}

func safeRatio(numerator, denominator int64) *float64 {
	if denominator <= 0 {
		return nil
	}
	value := float64(numerator) / float64(denominator)
	return &value
}

func parseScanStateArray(request mcp.CallToolRequest, key string) (map[string]struct{}, *mcp.CallToolResult) {
	values, resultErr := parseStrictStringArray(request, key)
	if resultErr != nil {
		return nil, resultErr
	}
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if !storage.ValidScanState(value) {
			return nil, toolError(key + " must contain only receiving, complete, partial, or unknown")
		}
		result[value] = struct{}{}
	}
	return result, nil
}

func filterPopulationScanResponses(scans []storage.PopulationScanSummary, hostname, scanID string, states map[string]struct{}, eligible *bool) []populationScanResponse {
	result := make([]populationScanResponse, 0, len(scans))
	for _, scan := range scans {
		if hostname != "" && !strings.EqualFold(strings.TrimSpace(scan.Hostname), hostname) {
			continue
		}
		if scanID != "" && strings.TrimSpace(scan.ScanID) != scanID {
			continue
		}
		if len(states) > 0 {
			if _, ok := states[scan.ScanState]; !ok {
				continue
			}
		}
		if eligible != nil && (!scan.Tracked || scan.PopulationEligible != *eligible) {
			continue
		}
		result = append(result, toPopulationScanResponse(scan))
	}
	return result
}

func toPopulationScanResponse(scan storage.PopulationScanSummary) populationScanResponse {
	var eligible *bool
	if scan.Tracked {
		value := scan.PopulationEligible
		eligible = &value
	}
	return populationScanResponse{
		Hostname: scan.Hostname, ScanID: scan.ScanID, Tracked: scan.Tracked, State: scan.ScanState,
		StateBasis: populationScanStateBasis(scan), CompletionEvidence: scan.CompletionEvidence,
		Coverage: scan.Coverage, PopulationEligible: eligible, ReceivedRecords: scan.ReceivedRecords,
		QueryableTimelineRows: scan.QueryableTimelineRows, QueryableSourceRecords: scan.QueryableSourceRecords,
		DetectionBearingSourceRecords: scan.DetectionBearingSourceRecords, MaxScore: scan.MaxScore,
		FirstReceivedAt: scan.FirstReceivedAt, LastReceivedAt: scan.LastReceivedAt, FinishObservedAt: scan.FinishObservedAt,
	}
}

func populationScanStateBasis(scan storage.PopulationScanSummary) string {
	if !scan.Tracked {
		return "events_only_untracked"
	}
	switch scan.ScanState {
	case string(storage.ScanStateComplete):
		return "finish_marker_observed"
	case string(storage.ScanStateReceiving):
		return "ingestion_open_completion_not_observed"
	case string(storage.ScanStatePartial):
		return "sealed_completion_not_observed"
	default:
		return "metadata_insufficient"
	}
}

func summarizePopulationScans(scans []populationScanResponse) scanListSummary {
	result := scanListSummary{States: map[string]int{
		string(storage.ScanStateReceiving): 0, string(storage.ScanStateComplete): 0,
		string(storage.ScanStatePartial): 0, string(storage.ScanStateUnknown): 0,
	}}
	for _, scan := range scans {
		result.States[scan.State]++
		if scan.Tracked {
			result.Tracked++
			if scan.PopulationEligible != nil && *scan.PopulationEligible {
				result.Eligible++
			} else {
				result.Ineligible++
			}
		} else {
			result.Untracked++
		}
	}
	return result
}

func caseMetaHasHostname(hostnames []string, hostname string) bool {
	for _, candidate := range hostnames {
		if strings.EqualFold(strings.TrimSpace(candidate), hostname) {
			return true
		}
	}
	return false
}

func canonicalPopulationHostname(snapshot *mcpQuerySnapshot, list *storage.PopulationScanList, hostname string) string {
	if list != nil {
		for _, scan := range list.Scans {
			if strings.EqualFold(strings.TrimSpace(scan.Hostname), hostname) {
				return strings.TrimSpace(scan.Hostname)
			}
		}
	}
	if snapshot != nil && snapshot.meta != nil {
		for _, candidate := range snapshot.meta.Hostnames {
			if strings.EqualFold(strings.TrimSpace(candidate), hostname) {
				return strings.TrimSpace(candidate)
			}
		}
	}
	return hostname
}
