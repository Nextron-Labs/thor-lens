package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	defaultPopulationHostLimit         = 50
	maxPopulationHostLimit             = 500
	defaultPopulationDistributionLimit = 10
	maxPopulationDistributionLimit     = 50
	defaultPopulationSampleLimit       = 10
	maxPopulationSampleLimit           = 50
)

// PopulationCountBases makes the units behind every population result
// explicit. A source record can produce multiple timeline rows, so callers
// must not use TimelineRows as a prevalence numerator unless that is the
// question they actually intend to answer.
type PopulationCountBases struct {
	TimelineRows  string `json:"timeline_rows"`
	SourceRecords string `json:"source_records"`
	Hosts         string `json:"hosts"`
	Scans         string `json:"scans"`
}

// PopulationLimits bounds result sets whose cardinality can grow with a case.
// Values <= 0 select the defaults; values above the documented maxima are
// clamped and the applied values are returned in PopulationAnalysis.Limits.
type PopulationLimits struct {
	HostSummaries         int `json:"host_summaries"`
	HostOffset            int `json:"host_offset"`
	DistributionValues    int `json:"distribution_values"`
	RepresentativeSamples int `json:"representative_samples"`
}

// PopulationQuery describes one evidence condition and the population against
// which it should be measured. Meta must be the metadata snapshot pinned to
// the same query generation as the events view.
type PopulationQuery struct {
	Filter             EventsFilter
	ExactPredicates    []PopulationExactPredicate
	Meta               *timeline.IngestionMeta
	Limits             PopulationLimits
	ExpectedGeneration uint64
}

// PopulationExactPredicate adds an exact, case-insensitive characteristic to
// a population condition. Field is either one of PopulationExactFields or an
// object.<key>[.<key>...] path (see NormalizePopulationExactField). The
// latter is deliberately limited to simple object keys so callers cannot
// inject JSONPath expressions or SQL fragments.
type PopulationExactPredicate struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// PopulationScanCondition is the exact effective composite-identity predicate
// used by an EventsFilter. It intentionally reports identities rather than
// pretending scan IDs are globally unique.
type PopulationScanCondition struct {
	Active         bool           `json:"active"`
	Exclude        bool           `json:"exclude"`
	IncludeUnknown bool           `json:"include_unknown"`
	Included       []ScanIdentity `json:"included,omitempty"`
	Known          []ScanIdentity `json:"known,omitempty"`
}

// PopulationCondition is a normalized, pagination-independent description of
// the exact event predicate used for the analysis.
type PopulationCondition struct {
	From                  string                     `json:"from,omitempty"`
	To                    string                     `json:"to,omitempty"`
	MinDate               string                     `json:"min_date,omitempty"`
	MaxDate               string                     `json:"max_date,omitempty"`
	IncludeUntimed        bool                       `json:"include_untimed"`
	IncludeUntimedInRange bool                       `json:"include_untimed_in_range"`
	PartitionMonth        string                     `json:"partition_month,omitempty"`
	ObjectTypes           []string                   `json:"object_types,omitempty"`
	ObjectTypeMode        string                     `json:"object_type_mode,omitempty"`
	TimeKinds             []string                   `json:"time_kinds,omitempty"`
	TimeKindMode          string                     `json:"time_kind_mode,omitempty"`
	TimeBases             []string                   `json:"time_bases,omitempty"`
	TimeBasisMode         string                     `json:"time_basis_mode,omitempty"`
	RecordKinds           []string                   `json:"record_kinds,omitempty"`
	RecordKindMode        string                     `json:"record_kind_mode,omitempty"`
	Search                string                     `json:"search,omitempty"`
	EventIDs              []string                   `json:"event_ids,omitempty"`
	MinScore              float64                    `json:"min_score,omitempty"`
	MaxScore              *float64                   `json:"max_score,omitempty"`
	DetectionBearing      *bool                      `json:"detection_bearing,omitempty"`
	ExclusionPatterns     []string                   `json:"exclusion_patterns,omitempty"`
	Hostnames             []string                   `json:"hostnames,omitempty"`
	Scan                  *PopulationScanCondition   `json:"scan,omitempty"`
	ExactPredicates       []PopulationExactPredicate `json:"exact_predicates,omitempty"`
}

// PopulationMatchCounts reports each numerator in its own unit.
type PopulationMatchCounts struct {
	TimelineRows                  int64   `json:"timeline_rows"`
	SourceRecords                 int64   `json:"source_records"`
	DetectionBearingSourceRecords int64   `json:"detection_bearing_source_records"`
	AffectedHosts                 int64   `json:"affected_hosts"`
	AffectedScans                 int64   `json:"affected_scans"`
	MaxScore                      float64 `json:"max_score"`
}

// PopulationUnattributedCounts keeps incomplete identities visible without
// counting them as hosts or scans.
type PopulationUnattributedCounts struct {
	TimelineRowsWithoutHostname      int64 `json:"timeline_rows_without_hostname"`
	SourceRecordsWithoutHostname     int64 `json:"source_records_without_hostname"`
	TimelineRowsWithoutScanIdentity  int64 `json:"timeline_rows_without_scan_identity"`
	SourceRecordsWithoutScanIdentity int64 `json:"source_records_without_scan_identity"`
}

// PopulationCohort separates a reliable prevalence denominator from cohorts
// in which matches are positive evidence but non-matches are not negative
// evidence.
type PopulationCohort struct {
	Key                       string                `json:"key"`
	ScanState                 string                `json:"scan_state"`
	PopulationEligible        bool                  `json:"population_eligible"`
	AbsenceIsNegativeEvidence bool                  `json:"absence_is_negative_evidence"`
	TotalScans                int64                 `json:"total_scans"`
	TotalHosts                int64                 `json:"total_hosts"`
	Matches                   PopulationMatchCounts `json:"matches"`
}

// PopulationHostSummary is a compact host pivot over matching evidence.
type PopulationHostSummary struct {
	Hostname                      string           `json:"hostname"`
	TimelineRows                  int64            `json:"timeline_rows"`
	SourceRecords                 int64            `json:"source_records"`
	DetectionBearingSourceRecords int64            `json:"detection_bearing_source_records"`
	MatchedScans                  int64            `json:"matched_scans"`
	PopulationEligibleScans       int64            `json:"population_eligible_scans"`
	ScanStates                    map[string]int64 `json:"scan_states"`
	MaxScore                      float64          `json:"max_score"`
}

// PopulationDistributionValue is always source-record based. AffectedHosts
// uses normalized non-empty hostname values.
type PopulationDistributionValue struct {
	Value                         string  `json:"value"`
	ObjectType                    string  `json:"object_type,omitempty"`
	SourceRecords                 int64   `json:"source_records"`
	AffectedHosts                 int64   `json:"affected_hosts"`
	DetectionBearingSourceRecords int64   `json:"detection_bearing_source_records"`
	MaxScore                      float64 `json:"max_score"`
}

// PopulationDistribution returns bounded dominant and rare values for one
// dimension. Both lists use the declared CountBasis.
type PopulationDistribution struct {
	Dimension  string                        `json:"dimension"`
	CountBasis string                        `json:"count_basis"`
	Values     []PopulationDistributionValue `json:"dominant_values"`
	RareValues []PopulationDistributionValue `json:"rare_values,omitempty"`
}

// PopulationRepresentative is one bounded sample per distinct source record.
// TimelineRowsForSource explains how many normalized rows the record expanded
// into under the supplied condition.
type PopulationRepresentative struct {
	EventID               string  `json:"event_id"`
	ObjectID              string  `json:"object_id"`
	Hostname              string  `json:"hostname,omitempty"`
	ScanID                string  `json:"scan_id,omitempty"`
	ScanState             string  `json:"scan_state"`
	ObjectType            string  `json:"object_type"`
	Module                string  `json:"module,omitempty"`
	Title                 string  `json:"title"`
	Entity                string  `json:"entity,omitempty"`
	Score                 float64 `json:"score"`
	DetectionBearing      bool    `json:"detection_bearing"`
	SourceFile            string  `json:"source_file,omitempty"`
	SourceLine            int64   `json:"source_line,omitempty"`
	TimelineRowsForSource int64   `json:"timeline_rows_for_source"`
}

// PopulationScanSummary is a metadata-backed scan list primitive. A scan is
// identified by the normalized (hostname, scan_id) pair.
type PopulationScanSummary struct {
	Hostname                      string     `json:"hostname"`
	ScanID                        string     `json:"scan_id"`
	Tracked                       bool       `json:"tracked"`
	ScanState                     string     `json:"scan_state"`
	CompletionEvidence            string     `json:"completion_evidence"`
	Coverage                      string     `json:"coverage,omitempty"`
	PopulationEligible            bool       `json:"population_eligible"`
	ReceivedRecords               int64      `json:"received_records"`
	QueryableTimelineRows         int64      `json:"queryable_timeline_rows"`
	QueryableSourceRecords        int64      `json:"queryable_source_records"`
	DetectionBearingSourceRecords int64      `json:"detection_bearing_source_records"`
	MaxScore                      float64    `json:"max_score"`
	FirstReceivedAt               *time.Time `json:"first_received_at,omitempty"`
	LastReceivedAt                *time.Time `json:"last_received_at,omitempty"`
	FinishObservedAt              *time.Time `json:"finish_observed_at,omitempty"`
}

// PopulationScanList unions receiver metadata with composite scan identities
// found only in queryable evidence. Event-only scans remain unknown and
// ineligible rather than being silently treated as complete.
type PopulationScanList struct {
	DataVersion  uint64                       `json:"data_version"`
	CountBases   PopulationCountBases         `json:"count_bases"`
	Scans        []PopulationScanSummary      `json:"scans"`
	Unattributed PopulationUnattributedCounts `json:"unattributed"`
	Warnings     []string                     `json:"warnings"`
}

// PopulationScope describes the metadata-backed denominator after host and
// scan-state scoping.
type PopulationScope struct {
	TrackedScans        int64  `json:"tracked_scans"`
	TrackedHosts        int64  `json:"tracked_hosts"`
	HostRestricted      bool   `json:"host_restricted"`
	ScanStateRestricted bool   `json:"scan_state_restricted"`
	Denominator         string `json:"denominator"`
}

// PopulationAnalysis is the complete server-side answer for one condition.
type PopulationAnalysis struct {
	DataVersion           uint64                       `json:"data_version"`
	Condition             PopulationCondition          `json:"condition"`
	CountBases            PopulationCountBases         `json:"count_bases"`
	Limits                PopulationLimits             `json:"limits"`
	Scope                 PopulationScope              `json:"scope"`
	Matches               PopulationMatchCounts        `json:"matches"`
	Unattributed          PopulationUnattributedCounts `json:"unattributed"`
	Cohorts               []PopulationCohort           `json:"cohorts"`
	Hosts                 []PopulationHostSummary      `json:"hosts"`
	HostsTotal            int64                        `json:"hosts_total"`
	HostsOffset           int                          `json:"hosts_offset"`
	HostsHasMore          bool                         `json:"hosts_has_more"`
	HostsTruncated        bool                         `json:"hosts_truncated"`
	Distributions         []PopulationDistribution     `json:"distributions"`
	RepresentativeSamples []PopulationRepresentative   `json:"representative_samples"`
	Warnings              []string                     `json:"warnings"`
}

// ErrPopulationLeaseRequired indicates that a request-pinned method received
// no lease or a lease owned by a different DuckDB engine.
var ErrPopulationLeaseRequired = errors.New("population analysis requires an active query generation lease")

// AnalyzePopulationContext pins all SQL statements and metadata-derived
// denominators to one query generation.
func (e *DuckDBEngine) AnalyzePopulationContext(ctx context.Context, query PopulationQuery) (*PopulationAnalysis, error) {
	lease, err := e.AcquireQueryGeneration(query.ExpectedGeneration)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	return e.AnalyzePopulationWithLeaseContext(ctx, lease, query)
}

// AnalyzePopulationWithLeaseContext is for API/MCP handlers that already pin
// the whole request. The lease must belong to this engine and remain active for
// the duration of the call.
func (e *DuckDBEngine) AnalyzePopulationWithLeaseContext(ctx context.Context, lease *QueryGenerationLease, query PopulationQuery) (*PopulationAnalysis, error) {
	if lease == nil || lease.gate != &e.gate {
		return nil, ErrPopulationLeaseRequired
	}
	if query.ExpectedGeneration != 0 && query.ExpectedGeneration != lease.Generation() {
		return nil, fmt.Errorf("%w: requested %d, leased %d", ErrQueryGenerationChanged, query.ExpectedGeneration, lease.Generation())
	}

	limits := normalizePopulationLimits(query.Limits)
	result := &PopulationAnalysis{
		DataVersion: lease.Generation(),
		Condition:   normalizedPopulationCondition(query.Filter),
		CountBases:  populationCountBases(),
		Limits:      limits,
		Scope: PopulationScope{
			HostRestricted:      query.Filter.Hostname != "" || len(query.Filter.Hostnames) > 0,
			ScanStateRestricted: query.Filter.Scan != nil && query.Filter.Scan.Active,
			Denominator:         "completed, population-eligible scans in the effective host/scan scope",
		},
		Warnings: []string{
			"Receiving and partial scans are observed-so-far populations. Absence of a match in those scans is not negative evidence.",
			"Timeline-row and source-record counts are different units and must not be used interchangeably.",
		},
	}
	if liveProjectionHasMaterializationGap(query.Meta) {
		result.Warnings = append(result.Warnings,
			"The live receiver has committed more source records than are currently queryable. Completed scans are temporarily population-ineligible until materialization catches up; non-matches are not negative evidence.")
	}
	normalizedPredicates, err := normalizePopulationExactPredicates(query.ExactPredicates)
	if err != nil {
		return nil, err
	}
	result.Condition.ExactPredicates = normalizedPredicates

	// Three statements, each scanning the events view once, answer the whole
	// analysis: the per-scan groups, which also yield the totals and the host
	// summaries, the distributions, and the samples. One host's scan groups
	// come from the cached scan evidence instead.
	cte, args, argNum := populationFilteredCTE(query.Filter, normalizedPredicates)
	matchedScans, err := e.populationAnalysisScanMatches(ctx, lease, query.Filter, normalizedPredicates, cte, args)
	if err != nil {
		return nil, err
	}
	result.Matches, result.Unattributed = populationTotalsFromScanMatches(matchedScans)

	scans := ListPopulationScans(query.Meta)
	scans = filterPopulationScans(scans, query.Filter)
	result.Scope.TrackedScans = int64(len(scans))
	trackedHosts := make(map[string]struct{})
	for _, scan := range scans {
		trackedHosts[strings.ToLower(strings.TrimSpace(scan.Hostname))] = struct{}{}
	}
	result.Scope.TrackedHosts = int64(len(trackedHosts))
	if len(scans) == 0 {
		result.Warnings = append(result.Warnings, "No reliable scan population metadata is available in this scope; matching evidence remains queryable, but prevalence has no completed eligible denominator.")
	}

	result.Cohorts = buildPopulationCohorts(scans, matchedScans)

	hosts, hasMore := populationHostsFromScanMatches(matchedScans, limits.HostSummaries, limits.HostOffset, scans)
	result.Hosts = hosts
	result.HostsTotal = result.Matches.AffectedHosts
	result.HostsOffset = limits.HostOffset
	result.HostsHasMore = hasMore
	result.HostsTruncated = limits.HostOffset > 0 || hasMore

	distributions, err := e.loadPopulationDistributions(ctx, cte, args, argNum, limits.DistributionValues)
	if err != nil {
		return nil, err
	}
	result.Distributions = distributions

	samples, err := e.loadPopulationSamples(ctx, cte, args, argNum, limits.RepresentativeSamples, NewScanStateResolver(query.Meta))
	if err != nil {
		return nil, err
	}
	result.RepresentativeSamples = samples
	return result, nil
}

func populationCountBases() PopulationCountBases {
	return PopulationCountBases{
		TimelineRows:  "normalized timeline rows matching the condition; one source record may contribute multiple timestamp rows",
		SourceRecords: "distinct imported source records, keyed by source provenance plus host, scan and raw-record identity when available; legacy rows without provenance use a host+scan+object+raw-record fallback",
		Hosts:         "distinct non-empty hostnames after trim and case normalization",
		Scans:         "distinct composite (normalized hostname, scan_id) identities; scan_id alone is never treated as unique",
	}
}

// ListPopulationScansContext returns metadata-backed and event-only scans from
// one pinned generation.
func (e *DuckDBEngine) ListPopulationScansContext(ctx context.Context, meta *timeline.IngestionMeta, expectedGeneration uint64) (*PopulationScanList, error) {
	lease, err := e.AcquireQueryGeneration(expectedGeneration)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	return e.ListPopulationScansWithLeaseContext(ctx, lease, meta)
}

// ListPopulationScansWithLeaseContext is the request-pinned form used by API
// and MCP handlers. The lease must belong to this DuckDB engine.
func (e *DuckDBEngine) ListPopulationScansWithLeaseContext(ctx context.Context, lease *QueryGenerationLease, meta *timeline.IngestionMeta) (*PopulationScanList, error) {
	if lease == nil || lease.gate != &e.gate {
		return nil, ErrPopulationLeaseRequired
	}
	result := &PopulationScanList{
		DataVersion: lease.Generation(), CountBases: populationCountBases(),
		Warnings: []string{"Event-only scan identities have unknown lifecycle and are excluded from prevalence denominators until reliable scan metadata is available."},
	}
	if liveProjectionHasMaterializationGap(meta) {
		result.Warnings = append(result.Warnings,
			"The live receiver has committed more source records than are currently queryable. Completed scans are temporarily population-ineligible until materialization catches up.")
	}
	evidence, err := e.populationScanEvidence(ctx, lease)
	if err != nil {
		return nil, err
	}
	result.Unattributed = evidence.unattributed
	result.Scans = ListPopulationScans(meta)
	byIdentity := make(map[string]int, len(result.Scans))
	for index, scan := range result.Scans {
		byIdentity[scanIdentityKey(scan.Hostname, scan.ScanID)] = index
	}
	for _, match := range evidence.matches {
		if match.hostnameKey == "" || match.scanID == "" {
			continue
		}
		key := scanIdentityKey(match.hostnameKey, match.scanID)
		if index, ok := byIdentity[key]; ok {
			result.Scans[index].QueryableTimelineRows = match.counts.TimelineRows
			result.Scans[index].QueryableSourceRecords = match.counts.SourceRecords
			result.Scans[index].DetectionBearingSourceRecords = match.counts.DetectionBearingSourceRecords
			result.Scans[index].MaxScore = match.counts.MaxScore
			continue
		}
		byIdentity[key] = len(result.Scans)
		result.Scans = append(result.Scans, PopulationScanSummary{
			Hostname: match.hostname, ScanID: match.scanID, ScanState: string(ScanStateUnknown),
			CompletionEvidence: "", PopulationEligible: false,
			QueryableTimelineRows: match.counts.TimelineRows, QueryableSourceRecords: match.counts.SourceRecords,
			DetectionBearingSourceRecords: match.counts.DetectionBearingSourceRecords, MaxScore: match.counts.MaxScore,
		})
	}
	sort.Slice(result.Scans, func(i, j int) bool {
		left, right := strings.ToLower(strings.TrimSpace(result.Scans[i].Hostname)), strings.ToLower(strings.TrimSpace(result.Scans[j].Hostname))
		if left != right {
			return left < right
		}
		return result.Scans[i].ScanID < result.Scans[j].ScanID
	})
	return result, nil
}

// populationScanEvidence is the part of a scan list that comes from the events
// view: the rows without a host or scan identity and the per-scan aggregates.
// Both cover the whole case, without a caller's filter or exclusions, so they
// depend on nothing but the evidence of one query generation.
type populationScanEvidence struct {
	unattributed PopulationUnattributedCounts
	matches      []populationScanMatch
}

// populationScanEvidenceCache keeps the scan evidence of one query generation.
// Its two aggregates scan the whole events view, together about a second on
// two million rows, and population_context adds a scan list to most MCP
// aggregate tools.
// A static case never changes and every live publication advances the
// generation, so an entry is valid while its generation is current. Callers
// share an entry: treat it as read-only.
type populationScanEvidenceCache struct {
	mu         sync.Mutex
	generation uint64
	evidence   *populationScanEvidence
}

func (c *populationScanEvidenceCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation, c.evidence = 0, nil
}

// populationScanEvidence returns the scan evidence of the lease's generation,
// querying it at most once per generation: concurrent callers wait for one
// query instead of each scanning the events view, and a failed query is not
// kept. A publication's lease reads the view itself, because its callback may
// already have changed the evidence.
func (e *DuckDBEngine) populationScanEvidence(ctx context.Context, lease *QueryGenerationLease) (*populationScanEvidence, error) {
	if lease.publication {
		return e.loadPopulationScanEvidence(ctx)
	}
	cache := &e.scanEvidence
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.evidence != nil && cache.generation == lease.Generation() {
		return cache.evidence, nil
	}
	evidence, err := e.loadPopulationScanEvidence(ctx)
	if err != nil {
		return nil, err
	}
	cache.generation, cache.evidence = lease.Generation(), evidence
	return evidence, nil
}

func (e *DuckDBEngine) loadPopulationScanEvidence(ctx context.Context) (*populationScanEvidence, error) {
	cte, args, _ := populationFilteredCTE(EventsFilter{IncludeUntimed: true}, nil)
	evidence := &populationScanEvidence{}
	var totals PopulationMatchCounts
	if err := e.loadPopulationTotals(ctx, cte, args, &totals, &evidence.unattributed); err != nil {
		return nil, err
	}
	matches, err := e.loadPopulationScanMatches(ctx, cte, args)
	if err != nil {
		return nil, err
	}
	evidence.matches = matches
	return evidence, nil
}

func normalizePopulationLimits(limits PopulationLimits) PopulationLimits {
	limits.HostSummaries = boundedPopulationLimit(limits.HostSummaries, defaultPopulationHostLimit, maxPopulationHostLimit)
	if limits.HostOffset < 0 {
		limits.HostOffset = 0
	}
	limits.DistributionValues = boundedPopulationLimit(limits.DistributionValues, defaultPopulationDistributionLimit, maxPopulationDistributionLimit)
	limits.RepresentativeSamples = boundedPopulationLimit(limits.RepresentativeSamples, defaultPopulationSampleLimit, maxPopulationSampleLimit)
	return limits
}

func boundedPopulationLimit(value, fallback, maximum int) int {
	if value <= 0 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}

func normalizedPopulationCondition(filter EventsFilter) PopulationCondition {
	condition := PopulationCondition{
		From: filter.From, To: filter.To, MinDate: filter.MinDate, MaxDate: filter.MaxDate,
		IncludeUntimed: filter.IncludeUntimed, IncludeUntimedInRange: filter.IncludeUntimedInRange,
		PartitionMonth: filter.PartitionMonth,
		ObjectTypeMode: normalizedPopulationMode(filter.ObjectTypeMode),
		TimeKindMode:   normalizedPopulationMode(filter.TimeKindMode),
		TimeBasisMode:  normalizedPopulationMode(filter.TimeBasisMode),
		RecordKindMode: normalizedPopulationMode(filter.RecordKindMode),
		Search:         filter.Search, MinScore: filter.MinScore,
		MaxScore: cloneFloatPointer(filter.MaxScore), DetectionBearing: cloneBoolPointer(filter.DetectionBearing),
	}
	if filter.ObjectType != "" {
		condition.ObjectTypes = []string{strings.ToLower(strings.TrimSpace(filter.ObjectType))}
		condition.ObjectTypeMode = "include"
	} else {
		condition.ObjectTypes = normalizedLowerStrings(filter.ObjectTypes)
	}
	condition.TimeKinds = normalizedPopulationAliasStrings(filter.TimeKinds)
	condition.TimeBases = normalizedPopulationAliasStrings(filter.TimeBases)
	condition.RecordKinds = normalizedPopulationAliasStrings(filter.RecordKinds)
	condition.EventIDs = append([]string(nil), filter.EventIDs...)
	condition.ExclusionPatterns = append([]string(nil), filter.ExclusionPatterns...)
	if filter.Hostname != "" {
		condition.Hostnames = []string{storedHostnameFilterValue(filter.Hostname)}
	} else {
		condition.Hostnames = normalizedPopulationAliasStrings(filter.Hostnames)
	}
	if filter.Scan != nil {
		condition.Scan = &PopulationScanCondition{
			Active: filter.Scan.Active, Exclude: filter.Scan.Exclude, IncludeUnknown: filter.Scan.IncludeUnknown,
			Included: sortedScanIdentities(filter.Scan.Included), Known: sortedScanIdentities(filter.Scan.Known),
		}
	}
	return condition
}

func cloneFloatPointer(value *float64) *float64 {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneBoolPointer(value *bool) *bool {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func normalizedLowerStrings(values []string) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = strings.ToLower(strings.TrimSpace(value))
	}
	return result
}

func normalizedPopulationMode(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "exclude") {
		return "exclude"
	}
	return "include"
}

func normalizedPopulationAliasStrings(values []string) []string {
	result := append([]string(nil), values...)
	for index, value := range result {
		if value == "(empty)" || value == "(unknown)" {
			result[index] = ""
		}
	}
	return result
}

func sortedScanIdentities(values []ScanIdentity) []ScanIdentity {
	result := append([]ScanIdentity(nil), values...)
	for index := range result {
		result[index].Hostname = strings.ToLower(strings.TrimSpace(result[index].Hostname))
		result[index].ScanID = strings.TrimSpace(result[index].ScanID)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Hostname != result[j].Hostname {
			return result[i].Hostname < result[j].Hostname
		}
		return result[i].ScanID < result[j].ScanID
	})
	return result
}

const populationSourceRecordKeyExpression = `(CASE
	WHEN TRIM(COALESCE(source_file, '')) <> '' AND COALESCE(source_line, 0) > 0 THEN
		CONCAT(
			'p:', LENGTH(source_file), ':', source_file, ':', CAST(source_line AS VARCHAR),
			':', LENGTH(COALESCE(hostname, '')), ':', COALESCE(hostname, ''),
			':', LENGTH(COALESCE(scan_id, '')), ':', COALESCE(scan_id, ''),
			':', MD5(COALESCE(raw_record, ''))
		)
	ELSE CONCAT(
		'l:', LENGTH(COALESCE(hostname, '')), ':', COALESCE(hostname, ''),
		':', LENGTH(COALESCE(scan_id, '')), ':', COALESCE(scan_id, ''),
		':', LENGTH(COALESCE(object_id, '')), ':', COALESCE(object_id, ''),
		':', MD5(COALESCE(raw_record, ''))
	)
END)`

func populationFilteredCTE(filter EventsFilter, exactPredicates []PopulationExactPredicate) (string, []interface{}, int) {
	query := `SELECT events.*,
		LOWER(TRIM(COALESCE(hostname, ''))) AS population_hostname_key,
		TRIM(COALESCE(scan_id, '')) AS population_scan_key,
		` + populationSourceRecordKeyExpression + ` AS population_source_record_key,
		` + detectionBearingPredicate + ` AS population_detection_bearing
		FROM events WHERE 1=1`
	args := []interface{}{}
	argNum := 1
	query, args, argNum = appendConfiguredTimeBounds(query, args, argNum, filter.MinDate, filter.MaxDate, filter.IncludeUntimed)
	query, args, argNum = appendExplicitTimeBounds(query, args, argNum, filter.From, filter.To, filter.IncludeUntimedInRange)
	if filter.PartitionMonth != "" {
		query += fmt.Sprintf(" AND event_month = CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE)", argNum)
		args = append(args, filter.PartitionMonth)
		argNum++
	}
	// Population host identity is explicitly case-insensitive and trimmed. The
	// ordinary event filter preserves stored display values, so apply every
	// non-host dimension through it and add the normalized host predicate here.
	nonHostFilter := filter
	nonHostFilter.Hostname = ""
	nonHostFilter.Hostnames = nil
	query, args, argNum = appendNonTemporalEventFilters(query, args, argNum, nonHostFilter)
	query, args, argNum = appendPopulationHostnameFilter(query, args, argNum, filter)
	query, args, argNum = appendPopulationExactPredicates(query, args, argNum, exactPredicates)
	cte := `WITH filtered_rows AS (` + query + `),
		source_records AS (
			SELECT * EXCLUDE (population_source_rank)
			FROM (
				SELECT filtered_rows.*,
					COUNT(*) OVER (PARTITION BY population_source_record_key) AS population_timeline_rows_for_source,
					ROW_NUMBER() OVER (
						PARTITION BY population_source_record_key
						ORDER BY score DESC, event_id
					) AS population_source_rank
				FROM filtered_rows
			)
			WHERE population_source_rank = 1
		)`
	return cte, args, argNum
}

func appendPopulationHostnameFilter(query string, args []interface{}, argNum int, filter EventsFilter) (string, []interface{}, int) {
	expression := "LOWER(TRIM(COALESCE(hostname, '')))"
	if filter.Hostname != "" {
		query += fmt.Sprintf(" AND %s = $%d", expression, argNum)
		args = append(args, strings.ToLower(strings.TrimSpace(storedHostnameFilterValue(filter.Hostname))))
		return query, args, argNum + 1
	}
	if len(filter.Hostnames) == 0 {
		return query, args, argNum
	}
	values := make([]string, 0, len(filter.Hostnames))
	for _, hostname := range filter.Hostnames {
		values = append(values, strings.ToLower(strings.TrimSpace(storedHostnameFilterValue(hostname))))
	}
	return appendListFilter(query, args, argNum, expression, values, "include", false)
}

// populationExactFields are the event columns an exact predicate can name.
// Their names are written into the SQL, so the list must stay static.
var populationExactFields = []string{"object_type", "title", "entity", "module", "level", "record_kind", "object_id"}

// maxPopulationObjectPathKeys is the number of keys an object.<path> exact
// field can have; populationObjectPathPattern allows the same.
const maxPopulationObjectPathKeys = 4

// PopulationObjectFieldSyntax describes the object.<path> exact fields that
// NormalizePopulationExactField accepts.
const PopulationObjectFieldSyntax = "object.<key>[.<key>...] (one to four simple, case-sensitive JSON keys)"

var populationObjectPathPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}(\.[A-Za-z_][A-Za-z0-9_]{0,63}){0,3}$`)

// PopulationExactFields returns the event columns an exact predicate can
// name besides an object.<path> field.
func PopulationExactFields() []string {
	return slices.Clone(populationExactFields)
}

// NormalizePopulationExactField returns the one spelling of an exact
// predicate field: an event column in lower case, or "object." followed by
// one to four keys that each start with a letter or underscore and contain at
// most 64 letters, digits or underscores. Surrounding space is ignored. The
// keys keep their spelling because JSON object keys are case-sensitive.
func NormalizePopulationExactField(raw string) (string, error) {
	field := strings.TrimSpace(raw)
	if field == "" {
		return "", errors.New("field is empty")
	}
	lower := strings.ToLower(field)
	if slices.Contains(populationExactFields, lower) {
		return lower, nil
	}
	if !strings.HasPrefix(lower, "object.") {
		return "", errors.New("supported fields are normalized event fields or object.<key>[.<key>...]")
	}
	suffix := field[len("object."):]
	if strings.Count(suffix, ".") >= maxPopulationObjectPathKeys {
		return "", errors.New("object paths support one to four simple keys")
	}
	if !populationObjectPathPattern.MatchString(suffix) {
		return "", errors.New("object path keys must start with a letter or underscore and contain at most 64 letters, digits, or underscores")
	}
	return "object." + suffix, nil
}

func normalizePopulationExactPredicates(values []PopulationExactPredicate) ([]PopulationExactPredicate, error) {
	result := make([]PopulationExactPredicate, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, predicate := range values {
		value := strings.TrimSpace(predicate.Value)
		if strings.TrimSpace(predicate.Field) == "" || value == "" {
			return nil, errors.New("population exact predicates require non-empty field and value")
		}
		field, err := NormalizePopulationExactField(predicate.Field)
		if err != nil {
			return nil, fmt.Errorf("unsupported population exact field %q: %w", predicate.Field, err)
		}
		key := field + "\x00" + strings.ToLower(value)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, PopulationExactPredicate{Field: field, Value: value})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Field != result[j].Field {
			return result[i].Field < result[j].Field
		}
		return strings.ToLower(result[i].Value) < strings.ToLower(result[j].Value)
	})
	return result, nil
}

func populationExactColumn(field string) (string, bool) {
	if slices.Contains(populationExactFields, field) {
		return field, true
	}
	return "", false
}

func appendPopulationExactPredicates(query string, args []interface{}, argNum int, predicates []PopulationExactPredicate) (string, []interface{}, int) {
	for _, predicate := range predicates {
		if column, ok := populationExactColumn(predicate.Field); ok {
			query += fmt.Sprintf(" AND LOWER(TRIM(COALESCE(%s, ''))) = LOWER(TRIM($%d))", column, argNum)
			args = append(args, predicate.Value)
			argNum++
			continue
		}
		path := "$." + strings.TrimPrefix(predicate.Field, "object.")
		safeObject := "CASE WHEN json_valid(COALESCE(raw_object, '')) THEN raw_object ELSE '{}' END"
		query += fmt.Sprintf(` AND json_type(json_extract(%s, $%d)) NOT IN ('ARRAY', 'OBJECT')
			AND LOWER(TRIM(COALESCE(json_extract_string(%s, $%d), ''))) = LOWER(TRIM($%d))`, safeObject, argNum, safeObject, argNum, argNum+1)
		args = append(args, path, predicate.Value)
		argNum += 2
	}
	return query, args, argNum
}

func (e *DuckDBEngine) loadPopulationTotals(ctx context.Context, cte string, args []interface{}, matches *PopulationMatchCounts, unattributed *PopulationUnattributedCounts) error {
	query := cte + `
		SELECT
			COUNT(*),
			COUNT(DISTINCT population_source_record_key),
			COUNT(DISTINCT population_source_record_key) FILTER (WHERE population_detection_bearing),
			COUNT(DISTINCT CASE WHEN population_hostname_key <> '' THEN population_hostname_key END),
			COUNT(DISTINCT CASE WHEN population_hostname_key <> '' AND population_scan_key <> '' THEN CONCAT(population_hostname_key, CHR(0), population_scan_key) END),
			COALESCE(MAX(score), 0),
			COUNT(*) FILTER (WHERE population_hostname_key = ''),
			COUNT(DISTINCT CASE WHEN population_hostname_key = '' THEN population_source_record_key END),
			COUNT(*) FILTER (WHERE population_hostname_key = '' OR population_scan_key = ''),
			COUNT(DISTINCT CASE WHEN population_hostname_key = '' OR population_scan_key = '' THEN population_source_record_key END)
		FROM filtered_rows`
	return e.db.QueryRowContext(ctx, query, args...).Scan(
		&matches.TimelineRows, &matches.SourceRecords, &matches.DetectionBearingSourceRecords,
		&matches.AffectedHosts, &matches.AffectedScans, &matches.MaxScore,
		&unattributed.TimelineRowsWithoutHostname, &unattributed.SourceRecordsWithoutHostname,
		&unattributed.TimelineRowsWithoutScanIdentity, &unattributed.SourceRecordsWithoutScanIdentity,
	)
}

// populationScanMatch is the evidence of one (normalized hostname, scan_id)
// group. Every source-record key embeds the raw hostname and scan_id, so each
// key belongs to exactly one group and distinct source-record counts add up
// across groups.
type populationScanMatch struct {
	hostnameKey string
	hostname    string
	scanID      string
	counts      PopulationMatchCounts
	// scored is false when every score in the group is NULL; counts.MaxScore
	// is then 0, as COALESCE(MAX(score), 0) reports it.
	scored bool
}

func (e *DuckDBEngine) loadPopulationScanMatches(ctx context.Context, cte string, args []interface{}) ([]populationScanMatch, error) {
	query := cte + `
		SELECT population_hostname_key, MIN(hostname), population_scan_key,
			COUNT(*), COUNT(DISTINCT population_source_record_key),
			COUNT(DISTINCT population_source_record_key) FILTER (WHERE population_detection_bearing),
			MAX(score)
		FROM filtered_rows
		GROUP BY population_hostname_key, population_scan_key
		ORDER BY population_hostname_key, population_scan_key`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []populationScanMatch
	for rows.Next() {
		var match populationScanMatch
		var maxScore sql.NullFloat64
		if err := rows.Scan(&match.hostnameKey, &match.hostname, &match.scanID,
			&match.counts.TimelineRows, &match.counts.SourceRecords,
			&match.counts.DetectionBearingSourceRecords, &maxScore); err != nil {
			return nil, err
		}
		match.counts.MaxScore, match.scored = maxScore.Float64, maxScore.Valid
		if match.hostnameKey != "" {
			match.counts.AffectedHosts = 1
		}
		if match.hostnameKey != "" && match.scanID != "" {
			match.counts.AffectedScans = 1
		}
		result = append(result, match)
	}
	return result, rows.Err()
}

// populationAnalysisScanMatches returns the scan groups of a condition. A
// condition that selects one host and nothing else, as get_host's does without
// a scan or saved exclusions, takes that host's groups from the generation's
// cached scan evidence, which groups the whole case the same way.
func (e *DuckDBEngine) populationAnalysisScanMatches(ctx context.Context, lease *QueryGenerationLease, filter EventsFilter, predicates []PopulationExactPredicate, cte string, args []interface{}) ([]populationScanMatch, error) {
	hostnameKey, ok := populationSingleHostKey(filter, predicates)
	if !ok {
		return e.loadPopulationScanMatches(ctx, cte, args)
	}
	evidence, err := e.populationScanEvidence(ctx, lease)
	if err != nil {
		return nil, err
	}
	var matches []populationScanMatch
	for _, match := range evidence.matches {
		if match.hostnameKey == hostnameKey {
			matches = append(matches, match)
		}
	}
	return matches, nil
}

// populationSingleHostKey returns the hostname key that
// appendPopulationHostnameFilter compares when the filter selects one host
// and nothing else: without dates every other zero field adds no predicate.
func populationSingleHostKey(filter EventsFilter, predicates []PopulationExactPredicate) (string, bool) {
	if filter.Hostname == "" || len(predicates) > 0 {
		return "", false
	}
	rest := filter
	rest.Hostname = ""
	if len(rest.ExclusionPatterns) == 0 {
		rest.ExclusionPatterns = nil
	}
	if !reflect.DeepEqual(rest, EventsFilter{IncludeUntimed: rest.IncludeUntimed}) {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(storedHostnameFilterValue(filter.Hostname))), true
}

// populationTotalsFromScanMatches adds the scan groups up to the totals of the
// whole condition. A scan identity is counted by its hostname and scan_id
// joined with a NUL byte, as the SQL it replaces did.
func populationTotalsFromScanMatches(matches []populationScanMatch) (PopulationMatchCounts, PopulationUnattributedCounts) {
	var totals PopulationMatchCounts
	var unattributed PopulationUnattributedCounts
	hosts := make(map[string]struct{})
	scans := make(map[string]struct{})
	scored := false
	for _, match := range matches {
		totals.TimelineRows += match.counts.TimelineRows
		totals.SourceRecords += match.counts.SourceRecords
		totals.DetectionBearingSourceRecords += match.counts.DetectionBearingSourceRecords
		if match.scored && (!scored || match.counts.MaxScore > totals.MaxScore) {
			totals.MaxScore, scored = match.counts.MaxScore, true
		}
		if match.hostnameKey == "" {
			unattributed.TimelineRowsWithoutHostname += match.counts.TimelineRows
			unattributed.SourceRecordsWithoutHostname += match.counts.SourceRecords
		} else {
			hosts[match.hostnameKey] = struct{}{}
		}
		if match.hostnameKey == "" || match.scanID == "" {
			unattributed.TimelineRowsWithoutScanIdentity += match.counts.TimelineRows
			unattributed.SourceRecordsWithoutScanIdentity += match.counts.SourceRecords
		} else {
			scans[match.hostnameKey+"\x00"+match.scanID] = struct{}{}
		}
	}
	totals.AffectedHosts = int64(len(hosts))
	totals.AffectedScans = int64(len(scans))
	return totals, unattributed
}

const (
	populationCohortCompletedEligible   = "completed_eligible"
	populationCohortCompletedIneligible = "completed_ineligible"
	populationCohortReceiving           = "receiving_observed_so_far"
	populationCohortPartial             = "partial_observed_so_far"
	populationCohortUnknown             = "unknown_scan_evidence"
)

func buildPopulationCohorts(scans []PopulationScanSummary, matches []populationScanMatch) []PopulationCohort {
	cohorts := map[string]*PopulationCohort{
		populationCohortCompletedEligible:   {Key: populationCohortCompletedEligible, ScanState: string(ScanStateComplete), PopulationEligible: true, AbsenceIsNegativeEvidence: true},
		populationCohortCompletedIneligible: {Key: populationCohortCompletedIneligible, ScanState: string(ScanStateComplete)},
		populationCohortReceiving:           {Key: populationCohortReceiving, ScanState: string(ScanStateReceiving)},
		populationCohortPartial:             {Key: populationCohortPartial, ScanState: string(ScanStatePartial)},
		populationCohortUnknown:             {Key: populationCohortUnknown, ScanState: string(ScanStateUnknown)},
	}
	catalog := make(map[string]PopulationScanSummary, len(scans))
	totalHosts := make(map[string]map[string]struct{}, len(cohorts))
	matchingHosts := make(map[string]map[string]struct{}, len(cohorts))
	for key := range cohorts {
		totalHosts[key] = make(map[string]struct{})
		matchingHosts[key] = make(map[string]struct{})
	}
	for _, scan := range scans {
		key := scanIdentityKey(scan.Hostname, scan.ScanID)
		catalog[key] = scan
		cohortKey := populationCohortForScan(scan)
		cohorts[cohortKey].TotalScans++
		totalHosts[cohortKey][strings.ToLower(strings.TrimSpace(scan.Hostname))] = struct{}{}
	}
	for _, match := range matches {
		cohortKey := populationCohortUnknown
		if scan, ok := catalog[scanIdentityKey(match.hostnameKey, match.scanID)]; ok {
			cohortKey = populationCohortForScan(scan)
		}
		cohort := cohorts[cohortKey]
		addPopulationMatchCounts(&cohort.Matches, match.counts)
		if match.hostnameKey != "" {
			matchingHosts[cohortKey][match.hostnameKey] = struct{}{}
		}
	}
	order := []string{populationCohortCompletedEligible, populationCohortCompletedIneligible, populationCohortReceiving, populationCohortPartial, populationCohortUnknown}
	result := make([]PopulationCohort, 0, len(order))
	for _, key := range order {
		cohort := cohorts[key]
		cohort.TotalHosts = int64(len(totalHosts[key]))
		cohort.Matches.AffectedHosts = int64(len(matchingHosts[key]))
		result = append(result, *cohort)
	}
	return result
}

func populationCohortForScan(scan PopulationScanSummary) string {
	switch ScanState(scan.ScanState) {
	case ScanStateComplete:
		if scan.PopulationEligible {
			return populationCohortCompletedEligible
		}
		return populationCohortCompletedIneligible
	case ScanStateReceiving:
		return populationCohortReceiving
	case ScanStatePartial:
		return populationCohortPartial
	default:
		return populationCohortUnknown
	}
}

func addPopulationMatchCounts(target *PopulationMatchCounts, value PopulationMatchCounts) {
	target.TimelineRows += value.TimelineRows
	target.SourceRecords += value.SourceRecords
	target.DetectionBearingSourceRecords += value.DetectionBearingSourceRecords
	target.AffectedScans += value.AffectedScans
	if value.MaxScore > target.MaxScore {
		target.MaxScore = value.MaxScore
	}
}

// populationHostsFromScanMatches pages the hosts of the scan groups: highest
// maximum score first (a host without any score last, where DuckDB orders a
// NULL), then most source records, then hostname key.
func populationHostsFromScanMatches(matches []populationScanMatch, limit, offset int, scans []PopulationScanSummary) ([]PopulationHostSummary, bool) {
	type hostResult struct {
		key     string
		scored  bool
		summary PopulationHostSummary
	}
	var raw []hostResult
	byKey := make(map[string]int)
	for _, match := range matches {
		if match.hostnameKey == "" {
			continue
		}
		index, ok := byKey[match.hostnameKey]
		if !ok {
			index = len(raw)
			byKey[match.hostnameKey] = index
			raw = append(raw, hostResult{key: match.hostnameKey, summary: PopulationHostSummary{
				Hostname: match.hostname, ScanStates: make(map[string]int64),
			}})
		}
		item := &raw[index]
		if match.hostname < item.summary.Hostname {
			item.summary.Hostname = match.hostname
		}
		item.summary.TimelineRows += match.counts.TimelineRows
		item.summary.SourceRecords += match.counts.SourceRecords
		item.summary.DetectionBearingSourceRecords += match.counts.DetectionBearingSourceRecords
		if match.scanID != "" {
			item.summary.MatchedScans++
		}
		if match.scored && (!item.scored || match.counts.MaxScore > item.summary.MaxScore) {
			item.summary.MaxScore, item.scored = match.counts.MaxScore, true
		}
	}
	sort.Slice(raw, func(i, j int) bool {
		left, right := raw[i], raw[j]
		if left.scored != right.scored {
			return left.scored
		}
		if left.summary.MaxScore != right.summary.MaxScore {
			return left.summary.MaxScore > right.summary.MaxScore
		}
		if left.summary.SourceRecords != right.summary.SourceRecords {
			return left.summary.SourceRecords > right.summary.SourceRecords
		}
		return left.key < right.key
	})
	raw = raw[min(offset, len(raw)):]
	hasMore := len(raw) > limit
	if hasMore {
		raw = raw[:limit]
	}

	catalog := make(map[string]PopulationScanSummary, len(scans))
	for _, scan := range scans {
		catalog[scanIdentityKey(scan.Hostname, scan.ScanID)] = scan
	}
	byHost := make(map[string]*PopulationHostSummary, len(raw))
	result := make([]PopulationHostSummary, len(raw))
	for index := range raw {
		result[index] = raw[index].summary
		byHost[raw[index].key] = &result[index]
	}
	seen := make(map[string]struct{})
	for _, match := range matches {
		host := byHost[match.hostnameKey]
		if host == nil || match.scanID == "" {
			continue
		}
		identityKey := scanIdentityKey(match.hostnameKey, match.scanID)
		if _, duplicate := seen[identityKey]; duplicate {
			continue
		}
		seen[identityKey] = struct{}{}
		if scan, ok := catalog[identityKey]; ok {
			host.ScanStates[scan.ScanState]++
			if scan.PopulationEligible && scan.ScanState == string(ScanStateComplete) {
				host.PopulationEligibleScans++
			}
		} else {
			host.ScanStates[string(ScanStateUnknown)]++
		}
	}
	return result, hasMore
}

func nonOverlappingPopulationValues(dominant, rare []PopulationDistributionValue, limit int) []PopulationDistributionValue {
	seen := make(map[string]struct{}, len(dominant))
	for _, value := range dominant {
		seen[value.ObjectType+"\x00"+value.Value] = struct{}{}
	}
	result := make([]PopulationDistributionValue, 0, limit)
	for _, value := range rare {
		if _, duplicate := seen[value.ObjectType+"\x00"+value.Value]; duplicate {
			continue
		}
		result = append(result, value)
		if len(result) == limit {
			break
		}
	}
	return result
}

// populationDistributionDimension is one distribution, in output order. The
// value is computed per source record; NULL leaves the record out. Artifact
// dimensions count a value per object type and read population_artifacts.
type populationDistributionDimension struct {
	name       string
	expression string
	artifact   bool
}

// populationArtifactPaths are the raw_object paths behind the artifact
// dimensions, extracted with one JSON parse per source record. Each dimension
// prefers the top-level value to the image's.
const populationArtifactPaths = `['$.path', '$.image.path',
	'$.hashes.sha256', '$.image.hashes.sha256',
	'$.hashes.sha1', '$.image.hashes.sha1',
	'$.hashes.md5', '$.image.hashes.md5']`

var populationDistributionDimensions = []populationDistributionDimension{
	{name: "object_type", expression: "COALESCE(NULLIF(TRIM(object_type), ''), '(unknown)')"},
	{name: "module", expression: "COALESCE(NULLIF(TRIM(module), ''), '(unknown)')"},
	{name: "entity", expression: "NULLIF(TRIM(entity), '')"},
	{name: "title", expression: "NULLIF(TRIM(title), '')"},
	{name: "score_band", expression: `CASE
		WHEN COALESCE(score, 0) <= 0 THEN 'unscored'
		WHEN score < 20 THEN '01-19'
		WHEN score < 40 THEN '20-39'
		WHEN score < 60 THEN '40-59'
		WHEN score < 80 THEN '60-79'
		WHEN score <= 100 THEN '80-100'
		ELSE 'over-100' END`},
	{name: "path", expression: "COALESCE(NULLIF(TRIM(population_artifacts[1]), ''), NULLIF(TRIM(population_artifacts[2]), ''))", artifact: true},
	{name: "sha256", expression: "LOWER(COALESCE(NULLIF(TRIM(population_artifacts[3]), ''), NULLIF(TRIM(population_artifacts[4]), '')))", artifact: true},
	{name: "sha1", expression: "LOWER(COALESCE(NULLIF(TRIM(population_artifacts[5]), ''), NULLIF(TRIM(population_artifacts[6]), '')))", artifact: true},
	{name: "md5", expression: "LOWER(COALESCE(NULLIF(TRIM(population_artifacts[7]), ''), NULLIF(TRIM(population_artifacts[8]), '')))", artifact: true},
}

// populationScoreBands is the output order of the score_band distribution,
// which has no rare values.
var populationScoreBands = []string{"unscored", "01-19", "20-39", "40-59", "60-79", "80-100", "over-100"}

// loadPopulationDistributions computes every distribution in one statement:
// each source record contributes one value per dimension, and two rankings
// per dimension select the dominant values (most source records first) and
// the rare candidates (fewest source records and hosts first).
func (e *DuckDBEngine) loadPopulationDistributions(ctx context.Context, cte string, args []interface{}, argNum, limit int) ([]PopulationDistribution, error) {
	columns := make([]string, 0, len(populationDistributionDimensions))
	branches := make([]string, 0, len(populationDistributionDimensions))
	for index, dimension := range populationDistributionDimensions {
		objectType := "''"
		if dimension.artifact {
			objectType = "object_type"
		}
		columns = append(columns, fmt.Sprintf("%s AS value_%d", dimension.expression, index))
		branches = append(branches, fmt.Sprintf(`SELECT '%s' AS dimension, value_%d AS value, %s AS object_type,
				population_hostname_key, population_detection_bearing, score
			FROM dimension_records`, dimension.name, index, objectType))
	}
	// DuckDB inlines a CTE at every reference unless it is MATERIALIZED: the
	// dimensions share one scan of the events view and one JSON parse.
	query := cte + `,
		dimension_records AS MATERIALIZED (
			SELECT object_type, population_hostname_key, population_detection_bearing, score,
				` + strings.Join(columns, ",\n\t\t\t\t") + `
			FROM (
				SELECT *, CASE WHEN json_valid(raw_object) THEN json_extract_string(raw_object, ` + populationArtifactPaths + `) END AS population_artifacts
				FROM source_records
			)
		), dimension_values AS (
			` + strings.Join(branches, "\n\t\t\tUNION ALL\n\t\t\t") + `
		), dimension_counts AS (
			SELECT dimension, value, object_type,
				COUNT(*) AS source_records,
				COUNT(DISTINCT CASE WHEN population_hostname_key <> '' THEN population_hostname_key END) AS affected_hosts,
				COUNT(*) FILTER (WHERE population_detection_bearing) AS detection_records,
				COALESCE(MAX(score), 0) AS max_score
			FROM dimension_values WHERE value IS NOT NULL
			GROUP BY dimension, value, object_type
		), ranked AS (
			SELECT *,
				ROW_NUMBER() OVER (PARTITION BY dimension ORDER BY source_records DESC, max_score DESC, value, object_type) AS dominant_rank,
				ROW_NUMBER() OVER (PARTITION BY dimension ORDER BY source_records ASC, affected_hosts ASC, max_score DESC, value, object_type) AS rare_rank
			FROM dimension_counts
		)
		SELECT dimension, value, object_type, source_records, affected_hosts, detection_records, max_score,
			dominant_rank, rare_rank
		FROM ranked
		WHERE dimension = 'score_band' OR dominant_rank <= $` + fmt.Sprintf("%d", argNum) + ` OR rare_rank <= ($` + fmt.Sprintf("%d", argNum) + ` * 2)
		ORDER BY dimension, dominant_rank`
	queryArgs := append(append([]interface{}{}, args...), limit)
	rows, err := e.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rareCandidate struct {
		rank  int64
		value PopulationDistributionValue
	}
	dominantByDimension := make(map[string][]PopulationDistributionValue)
	rareByDimension := make(map[string][]rareCandidate)
	for rows.Next() {
		var dimension string
		var value PopulationDistributionValue
		var dominantRank, rareRank int64
		if err := rows.Scan(&dimension, &value.Value, &value.ObjectType, &value.SourceRecords,
			&value.AffectedHosts, &value.DetectionBearingSourceRecords, &value.MaxScore, &dominantRank, &rareRank); err != nil {
			return nil, err
		}
		if dimension == "score_band" || dominantRank <= int64(limit) {
			dominantByDimension[dimension] = append(dominantByDimension[dimension], value)
		}
		if rareRank <= int64(limit)*2 {
			rareByDimension[dimension] = append(rareByDimension[dimension], rareCandidate{rank: rareRank, value: value})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make([]PopulationDistribution, 0, len(populationDistributionDimensions))
	for _, dimension := range populationDistributionDimensions {
		values := dominantByDimension[dimension.name]
		if dimension.name == "score_band" {
			sort.SliceStable(values, func(i, j int) bool {
				return slices.Index(populationScoreBands, values[i].Value) < slices.Index(populationScoreBands, values[j].Value)
			})
			if len(values) > limit {
				values = values[:limit]
			}
			result = append(result, PopulationDistribution{Dimension: dimension.name, CountBasis: "source_records", Values: values})
			continue
		}
		candidates := rareByDimension[dimension.name]
		if !dimension.artifact {
			// Simple dimensions list rare values by their rare rank. Artifact
			// dimensions have always listed their rare candidates in dominant
			// order, the order the rows arrive in.
			sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].rank < candidates[j].rank })
		}
		rare := make([]PopulationDistributionValue, 0, len(candidates))
		for _, candidate := range candidates {
			rare = append(rare, candidate.value)
		}
		result = append(result, PopulationDistribution{
			Dimension: dimension.name, CountBasis: "source_records", Values: values,
			RareValues: nonOverlappingPopulationValues(values, rare, limit),
		})
	}
	return result, nil
}

func (e *DuckDBEngine) loadPopulationSamples(ctx context.Context, cte string, args []interface{}, argNum, limit int, resolver *ScanStateResolver) ([]PopulationRepresentative, error) {
	query := cte + fmt.Sprintf(`
		SELECT event_id, object_id, hostname, scan_id, object_type, module, title, entity,
			score, population_detection_bearing, source_file, source_line, population_timeline_rows_for_source
		FROM source_records
		ORDER BY population_detection_bearing DESC, score DESC, population_source_record_key, event_id
		LIMIT $%d`, argNum)
	queryArgs := append(append([]interface{}{}, args...), limit)
	rows, err := e.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []PopulationRepresentative
	for rows.Next() {
		var sample PopulationRepresentative
		if err := rows.Scan(&sample.EventID, &sample.ObjectID, &sample.Hostname, &sample.ScanID,
			&sample.ObjectType, &sample.Module, &sample.Title, &sample.Entity, &sample.Score,
			&sample.DetectionBearing, &sample.SourceFile, &sample.SourceLine, &sample.TimelineRowsForSource); err != nil {
			return nil, err
		}
		event := EventRow{Hostname: sample.Hostname, ScanID: sample.ScanID}
		resolver.EnrichEvent(&event)
		sample.ScanState = event.ScanState
		result = append(result, sample)
	}
	return result, rows.Err()
}

// ListPopulationScans returns unique, non-ambiguous scans from one immutable
// metadata snapshot. Duplicate composite identities are deliberately omitted,
// matching ScanStateResolver's fail-closed behavior.
func ListPopulationScans(meta *timeline.IngestionMeta) []PopulationScanSummary {
	if meta == nil {
		return nil
	}
	resolver := NewScanStateResolver(meta)
	metadata := make(map[string]timeline.IngestionScanMeta, len(meta.Scans))
	duplicates := make(map[string]struct{})
	for _, scan := range meta.Scans {
		identity, ok := normalizedScanIdentity(scan.Hostname, scan.ScanID)
		if !ok {
			continue
		}
		key := scanIdentityKey(identity.Hostname, identity.ScanID)
		if _, exists := metadata[key]; exists {
			delete(metadata, key)
			duplicates[key] = struct{}{}
			continue
		}
		if _, duplicate := duplicates[key]; duplicate {
			continue
		}
		metadata[key] = scan
	}
	result := make([]PopulationScanSummary, 0, len(resolver.ordered))
	for _, status := range resolver.ordered {
		key := scanIdentityKey(status.identity.Hostname, status.identity.ScanID)
		scan, ok := metadata[key]
		if !ok {
			continue
		}
		result = append(result, PopulationScanSummary{
			Hostname: strings.TrimSpace(scan.Hostname), ScanID: strings.TrimSpace(scan.ScanID),
			Tracked:   true,
			ScanState: string(status.state), CompletionEvidence: status.completionEvidence,
			Coverage: status.coverage, PopulationEligible: status.populationEligible,
			ReceivedRecords: scan.Records, FirstReceivedAt: cloneScanTime(scan.FirstReceivedAt),
			LastReceivedAt: cloneScanTime(scan.LastReceivedAt), FinishObservedAt: cloneScanTime(scan.FinishObservedAt),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := strings.ToLower(result[i].Hostname), strings.ToLower(result[j].Hostname)
		if left != right {
			return left < right
		}
		return result[i].ScanID < result[j].ScanID
	})
	return result
}

func filterPopulationScans(scans []PopulationScanSummary, filter EventsFilter) []PopulationScanSummary {
	result := make([]PopulationScanSummary, 0, len(scans))
	for _, scan := range scans {
		if !populationHostInScope(scan.Hostname, filter) || !populationScanInScope(scan, filter.Scan) {
			continue
		}
		result = append(result, scan)
	}
	return result
}

func populationHostInScope(hostname string, filter EventsFilter) bool {
	if filter.Hostname != "" {
		if filter.Hostname == "(unknown)" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(hostname), strings.TrimSpace(filter.Hostname))
	}
	if len(filter.Hostnames) == 0 {
		return true
	}
	for _, selected := range filter.Hostnames {
		if selected != "(unknown)" && strings.EqualFold(strings.TrimSpace(hostname), strings.TrimSpace(selected)) {
			return true
		}
	}
	return false
}

func populationScanInScope(scan PopulationScanSummary, filter *ScanFilter) bool {
	if filter == nil || !filter.Active {
		return true
	}
	identity, ok := normalizedScanIdentity(scan.Hostname, scan.ScanID)
	matched := false
	if ok {
		for _, included := range filter.Included {
			if scanIdentityKey(identity.Hostname, identity.ScanID) == scanIdentityKey(included.Hostname, included.ScanID) {
				matched = true
				break
			}
		}
	}
	if filter.Exclude {
		return !matched
	}
	return matched
}
