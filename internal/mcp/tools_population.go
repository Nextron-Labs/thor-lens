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
	Mode         string                             `json:"mode"`
	PivotEventID string                             `json:"pivot_event_id,omitempty"`
	MatchFields  []string                           `json:"match_fields,omitempty"`
	Exact        []storage.PopulationExactPredicate `json:"exact,omitempty"`
	Query        string                             `json:"query,omitempty"`
	// Comparison, SemanticClaim and Warning explain how to read the match;
	// a reply cut to a small budget leaves them out.
	Comparison    string `json:"comparison,omitempty"`
	SemanticClaim string `json:"semantic_claim,omitempty"`
	Warning       string `json:"warning,omitempty"`
}

type populationToolSelector struct {
	filter storage.EventsFilter
	exact  []storage.PopulationExactPredicate
	// predicates and excludeSearch are the parts of a condition beyond one
	// exact value per field; the reply echoes them in condition.
	predicates    []storage.PopulationPredicate
	excludeSearch string
	response      populationSelectorResponse
	exclusionsSet bool
}

// query returns the storage query of the selector.
func (selector *populationToolSelector) query(snapshot *mcpQuerySnapshot, limits storage.PopulationLimits) storage.PopulationQuery {
	return storage.PopulationQuery{
		Filter: selector.filter, ExactPredicates: selector.exact, Predicates: selector.predicates, ExcludeSearch: selector.excludeSearch,
		Meta: snapshot.meta.Ingestion, Limits: limits, ExpectedGeneration: snapshot.generation,
	}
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
	DataVersion uint64                      `json:"data_version"`
	Selector    populationSelectorResponse  `json:"selector"`
	Condition   storage.PopulationCondition `json:"condition"`
	// Include names the parts the call asked for besides the counts, so an
	// empty list is not mistaken for a part that was left out.
	Include               []string                             `json:"include"`
	PresentFields         *storage.PopulationPresentFields     `json:"present_fields,omitempty"`
	SampleGroups          *storage.PopulationSampleGroups      `json:"sample_groups,omitempty"`
	TimeHistogram         *storage.PopulationTimeHistogram     `json:"time_histogram,omitempty"`
	CountBases            *storage.PopulationCountBases        `json:"count_bases,omitempty"`
	Matches               storage.PopulationMatchCounts        `json:"matches"`
	Unattributed          storage.PopulationUnattributedCounts `json:"unattributed"`
	Cohorts               []populationCohortResponse           `json:"cohorts"`
	Distributions         []storage.PopulationDistribution     `json:"distributions"`
	RepresentativeSamples []storage.PopulationRepresentative   `json:"representative_samples"`
	ExclusionsApplied     bool                                 `json:"exclusions_applied"`
	OutputBounds          *populationOutputBounds              `json:"output_bounds,omitempty"`
	PopulationContext     populationContext                    `json:"population_context"`
	Warnings              []string                             `json:"warnings"`
	ResponseBudget        *responseBudgetNote                  `json:"response_budget,omitempty"`
}

type findHostsResponse struct {
	DataVersion       uint64                               `json:"data_version"`
	Selector          populationSelectorResponse           `json:"selector"`
	Condition         storage.PopulationCondition          `json:"condition"`
	CountBases        *storage.PopulationCountBases        `json:"count_bases,omitempty"`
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
	Kind                          string     `json:"kind,omitempty"`
	ServiceHostname               string     `json:"service_hostname,omitempty"`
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
	CountBases               *storage.PopulationCountBases        `json:"count_bases,omitempty"`
	ExclusionsApplied        bool                                 `json:"exclusions_applied"`
	OutputBounds             *populationOutputBounds              `json:"output_bounds,omitempty"`
	PopulationContext        populationContext                    `json:"population_context"`
	Warnings                 []string                             `json:"warnings"`
	ResponseBudget           *responseBudgetNote                  `json:"response_budget,omitempty"`
}

func (h *Handler) registerPopulationTools() {
	selectorOptions := populationSelectorToolOptions()

	statisticsOptions := append([]mcp.ToolOption{}, selectorOptions...)
	statisticsOptions = append(statisticsOptions,
		mcp.WithDescription("Measure how common an exact event characteristic or explicit filter is across hosts and scans. Returns distinct source-record, scan, and host counts; a completed eligible denominator; receiving/partial observed-so-far cohorts; dominant and rare attributes; and bounded samples. Shared characteristics are not forensic relationships."),
		mcp.WithArray("include", mcp.Description("Parts to return besides the counts and cohorts: distributions, samples, present_fields (the object fields the matches carry, to find which field to distribute or test), time (when the matches are dated). Default: distributions and samples. counts returns the counts alone."),
			mcp.WithStringEnumItems(populationIncludeParts), mcp.UniqueItems(true)),
		mcp.WithString("sample_by", mcp.Description("Also return samples per value of this field, for its dominant and its rare values (distribution_limit of each): a field as in fields, except score_band")),
		mcp.WithNumber("samples_per_group", mcp.Description("Samples per sample_by value, from different hosts where possible (default 1, max 5)"), integerArgument(), mcp.Min(1), mcp.Max(storage.MaxPopulationSamplesPerGroup)),
		mcp.WithString("time_bucket", mcp.Description("Bucket of the time part: hour, day, week, month or year. Default: the finest that keeps the histogram short"), mcp.Enum(storage.PopulationTimeBucketUnits()...)),
		mcp.WithArray("fields", mcp.Description("Fields to distribute instead of the default dimensions: a default dimension, level, record_kind, object_id, or a scalar object path as in condition.exact"),
			mcp.WithStringItems(mcp.MinLength(1), mcp.MaxLength(270)), mcp.MinItems(1), mcp.MaxItems(storage.MaxPopulationDistributionFields), mcp.UniqueItems(true)),
		mcp.WithNumber("distribution_limit", mcp.Description("Dominant and rare values per distribution (default 8, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationDistributionLimit)),
		mcp.WithNumber("sample_limit", mcp.Description("Representative source records (default 5, max 20)"), integerArgument(), mcp.Min(1), mcp.Max(maxMCPPopulationSampleLimit)),
		mcp.WithOutputSchema[eventStatisticsResponse](),
	)
	h.addTool(mcp.NewTool("get_event_statistics", statisticsOptions...), h.handleGetEventStatistics)

	h.addTool(mcp.NewTool("count_conditions",
		mcp.WithDescription("Count several conditions against the same population in one call, for example a sweep of keywords: per condition the matching source records, hosts and scans, and the completed eligible denominator they are read against. Counts only; use get_event_statistics for the distributions of one condition."),
		mcp.WithArray("conditions", mcp.Required(), mcp.Description(fmt.Sprintf("1 to %d conditions, each as the condition of get_event_statistics; answered in the order given", maxCountedConditions)),
			mcp.Items(map[string]any{"type": "object", "properties": populationCountedConditionProperties, "additionalProperties": false}), mcp.MinItems(1), mcp.MaxItems(maxCountedConditions)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Apply saved case exclusion filters (default true)")),
		mcp.WithOutputSchema[conditionCountsResponse](),
	), h.handleCountConditions)

	findHostOptions := append([]mcp.ToolOption{}, selectorOptions...)
	findHostOptions = append(findHostOptions,
		mcp.WithDescription("Find affected hosts for an exact event characteristic or explicit filter without returning every matching event. Results are compact, paginated host summaries."),
		mcp.WithNumber("limit", mcp.Description("Host summaries per page (default 50, max 200)"), integerArgument(), mcp.Min(1), mcp.Max(maxFindHostsLimit)),
		mcp.WithNumber("offset", mcp.Description("Host pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		mcp.WithOutputSchema[findHostsResponse](),
	)
	h.addTool(mcp.NewTool("find_hosts", findHostOptions...), h.handleFindHosts)

	h.registerHostComparisonTool()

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
		mcp.WithDescription("List observed composite (hostname, scan_id) identities and their defensible Lens state. Receiving means the ingestion lifecycle is open and no completion marker has been observed; it does not prove the THOR process is running. kind is absent for the scan of a host; thunderstorm_collection is the findings of the files one host submitted to a Thunderstorm service (service_hostname), and thunderstorm_service the service's own records. Neither is a scan of a host or population eligible, and completion_not_observable says that the stream names no end of them."),
		mcp.WithString("hostname", mcp.Description("Optional exact hostname filter (case-insensitive)")),
		mcp.WithString("scan_id", mcp.Description("Optional exact scan ID filter; scan IDs are not globally unique")),
		mcp.WithArray("states", mcp.Description("Optional scan states to list"), mcp.WithStringEnumItems([]string{"receiving", "complete", "partial", "unknown"}), mcp.UniqueItems(true)),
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

// maxPopulationGroupPredicates is the number of fields one predicate group of
// a condition can name.
const maxPopulationGroupPredicates = 4

// populationPredicateGroupSchema is the input schema of a predicate group: an
// object of field to value, or to a list of values of which one must match.
// A group without a description is described where it is first published.
func populationPredicateGroupSchema(description string) map[string]any {
	schema := map[string]any{
		"type": "object",
		"additionalProperties": map[string]any{
			"type": []any{"string", "array"}, "maxLength": maxPopulationExactValueBytes,
			"items": map[string]any{"type": "string", "maxLength": maxPopulationExactValueBytes}, "maxItems": storage.MaxPopulationPredicateValues,
		},
		"maxProperties": maxPopulationGroupPredicates,
	}
	if description != "" {
		schema["description"] = description
	}
	return schema
}

// populationPredicateGroups are the predicate groups of a condition and of
// its exclude object, with the operator each applies.
var populationPredicateGroups = []struct{ name, operator, description string }{
	{"exact", storage.PopulationOperatorEquals, "Field equals the value, or one of a list of values, ignoring case. Fields: " + populationExactFieldsDescription},
	{"contains", storage.PopulationOperatorContains, "As exact, but the field contains the text"},
	{"starts_with", storage.PopulationOperatorStartsWith, "As exact, but the field starts with the text"},
	{"ends_with", storage.PopulationOperatorEndsWith, "As exact, but the field ends with the text"},
}

// populationConditionSchema returns the input schema of a condition and of
// its exclude object. Their keys are the only keys decodePopulationCondition
// accepts. tools/list publishes the schema once per tool that takes a
// condition, so prose is not repeated: the predicate groups of exclude are
// described by the exclude object, and without describe nothing is, for a tool
// whose argument points to the condition of another tool.
func populationConditionSchema(describe bool) (exclude, condition map[string]any) {
	described := func(schema map[string]any, description string) map[string]any {
		if describe {
			schema["description"] = description
		}
		return schema
	}
	exclude = map[string]any{"query": map[string]any{"type": "string"}}
	condition = map[string]any{
		"query":             described(map[string]any{"type": "string"}, "Case-insensitive text filter; a text match is not semantic equivalence"),
		"min_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
		"max_score":         map[string]any{"type": "number", "minimum": 0, "maximum": 100},
		"detection_bearing": map[string]any{"type": "boolean"},
	}
	for _, group := range populationPredicateGroups {
		description := ""
		if describe {
			description = group.description
		}
		condition[group.name] = populationPredicateGroupSchema(description)
		exclude[group.name] = populationPredicateGroupSchema("")
	}
	condition["exclude"] = described(map[string]any{"type": "object", "properties": exclude, "additionalProperties": false},
		"Leaves out the events that match its query or any of its predicates, written as those of the condition; for example the outliers of a pattern")
	return exclude, condition
}

// populationExcludeProperties is the input schema of condition.exclude, and
// populationConditionProperties that of the condition argument.
var populationExcludeProperties, populationConditionProperties = populationConditionSchema(true)

// populationCountedConditionProperties is the schema of one condition of
// count_conditions, whose argument says that each is written as the condition
// of get_event_statistics.
var _, populationCountedConditionProperties = populationConditionSchema(false)

// populationConditionDescription describes the condition argument.
const populationConditionDescription = "Explicit filter; mutually exclusive with event_id. Needs query or a predicate under exact, contains, starts_with or ends_with. Everything given must match; exclude leaves out the events that match any part of it."

func populationSelectorToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithString("event_id", mcp.Description("Pivot event. Mutually exclusive with condition. Defaults to exact object_type + the stored normalized entity used by population queries.")),
		mcp.WithArray("match_fields", mcp.Description("Optional exact pivot fields, named as in condition.exact"), mcp.WithStringItems(mcp.MinLength(1), mcp.MaxLength(270)), mcp.MinItems(1), mcp.MaxItems(4), mcp.UniqueItems(true)),
		mcp.WithObject("condition", mcp.Description(populationConditionDescription), mcp.Properties(populationConditionProperties), mcp.AdditionalProperties(false)),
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

	include, resultErr := parsePopulationInclude(request)
	if resultErr != nil {
		return resultErr, nil
	}
	fields, resultErr := parsePopulationDistributionFields(request)
	if resultErr != nil {
		return resultErr, nil
	}
	if len(fields) > 0 && !slices.Contains(include, populationIncludeDistributions) {
		include = append(include, populationIncludeDistributions)
	}
	sampleBy, samplesPerGroup, resultErr := parsePopulationSampleBy(request)
	if resultErr != nil {
		return resultErr, nil
	}
	timeBucket := mcp.ParseString(request, "time_bucket", "")
	if timeBucket != "" && !slices.Contains(include, populationIncludeTime) {
		include = append(include, populationIncludeTime)
	}

	analysis, resultErr := h.runPopulationAnalysis(ctx, selector, storage.PopulationLimits{
		HostSummaries: 1, DistributionValues: distributionLimit, RepresentativeSamples: sampleLimit,
	}, func(query *storage.PopulationQuery) {
		query.WithoutDistributions = !slices.Contains(include, populationIncludeDistributions)
		query.WithoutSamples = !slices.Contains(include, populationIncludeSamples)
		query.WithPresentFields = slices.Contains(include, populationIncludePresentFields)
		query.DistributionFields = fields
		query.SampleBy, query.SamplesPerGroup = sampleBy, samplesPerGroup
		query.WithTimeHistogram, query.TimeBucket = slices.Contains(include, populationIncludeTime), timeBucket
	})
	if resultErr != nil {
		return resultErr, nil
	}
	selector.response.Exact = analysis.Condition.ExactPredicates
	distributions, samples, outputBounds := boundPopulationEvidence(analysis.Distributions, analysis.RepresentativeSamples, "representative_samples[]")
	boundPopulationSampleGroups(analysis.SampleGroups, &outputBounds)
	warnings := populationOutputWarnings(analysis.Warnings, outputBounds)
	response := eventStatisticsResponse{
		DataVersion: analysis.DataVersion, Selector: selector.response, Condition: analysis.Condition,
		Include: include, PresentFields: analysis.PresentFields,
		SampleGroups: analysis.SampleGroups, TimeHistogram: analysis.TimeHistogram,
		CountBases: &analysis.CountBases, Matches: analysis.Matches, Unattributed: analysis.Unattributed,
		Cohorts: populationCohortResponses(analysis.Cohorts), Distributions: distributions,
		RepresentativeSamples: samples, ExclusionsApplied: selector.exclusionsSet, OutputBounds: &outputBounds,
		PopulationContext: h.populationContext(ctx), Warnings: warnings,
	}
	// Within a budget the lists get shorter, then the explanations go; the
	// counts, the cohorts that hold scans or matches, and the warnings stay.
	evidence := populationEvidenceBudget{present: response.PresentFields, groups: response.SampleGroups, histogram: response.TimeHistogram}
	fitResponseBudget(ctx, &response, func(_, maxBytes int) bool {
		var cut bool
		response.RepresentativeSamples, response.ResponseBudget, cut = evidence.shrink(response.Distributions, response.RepresentativeSamples, "representative_samples", maxBytes)
		if !cut {
			response.ResponseBudget, cut = evidence.withoutExplanations(&response.CountBases, &response.OutputBounds, &response.Selector, &response.Cohorts, maxBytes)
		}
		return cut
	})
	return populationToolResult(response), nil
}

// withoutExplanations is the last step of a population reply that is still
// over its budget: it leaves out the texts that explain the units and the
// comparison, which every reply repeats, the output bounds when no value was
// cut, and the cohorts that hold neither scans nor matches. The completed
// eligible cohort always stays, because it is the denominator. It reports
// false when it has run before.
func (budget *populationEvidenceBudget) withoutExplanations(countBases **storage.PopulationCountBases, bounds **populationOutputBounds, selector *populationSelectorResponse, cohorts *[]populationCohortResponse, maxBytes int) (*responseBudgetNote, bool) {
	if budget.withoutText {
		return budget.note, false
	}
	budget.withoutText = true
	*countBases = nil
	if bounds != nil && *bounds != nil && (*bounds).TruncatedValues == 0 {
		*bounds = nil
	}
	if selector != nil {
		selector.Comparison, selector.SemanticClaim, selector.Warning = "", "", ""
	}
	kept := make([]populationCohortResponse, 0, len(*cohorts))
	for _, cohort := range *cohorts {
		if cohort.AbsenceIsNegativeEvidence || cohort.TotalScans > 0 || cohort.Matches.SourceRecords > 0 {
			kept = append(kept, cohort)
		}
	}
	if budget.note == nil {
		budget.note = &responseBudgetNote{MaxBytes: maxBytes, Cut: []responseBudgetCut{}}
	}
	if len(kept) < len(*cohorts) {
		budget.note.Cut = append(budget.note.Cut, responseBudgetCut{Field: "cohorts", Unit: budgetUnitEntries, Returned: len(kept), Available: len(*cohorts)})
		*cohorts = kept
	}
	budget.note.Hint = "The explanations of units and comparison and the cohorts without scans or matches were left out to fit max_bytes; the counts are complete."
	if budget.started && (budget.listedValues > 0 || budget.listedSamples > 0 || budget.listedPresent > 0) {
		budget.note.Hint = "Lists were shortened, and the explanations of units and comparison and the cohorts without scans or matches left out, to fit max_bytes; the counts are complete."
	}
	return budget.note, true
}

// The parts of get_event_statistics that include selects.
const (
	populationIncludeCounts        = "counts"
	populationIncludeDistributions = "distributions"
	populationIncludeSamples       = "samples"
	populationIncludePresentFields = "present_fields"
	populationIncludeTime          = "time"
)

var populationIncludeParts = []string{populationIncludeCounts, populationIncludeDistributions, populationIncludeSamples, populationIncludePresentFields, populationIncludeTime}

// parsePopulationInclude returns the parts a call asked for besides the
// counts, in the order of populationIncludeParts: distributions and samples
// when include is absent, and none for include: ["counts"].
func parsePopulationInclude(request mcp.CallToolRequest) ([]string, *mcp.CallToolResult) {
	given, resultErr := parseStrictStringArray(request, "include")
	if resultErr != nil {
		return nil, resultErr
	}
	if given == nil {
		return []string{populationIncludeDistributions, populationIncludeSamples}, nil
	}
	include := []string{}
	for _, part := range populationIncludeParts {
		if part != populationIncludeCounts && slices.Contains(given, part) {
			include = append(include, part)
		}
	}
	return include, nil
}

// parsePopulationDistributionFields returns the normalized fields argument,
// each field once, or nil when the call gives none.
func parsePopulationDistributionFields(request mcp.CallToolRequest) ([]string, *mcp.CallToolResult) {
	given, resultErr := parseStrictStringArray(request, "fields")
	if resultErr != nil {
		return nil, resultErr
	}
	if len(given) > storage.MaxPopulationDistributionFields {
		return nil, toolError(fmt.Sprintf("fields accepts at most %d fields", storage.MaxPopulationDistributionFields))
	}
	var fields []string
	for _, raw := range given {
		field, err := storage.NormalizePopulationDistributionField(raw)
		if err != nil {
			return nil, toolError("Invalid distribution field", map[string]interface{}{"field": raw, "details": err.Error()})
		}
		if !slices.Contains(fields, field) {
			fields = append(fields, field)
		}
	}
	return fields, nil
}

// maxCountedConditions is the number of conditions count_conditions counts in
// one call. Each is one scan of the events of the case.
const maxCountedConditions = 12

// conditionCountsResponse is the reply of count_conditions.
type conditionCountsResponse struct {
	DataVersion uint64 `json:"data_version"`
	// Denominator is the completed eligible population every condition is
	// read against; only its scans and hosts make absence negative evidence.
	Denominator       conditionCountDenominator `json:"denominator"`
	Conditions        []conditionCount          `json:"conditions"`
	CountBasis        string                    `json:"count_basis"`
	ExclusionsApplied bool                      `json:"exclusions_applied"`
	PopulationContext populationContext         `json:"population_context"`
	Warnings          []string                  `json:"warnings"`
	ResponseBudget    *responseBudgetNote       `json:"response_budget,omitempty"`
}

type conditionCountDenominator struct {
	CompletedEligibleScans int64 `json:"completed_eligible_scans"`
	CompletedEligibleHosts int64 `json:"completed_eligible_hosts"`
}

// conditionCount is the count of one condition. Index is its position in the
// conditions argument, and Condition the object as it was given; a reply cut
// to its budget leaves the echo out.
type conditionCount struct {
	Index     int            `json:"index"`
	Condition map[string]any `json:"condition,omitempty"`
	// Matches counts the whole case, whatever the state of a scan.
	Matches storage.PopulationMatchCounts `json:"matches"`
	// CompletedEligible counts the scans and hosts of the denominator that
	// match: the prevalence figures.
	CompletedEligible conditionCountPrevalence `json:"completed_eligible"`
}

type conditionCountPrevalence struct {
	MatchingScans int64 `json:"matching_scans"`
	MatchingHosts int64 `json:"matching_hosts"`
}

func (h *Handler) handleCountConditions(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	raw, _ := mcp.ParseArgument(request, "conditions", nil).([]any)
	if len(raw) == 0 {
		return toolError("conditions is required", map[string]interface{}{"hint": "Give one to " + fmt.Sprint(maxCountedConditions) + " condition objects."}), nil
	}
	if len(raw) > maxCountedConditions {
		return toolError(fmt.Sprintf("conditions accepts at most %d conditions", maxCountedConditions)), nil
	}
	selectors := make([]*populationToolSelector, 0, len(raw))
	exclusionsSet := false
	for index, condition := range raw {
		selector, resultErr := populationSelectorFromCondition(fmt.Sprintf("conditions[%d]", index), condition)
		if resultErr != nil {
			return resultErr, nil
		}
		set, resultErr := h.applyPopulationExclusions(request, &selector.filter)
		if resultErr != nil {
			return resultErr, nil
		}
		exclusionsSet = set
		selectors = append(selectors, selector)
	}

	// One pass over the events counts every condition.
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	queries := make([]storage.PopulationConditionQuery, len(selectors))
	for index, selector := range selectors {
		queries[index] = storage.PopulationConditionQuery{
			Filter: selector.filter, ExactPredicates: selector.exact, Predicates: selector.predicates, ExcludeSearch: selector.excludeSearch,
		}
	}
	counted, err := h.query.CountPopulationConditionsWithLeaseContext(ctx, snapshot.lease, queries, snapshot.meta.Ingestion)
	if err != nil {
		return toolError("Failed to count conditions", map[string]interface{}{"details": err.Error()}), nil
	}
	response := conditionCountsResponse{
		DataVersion: counted.DataVersion, Conditions: make([]conditionCount, 0, len(selectors)), CountBasis: "source_records",
		ExclusionsApplied: exclusionsSet, PopulationContext: h.populationContext(ctx), Warnings: counted.Warnings,
	}
	for index, result := range counted.Counts {
		count := conditionCount{Index: index, Matches: result.Matches}
		count.Condition, _ = raw[index].(map[string]any)
		for _, cohort := range result.Cohorts {
			if cohort.AbsenceIsNegativeEvidence {
				response.Denominator = conditionCountDenominator{CompletedEligibleScans: cohort.TotalScans, CompletedEligibleHosts: cohort.TotalHosts}
				count.CompletedEligible = conditionCountPrevalence{MatchingScans: cohort.Matches.AffectedScans, MatchingHosts: cohort.Matches.AffectedHosts}
			}
		}
		response.Conditions = append(response.Conditions, count)
	}
	if response.Warnings == nil {
		response.Warnings = []string{}
	}

	// Within a budget the counts stay and the echo of each condition goes.
	echoed := true
	fitResponseBudget(ctx, &response, func(_, maxBytes int) bool {
		if !echoed {
			return false
		}
		echoed = false
		for index := range response.Conditions {
			response.Conditions[index].Condition = nil
		}
		response.ResponseBudget = &responseBudgetNote{
			MaxBytes: maxBytes,
			Cut:      []responseBudgetCut{{Field: "conditions[].condition", Unit: budgetUnitEntries, Returned: 0, Available: len(response.Conditions)}},
			Hint:     "The echo of each condition was left out; index is its position in the conditions argument.",
		}
		return true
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
	// present is the list of present fields of the reply, if it has one;
	// each step halves it too, down to minBudgetPresentFields.
	present       *storage.PopulationPresentFields
	listedPresent int
	// groups and histogram are the sample groups and the time histogram of
	// the reply, if it has them (shrinkParts).
	groups                       *storage.PopulationSampleGroups
	histogram                    *storage.PopulationTimeHistogram
	listedGroups, listedPerGroup int
	listedBuckets                int
	// note is the note of the last step, which stays when no step is left.
	note        *responseBudgetNote
	withoutText bool
}

// minBudgetPresentFields is the shortest list of present fields a budget
// leaves: the most widely carried ones.
const minBudgetPresentFields = 5

// shrink applies the next step to distributions, in place, and to samples. It
// returns the shorter samples, the note that names every list it has cut so
// far, and false when no step is left.
func (budget *populationEvidenceBudget) shrink(distributions []storage.PopulationDistribution, samples []storage.PopulationRepresentative, sampleField string, maxBytes int) ([]storage.PopulationRepresentative, *responseBudgetNote, bool) {
	if !budget.started {
		budget.started = true
		for _, distribution := range distributions {
			budget.listedValues = max(budget.listedValues, len(distribution.Values))
			budget.listedRare = max(budget.listedRare, len(distribution.RareValues))
		}
		budget.values, budget.samples = max(budget.listedValues, budget.listedRare), len(samples)
		budget.listedSamples = len(samples)
		if budget.present != nil {
			budget.listedPresent = len(budget.present.Fields)
		}
		if budget.groups != nil {
			budget.listedGroups, budget.listedPerGroup = len(budget.groups.Groups), budget.groups.SamplesPerGroup
		}
		if budget.histogram != nil {
			budget.listedBuckets = len(budget.histogram.Buckets)
		}
	}
	partsCut := budget.shrinkParts()
	switch {
	case budget.values > 1 || budget.samples > 0:
		budget.values, budget.samples = max(1, budget.values/2), halvedBudgetLimit(budget.samples)
	case partsCut:
	case !budget.withoutRare && budget.listedRare > 0:
		budget.withoutRare = true
	default:
		return samples, budget.note, false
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
		{"present_fields.fields", budget.presentListed(), budget.listedPresent},
		{"sample_groups.groups", budget.groupsListed(), budget.listedGroups},
		{"sample_groups.groups[].samples", budget.perGroupListed(), budget.listedPerGroup},
		{"time_histogram.buckets", budget.bucketsListed(), budget.listedBuckets},
	} {
		if list.returned < list.available {
			note.Cut = append(note.Cut, responseBudgetCut{Field: list.field, Unit: budgetUnitEntries, Returned: list.returned, Available: list.available})
		}
	}
	budget.note = note
	return samples, note, true
}

func (budget *populationEvidenceBudget) presentListed() int {
	if budget.present == nil {
		return 0
	}
	return len(budget.present.Fields)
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
	// The reply holds hosts and counts only, so the statements for the
	// distributions and the samples are not run.
	analysis, resultErr := h.runPopulationAnalysis(ctx, selector, storage.PopulationLimits{
		HostSummaries: limit, HostOffset: offset,
	}, func(query *storage.PopulationQuery) {
		query.WithoutDistributions, query.WithoutSamples = true, true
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
	response := findHostsResponse{
		DataVersion: analysis.DataVersion, Selector: selector.response, Condition: analysis.Condition,
		CountBases: &analysis.CountBases, Hosts: analysis.Hosts, Count: len(analysis.Hosts), Total: analysis.HostsTotal,
		Offset: offset, Limit: limit, HasMore: analysis.HostsHasMore, NextOffset: nextOffset,
		Unattributed: analysis.Unattributed, Cohorts: populationCohortResponses(analysis.Cohorts),
		ExclusionsApplied: selector.exclusionsSet, PopulationContext: h.populationContext(ctx), Warnings: analysis.Warnings,
	}
	// Within a budget the page ends early. When not even one host fits beside
	// the explanations that every reply repeats, those go first.
	var evidence populationEvidenceBudget
	listed := len(response.Hosts)
	fitResponseBudget(ctx, &response, func(size, maxBytes int) bool {
		kept := entriesWithinBudget(response.Hosts, size, maxBytes)
		if kept == 0 || kept == len(response.Hosts) {
			var cut bool
			response.ResponseBudget, cut = evidence.withoutExplanations(&response.CountBases, nil, &response.Selector, &response.Cohorts, maxBytes)
			return cut
		}
		next := offset + kept
		response.Hosts, response.Count, response.HasMore, response.NextOffset = response.Hosts[:kept], kept, true, &next
		if evidence.note == nil {
			evidence.note = &responseBudgetNote{MaxBytes: maxBytes, Cut: []responseBudgetCut{}}
		}
		note := *evidence.note
		note.Cut = append([]responseBudgetCut{{Field: "hosts", Unit: budgetUnitEntries, Returned: kept, Available: listed}}, evidence.note.Cut...)
		note.Hint = strings.TrimSpace("The page ends early; continue with next_offset. " + evidence.note.Hint)
		response.ResponseBudget = &note
		return true
	})
	return populationToolResult(response), nil
}

// entriesWithinBudget returns how many of the first entries of a list fit a
// reply that now takes size bytes and must take maxBytes: none when not even
// the first fits, and all of them when the reply is over its budget for
// another reason.
func entriesWithinBudget[T any](entries []T, size, maxBytes int) int {
	sizes, listed := make([]int, len(entries)), 0
	for index, entry := range entries {
		sizes[index] = len(toJSON(entry)) + 1
		listed += sizes[index]
	}
	room := maxBytes - (size - listed) - responseBudgetNoteBytes
	kept := 0
	for kept < len(entries) && sizes[kept] <= room {
		room -= sizes[kept]
		kept++
	}
	return kept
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
		CountBases:               &analysis.CountBases, ExclusionsApplied: exclusionsSet, OutputBounds: &outputBounds,
		PopulationContext: populationContextFromScanList(snapshot, scanList), Warnings: warnings,
	}
	var evidence populationEvidenceBudget
	fitResponseBudget(ctx, &response, func(_, maxBytes int) bool {
		listed := len(response.ImportantFindings)
		var cut bool
		response.ImportantFindings, response.ResponseBudget, cut = evidence.shrink(response.Distributions, response.ImportantFindings, "important_findings", maxBytes)
		response.ImportantFindingsMayMore = response.ImportantFindingsMayMore || len(response.ImportantFindings) < listed
		if !cut {
			response.ResponseBudget, cut = evidence.withoutExplanations(&response.CountBases, &response.OutputBounds, nil, &response.Cohorts, maxBytes)
		}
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
	return populationSelectorFromCondition("condition", rawCondition)
}

// populationSelectorFromCondition decodes a condition object. name is how an
// error names it: "condition", or "conditions[2]" for one of several.
func populationSelectorFromCondition(name string, rawCondition any) (*populationToolSelector, *mcp.CallToolResult) {
	condition, resultErr := decodePopulationCondition(name, rawCondition, populationConditionProperties)
	if resultErr != nil {
		return nil, resultErr
	}
	query := ""
	if condition.Query != nil {
		query = strings.TrimSpace(*condition.Query)
	}
	exact, predicates, resultErr := populationConditionPredicates(name, condition, false)
	if resultErr != nil {
		return nil, resultErr
	}
	if resultErr := condition.validate(name, query, len(exact)+len(predicates)); resultErr != nil {
		return nil, resultErr
	}
	selector := &populationToolSelector{
		filter:     storage.EventsFilter{IncludeUntimed: true, Search: query, MaxScore: condition.MaxScore, DetectionBearing: condition.DetectionBearing},
		exact:      exact,
		predicates: predicates,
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
	if condition.Exclude != nil {
		excluded, resultErr := decodePopulationCondition(name+".exclude", condition.Exclude, populationExcludeProperties)
		if resultErr != nil {
			return nil, resultErr
		}
		if excluded.Query != nil {
			selector.excludeSearch = strings.TrimSpace(*excluded.Query)
		}
		if len(selector.excludeSearch) > maxPopulationQueryBytes {
			return nil, toolError(fmt.Sprintf("%s.exclude.query must be %d characters or fewer", name, maxPopulationQueryBytes))
		}
		_, excludedPredicates, resultErr := populationConditionPredicates(name+".exclude", excluded, true)
		if resultErr != nil {
			return nil, resultErr
		}
		if selector.excludeSearch == "" && len(excludedPredicates) == 0 {
			return nil, toolError(name + ".exclude requires query or at least one predicate")
		}
		selector.predicates = append(selector.predicates, excludedPredicates...)
	}
	return selector, nil
}

// maxPopulationQueryBytes bounds the text search of a condition.
const maxPopulationQueryBytes = 512

// populationConditionArguments is the decoded condition argument, or its
// exclude object; a nil field was absent or null. The predicate values stay
// untyped, so a refusal can name the key whose value has the wrong form.
type populationConditionArguments struct {
	Query            *string        `json:"query"`
	Exact            map[string]any `json:"exact"`
	Contains         map[string]any `json:"contains"`
	StartsWith       map[string]any `json:"starts_with"`
	EndsWith         map[string]any `json:"ends_with"`
	Exclude          map[string]any `json:"exclude"`
	MinScore         *float64       `json:"min_score"`
	MaxScore         *float64       `json:"max_score"`
	DetectionBearing *bool          `json:"detection_bearing"`
}

// group returns the predicate group of that name.
func (condition populationConditionArguments) group(name string) map[string]any {
	switch name {
	case "exact":
		return condition.Exact
	case "contains":
		return condition.Contains
	case "starts_with":
		return condition.StartsWith
	default:
		return condition.EndsWith
	}
}

// decodePopulationCondition decodes a condition, or its exclude object, whose
// keys properties lists. It refuses any other key before decoding:
// encoding/json matches keys case-insensitively, so it would read "Query" as
// query, or let it replace query.
func decodePopulationCondition(name string, raw any, properties map[string]any) (populationConditionArguments, *mcp.CallToolResult) {
	var condition populationConditionArguments
	object, ok := raw.(map[string]any)
	if !ok {
		return condition, toolError(name + " must be a JSON object")
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		if _, ok := properties[key]; !ok {
			return condition, toolError(name+" contains an unsupported field", map[string]interface{}{"field": key})
		}
	}
	encoded, err := json.Marshal(object)
	if err == nil {
		err = json.Unmarshal(encoded, &condition)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return condition, toolError(fmt.Sprintf("%s.%s must be %s", name, typeErr.Field, jsonTypeName(typeErr.Type.Kind())))
	}
	if err != nil {
		return condition, toolError(name+" must be a JSON object", map[string]interface{}{"details": err.Error()})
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

// validate checks a condition's trimmed query, its number of predicates that
// must match, and its score bounds.
func (condition populationConditionArguments) validate(name, query string, predicates int) *mcp.CallToolResult {
	minScore, maxScore := condition.MinScore, condition.MaxScore
	switch {
	case len(query) > maxPopulationQueryBytes:
		return toolError(fmt.Sprintf("%s.query must be %d characters or fewer", name, maxPopulationQueryBytes))
	case query == "" && predicates == 0:
		return toolError(name+" requires query or at least one predicate", map[string]interface{}{
			"hint": "Give query or a predicate under exact, contains, starts_with or ends_with. Score bounds and exclude alone do not define a finding or characteristic.",
		})
	case minScore != nil && (*minScore < 0 || *minScore > 100):
		return toolError(name + ".min_score must be between 0 and 100")
	case maxScore != nil && (*maxScore < 0 || *maxScore > 100):
		return toolError(name + ".max_score must be between 0 and 100")
	case minScore != nil && maxScore != nil && *minScore > *maxScore:
		return toolError(fmt.Sprintf("%s.min_score must be less than or equal to %s.max_score", name, name))
	}
	return nil
}

// populationConditionPredicates normalizes the predicate groups of a
// condition (name "condition") or of its exclude object. A field of exact
// with one value that must match stays an exact predicate, as before the
// other groups existed; every other entry is a storage.PopulationPredicate.
func populationConditionPredicates(name string, arguments populationConditionArguments, exclude bool) ([]storage.PopulationExactPredicate, []storage.PopulationPredicate, *mcp.CallToolResult) {
	var exact []storage.PopulationExactPredicate
	var predicates []storage.PopulationPredicate
	for _, group := range populationPredicateGroups {
		values := arguments.group(group.name)
		path := name + "." + group.name
		if len(values) > maxPopulationGroupPredicates {
			return nil, nil, toolError(fmt.Sprintf("%s accepts at most %d predicates", path, maxPopulationGroupPredicates))
		}
		single := values
		if group.name != "exact" || exclude {
			single = nil
		} else {
			single = make(map[string]any, len(values))
			for key, value := range values {
				if _, list := value.([]any); !list {
					single[key] = value
				}
			}
			var resultErr *mcp.CallToolResult
			if exact, resultErr = populationConditionExact(path, single); resultErr != nil {
				return nil, nil, resultErr
			}
		}
		// The first key of each field; two keys can name one field ("title"
		// and "Title").
		keyOfField := make(map[string]string, len(values))
		if single != nil {
			for _, predicate := range exact {
				keyOfField[predicate.Field] = predicate.Field
			}
		}
		for _, key := range slices.Sorted(maps.Keys(values)) {
			if _, handled := single[key]; handled {
				continue
			}
			candidates, resultErr := populationPredicateValues(path, key, values[key])
			if resultErr != nil {
				return nil, nil, resultErr
			}
			field, fieldErr := storage.NormalizePopulationExactField(key)
			if fieldErr != nil {
				return nil, nil, toolError(path+" contains an unsupported field", map[string]interface{}{"field": key, "details": fieldErr.Error()})
			}
			if earlier, named := keyOfField[field]; named {
				return nil, nil, toolError(path+" gives one field two values", map[string]interface{}{
					"field": field, "keys": []string{earlier, key},
					"hint": "Give each field one key; list alternative values in an array.",
				})
			}
			keyOfField[field] = key
			predicates = append(predicates, storage.PopulationPredicate{Field: field, Operator: group.operator, Values: candidates, Exclude: exclude})
		}
	}
	return exact, predicates, nil
}

// populationPredicateValues reads the value of one predicate: a non-blank
// string, or a list of them.
func populationPredicateValues(path, key string, raw any) ([]string, *mcp.CallToolResult) {
	items, list := raw.([]any)
	if !list {
		items = []any{raw}
	}
	if len(items) == 0 || len(items) > storage.MaxPopulationPredicateValues {
		return nil, toolError(fmt.Sprintf("%s lists must hold 1 to %d values", path, storage.MaxPopulationPredicateValues), map[string]interface{}{"field": key})
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return nil, toolError(path+" values must be non-empty strings or lists of them", map[string]interface{}{"field": key})
		}
		if len(value) > maxPopulationExactValueBytes {
			return nil, toolError(path+" value is too long", map[string]interface{}{"field": key, "max_bytes": maxPopulationExactValueBytes})
		}
		values = append(values, value)
	}
	return values, nil
}

// populationConditionExact normalizes the exact predicates of a condition.
// It reads the keys in order, so a refusal does not depend on map order.
// Two keys can name one field ("title" and "Title"): the second is dropped
// when it gives the same value and refused when it gives another, because
// the predicates must all match and two values for one field match nothing.
func populationConditionExact(path string, values map[string]any) ([]storage.PopulationExactPredicate, *mcp.CallToolResult) {
	var exact []storage.PopulationExactPredicate
	// The first key of each field, with its value lower-cased as storage
	// compares predicate values.
	type namedValue struct{ key, lowerValue string }
	byField := make(map[string]namedValue, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value, ok := values[key].(string)
		value = strings.TrimSpace(value)
		if !ok || value == "" {
			return nil, toolError(path+" values must be non-empty strings or lists of them", map[string]interface{}{"field": key})
		}
		if len(value) > maxPopulationExactValueBytes {
			return nil, toolError(path+" value is too long", map[string]interface{}{"field": key, "max_bytes": maxPopulationExactValueBytes})
		}
		field, fieldErr := storage.NormalizePopulationExactField(key)
		if fieldErr != nil {
			return nil, toolError(path+" contains an unsupported field", map[string]interface{}{"field": key, "details": fieldErr.Error()})
		}
		if earlier, named := byField[field]; named {
			if earlier.lowerValue != strings.ToLower(value) {
				return nil, toolError(path+" gives one field two values", map[string]interface{}{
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

// runPopulationAnalysis analyzes the selector's condition. Each adjust changes
// the storage query before it runs, to leave parts out or ask for more.
func (h *Handler) runPopulationAnalysis(ctx context.Context, selector *populationToolSelector, limits storage.PopulationLimits, adjust ...func(*storage.PopulationQuery)) (*storage.PopulationAnalysis, *mcp.CallToolResult) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return nil, toolError("case metadata is unavailable")
	}
	query := selector.query(snapshot, limits)
	for _, change := range adjust {
		change(&query)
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
		Hostname: scan.Hostname, ScanID: scan.ScanID, Kind: scan.Kind, ServiceHostname: scan.ServiceHostname,
		Tracked: scan.Tracked, State: scan.ScanState,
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
	if scan.CompletionEvidence == storage.ScanCompletionNotObservable {
		// A Thunderstorm stream names no end of a collection.
		if scan.ScanState == string(storage.ScanStateReceiving) {
			return "ingestion_open_completion_not_observable"
		}
		return "sealed_completion_not_observable"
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
