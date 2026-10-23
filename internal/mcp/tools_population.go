package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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
}

func (h *Handler) registerPopulationTools() {
	selectorOptions := populationSelectorToolOptions()
	readOnlyOptions := populationReadOnlyToolOptions()

	statisticsOptions := append([]mcp.ToolOption{}, selectorOptions...)
	statisticsOptions = append(statisticsOptions,
		mcp.WithDescription("Measure how common an exact event characteristic or explicit filter is across hosts and scans. Returns distinct source-record, scan, and host counts; a completed eligible denominator; receiving/partial observed-so-far cohorts; dominant and rare attributes; and bounded samples. Shared characteristics are not forensic relationships."),
		mcp.WithNumber("distribution_limit", mcp.Description("Dominant and rare values per distribution (default 8, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationDistributionLimit)),
		mcp.WithNumber("sample_limit", mcp.Description("Representative source records (default 5, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationSampleLimit)),
		mcp.WithOutputSchema[eventStatisticsResponse](),
	)
	statisticsOptions = append(statisticsOptions, readOnlyOptions...)
	h.addTool(mcp.NewTool("get_event_statistics", statisticsOptions...), h.handleGetEventStatistics)

	findHostOptions := append([]mcp.ToolOption{}, selectorOptions...)
	findHostOptions = append(findHostOptions,
		mcp.WithDescription("Find affected hosts for an exact event characteristic or explicit filter without returning every matching event. Results are compact, paginated host summaries."),
		mcp.WithNumber("limit", mcp.Description("Host summaries per page (default 50, max 200)"), integerArgument(), mcp.Min(1), mcp.Max(maxFindHostsLimit)),
		mcp.WithNumber("offset", mcp.Description("Host pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		mcp.WithOutputSchema[findHostsResponse](),
	)
	findHostOptions = append(findHostOptions, readOnlyOptions...)
	h.addTool(mcp.NewTool("find_hosts", findHostOptions...), h.handleFindHosts)

	h.addTool(mcp.NewTool("get_host",
		mcp.WithDescription("Get a compact host-centric summary: scans and lifecycle state, source-record counts, score/module/object distributions, and bounded important findings. This does not return the entire host log."),
		mcp.WithString("hostname", mcp.Required(), mcp.Description("Exact hostname (case-insensitive)")),
		mcp.WithString("scan_id", mcp.Description("Optional scan ID; interpreted together with hostname")),
		mcp.WithNumber("min_score", mcp.Description("Minimum score for important_findings (default 50)"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("finding_limit", mcp.Description("Maximum important findings (default 20, max 50)"), integerArgument(), mcp.Min(1), mcp.Max(maxHostFindingLimit)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Apply saved case exclusion filters (default true)")),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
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
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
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

func populationReadOnlyToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	}
}

func populationSelectorToolOptions() []mcp.ToolOption {
	conditionProperties := map[string]any{
		"query": map[string]any{"type": "string", "description": "Case-insensitive text filter; a text match is not semantic equivalence"},
		"exact": map[string]any{
			"type": "object", "description": "One to four exact characteristic predicates; keys are normalized fields or safe scalar object.<path> fields (JSON path key spelling is case-sensitive)",
			"additionalProperties": map[string]any{"type": "string", "maxLength": maxPopulationExactValueBytes}, "maxProperties": 4,
		},
		"min_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
		"max_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
		"detection_bearing": map[string]any{"type": "boolean"},
	}
	return []mcp.ToolOption{
		mcp.WithString("event_id", mcp.Description("Pivot event. Mutually exclusive with condition. Defaults to exact object_type + the stored normalized entity used by population queries.")),
		mcp.WithArray("match_fields", mcp.Description("Optional exact pivot fields (1-4): object_type, title, entity, module, level, record_kind, object_id, or safe scalar object.<path>; JSON path key spelling is case-sensitive"), mcp.WithStringItems(mcp.MinLength(1), mcp.MaxLength(270)), mcp.MinItems(1), mcp.MaxItems(4), mcp.UniqueItems(true)),
		mcp.WithObject("condition", mcp.Description("Explicit filter. Mutually exclusive with event_id and must contain query or exact predicates."), mcp.Properties(conditionProperties), mcp.AdditionalProperties(false)),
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
	return populationToolResult(eventStatisticsResponse{
		DataVersion: analysis.DataVersion, Selector: selector.response, Condition: analysis.Condition,
		CountBases: analysis.CountBases, Matches: analysis.Matches, Unattributed: analysis.Unattributed,
		Cohorts: populationCohortResponses(analysis.Cohorts), Distributions: distributions,
		RepresentativeSamples: samples, ExclusionsApplied: selector.exclusionsSet, OutputBounds: outputBounds,
		PopulationContext: h.populationContext(ctx), Warnings: warnings,
	}), nil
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
	var scanList *storage.PopulationScanList
	if snapshot.lease != nil {
		scanList, err = h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	} else {
		scanList, err = h.query.ListPopulationScansContext(ctx, snapshot.meta.Ingestion, snapshot.generation)
	}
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
	importantQuery := storage.PopulationQuery{
		Filter: importantFilter, Meta: snapshot.meta.Ingestion, ExpectedGeneration: snapshot.generation,
		Limits: storage.PopulationLimits{HostSummaries: 1, DistributionValues: 1, RepresentativeSamples: findingLimit},
	}
	important, err := h.analyzePopulationForSnapshot(ctx, snapshot, importantQuery)
	if err != nil {
		return toolError("Failed to load important host findings", map[string]interface{}{"details": err.Error()}), nil
	}
	distributions, findings, outputBounds := boundPopulationEvidence(compactHostDistributions(analysis.Distributions), important.RepresentativeSamples, "important_findings[]")
	warnings := populationOutputWarnings(analysis.Warnings, outputBounds)
	return populationToolResult(hostPopulationResponse{
		DataVersion: analysis.DataVersion, Hostname: canonicalHostname, ScanID: scanID,
		ScanCount: len(scans), HasMultipleScans: len(scans) > 1, Counts: analysis.Matches,
		Unattributed: analysis.Unattributed, Scans: scans, Cohorts: populationCohortResponses(analysis.Cohorts),
		Distributions: distributions, ImportantFindings: findings, ImportantFindingsLimit: findingLimit,
		ImportantFindingsMayMore: important.Matches.SourceRecords > int64(len(findings)),
		CountBases:               analysis.CountBases, ExclusionsApplied: exclusionsSet, OutputBounds: outputBounds,
		PopulationContext: populationContextFromScanList(snapshot, scanList), Warnings: warnings,
	}), nil
}

func (h *Handler) handleListScans(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	var list *storage.PopulationScanList
	if snapshot.lease != nil {
		list, err = h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	} else {
		list, err = h.query.ListPopulationScansContext(ctx, snapshot.meta.Ingestion, snapshot.generation)
	}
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
		return mcp.NewToolResultError(fmt.Sprintf("failed to marshal population tool response: %v", err))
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
	if len(value) <= maxPopulationDisplayStringBytes {
		return value
	}
	digest := sha256.Sum256([]byte(value))
	marker := fmt.Sprintf("...[truncated sha256=%x bytes=%d]", digest, len(value))
	prefixBytes := maxPopulationDisplayStringBytes - len(marker)
	if prefixBytes < 0 {
		prefixBytes = 0
	}
	for prefixBytes > 0 && !utf8.ValidString(value[:prefixBytes]) {
		prefixBytes--
	}
	bounds.TruncatedValues++
	return value[:prefixBytes] + marker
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
	selector := &populationToolSelector{filter: storage.EventsFilter{IncludeUntimed: true}}
	if eventID != "" {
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
			fields = []string{"object_type", "entity"}
		}
		if len(fields) > 4 {
			return nil, toolError("match_fields accepts at most 4 fields")
		}
		seen := make(map[string]struct{}, len(fields))
		for _, rawField := range fields {
			field, fieldErr := normalizeMCPPopulationExactField(rawField)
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
	} else {
		if mcp.ParseArgument(request, "match_fields", nil) != nil {
			return nil, toolError("match_fields is only valid with event_id")
		}
		condition, ok := rawCondition.(map[string]interface{})
		if !ok {
			return nil, toolError("condition must be a JSON object")
		}
		if resultErr := parseExplicitPopulationCondition(condition, selector); resultErr != nil {
			return nil, resultErr
		}
	}
	exclusionsSet, resultErr := h.applyPopulationExclusions(request, &selector.filter)
	if resultErr != nil {
		return nil, resultErr
	}
	selector.exclusionsSet = exclusionsSet
	return selector, nil
}

func parseExplicitPopulationCondition(condition map[string]interface{}, selector *populationToolSelector) *mcp.CallToolResult {
	allowed := map[string]struct{}{"query": {}, "exact": {}, "min_score": {}, "max_score": {}, "detection_bearing": {}}
	for key := range condition {
		if _, ok := allowed[key]; !ok {
			return toolError("condition contains an unsupported field", map[string]interface{}{"field": key})
		}
	}
	query := ""
	if raw, present := condition["query"]; present && raw != nil {
		var ok bool
		query, ok = raw.(string)
		if !ok {
			return toolError("condition.query must be a string")
		}
	}
	query = strings.TrimSpace(query)
	if len(query) > 512 {
		return toolError("condition.query must be 512 characters or fewer")
	}
	selector.filter.Search = query
	if raw, ok := condition["exact"]; ok && raw != nil {
		exact, ok := raw.(map[string]interface{})
		if !ok {
			return toolError("condition.exact must be a JSON object")
		}
		if len(exact) > 4 {
			return toolError("condition.exact accepts at most 4 predicates")
		}
		for field, rawValue := range exact {
			value, ok := rawValue.(string)
			value = strings.TrimSpace(value)
			if !ok || value == "" {
				return toolError("condition.exact values must be non-empty strings", map[string]interface{}{"field": field})
			}
			if len(value) > maxPopulationExactValueBytes {
				return toolError("condition.exact value is too long", map[string]interface{}{"field": field, "max_bytes": maxPopulationExactValueBytes})
			}
			normalizedField, fieldErr := normalizeMCPPopulationExactField(field)
			if fieldErr != nil {
				return toolError("condition.exact contains an unsupported field", map[string]interface{}{"field": field, "details": fieldErr.Error()})
			}
			selector.exact = append(selector.exact, storage.PopulationExactPredicate{Field: normalizedField, Value: value})
		}
	}
	if query == "" && len(selector.exact) == 0 {
		return toolError("condition requires query or at least one exact predicate", map[string]interface{}{
			"hint": "Score bounds alone do not define a finding or characteristic.",
		})
	}
	minScore, present, err := populationNumber(condition, "min_score")
	if err != nil {
		return toolError(err.Error())
	}
	if present {
		if minScore < 0 || minScore > 100 {
			return toolError("condition.min_score must be between 0 and 100")
		}
		selector.filter.MinScore = minScore
	}
	maxScore, maxPresent, err := populationNumber(condition, "max_score")
	if err != nil {
		return toolError(err.Error())
	}
	if maxPresent {
		if maxScore < 0 || maxScore > 100 {
			return toolError("condition.max_score must be between 0 and 100")
		}
		if minScore > maxScore {
			return toolError("condition.min_score must be less than or equal to condition.max_score")
		}
		selector.filter.MaxScore = &maxScore
	}
	if raw, present := condition["detection_bearing"]; present {
		value, ok := raw.(bool)
		if !ok {
			return toolError("condition.detection_bearing must be a boolean")
		}
		selector.filter.DetectionBearing = &value
	}
	selector.response.Mode = "explicit_filter"
	selector.response.Query = query
	selector.response.Exact = append([]storage.PopulationExactPredicate(nil), selector.exact...)
	selector.response.Comparison = "exact_values_are_case_insensitive_trimmed; object_path_keys_are_case_sensitive; query_is_case_insensitive_substring"
	selector.response.SemanticClaim = "filter_matches_only"
	selector.response.Warning = "Matching this explicit filter does not establish semantic equivalence or a forensic relationship."
	return nil
}

func populationNumber(values map[string]interface{}, key string) (float64, bool, error) {
	raw, present := values[key]
	if !present || raw == nil {
		return 0, false, nil
	}
	switch value := raw.(type) {
	case float64:
		return value, true, nil
	case float32:
		return float64(value), true, nil
	case int:
		return float64(value), true, nil
	case int64:
		return float64(value), true, nil
	case json.Number:
		parsed, err := value.Float64()
		return parsed, true, err
	default:
		return 0, true, fmt.Errorf("condition.%s must be a number", key)
	}
}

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
		if !strings.HasPrefix(field, "object.") {
			return "", fmt.Errorf("unsupported exact field %q", field)
		}
		var object interface{}
		decoder := json.NewDecoder(strings.NewReader(event.RawObject))
		decoder.UseNumber()
		if err := decoder.Decode(&object); err != nil {
			return "", fmt.Errorf("raw object is not valid JSON")
		}
		current := object
		parts := strings.Split(strings.TrimPrefix(field, "object."), ".")
		if len(parts) == 0 || len(parts) > 4 {
			return "", fmt.Errorf("object paths support one to four simple keys")
		}
		for _, part := range parts {
			if part == "" || strings.ContainsAny(part, "[]$*'") {
				return "", fmt.Errorf("unsafe object path")
			}
			mapping, ok := current.(map[string]interface{})
			if !ok {
				return "", fmt.Errorf("object path is not scalar")
			}
			current, ok = mapping[part]
			if !ok {
				return "", fmt.Errorf("object path does not exist")
			}
		}
		switch scalar := current.(type) {
		case string:
			value = scalar
		case json.Number:
			value = scalar.String()
		case bool:
			value = fmt.Sprintf("%t", scalar)
		default:
			return "", fmt.Errorf("object path must resolve to a string, number, or boolean")
		}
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

func normalizeMCPPopulationExactField(raw string) (string, error) {
	field := strings.TrimSpace(raw)
	if field == "" {
		return "", fmt.Errorf("field is empty")
	}
	lower := strings.ToLower(field)
	switch lower {
	case "object_type", "title", "entity", "module", "level", "record_kind", "object_id":
		return lower, nil
	}
	if !strings.HasPrefix(lower, "object.") {
		return "", fmt.Errorf("supported fields are normalized event fields or object.<key>[.<key>...]")
	}
	suffix := field[len("object."):]
	parts := strings.Split(suffix, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return "", fmt.Errorf("object paths support one to four simple keys")
	}
	for _, part := range parts {
		if !validMCPPopulationObjectKey(part) {
			return "", fmt.Errorf("object path keys must start with a letter or underscore and contain at most 64 letters, digits, or underscores")
		}
	}
	return "object." + suffix, nil
}

func validMCPPopulationObjectKey(key string) bool {
	if len(key) == 0 || len(key) > 64 || !isMCPPopulationLetterOrUnderscore(key[0]) {
		return false
	}
	for index := 1; index < len(key); index++ {
		character := key[index]
		if !isMCPPopulationLetterOrUnderscore(character) && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func isMCPPopulationLetterOrUnderscore(character byte) bool {
	return character == '_' || character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z'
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
	if snapshot.lease != nil {
		return h.query.AnalyzePopulationWithLeaseContext(ctx, snapshot.lease, query)
	}
	return h.query.AnalyzePopulationContext(ctx, query)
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

func parsePositiveBoundedArgument(request mcp.CallToolRequest, name string, fallback, maximum int) (int, *mcp.CallToolResult) {
	value := mcp.ParseInt(request, name, fallback)
	if value <= 0 {
		return 0, toolError(name + " must be greater than zero")
	}
	if value > maximum {
		value = maximum
	}
	return value, nil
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

func parseStrictStringArray(request mcp.CallToolRequest, key string) ([]string, *mcp.CallToolResult) {
	raw := mcp.ParseArgument(request, key, nil)
	if raw == nil {
		return nil, nil
	}
	switch values := raw.(type) {
	case []string:
		result := make([]string, len(values))
		copy(result, values)
		return result, nil
	case []interface{}:
		result := make([]string, 0, len(values))
		for _, rawValue := range values {
			value, ok := rawValue.(string)
			if !ok {
				return nil, toolError(key + " must be an array of strings")
			}
			result = append(result, value)
		}
		return result, nil
	default:
		return nil, toolError(key + " must be an array of strings")
	}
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
