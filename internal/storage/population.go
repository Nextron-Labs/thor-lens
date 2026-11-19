package storage

import (
	"context"
	"database/sql"
	"encoding/json"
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
	Filter          EventsFilter
	ExactPredicates []PopulationExactPredicate
	// Predicates are the field tests beyond one exact value per field, and
	// ExcludeSearch is a text search whose matches are left out.
	Predicates         []PopulationPredicate
	ExcludeSearch      string
	Meta               *timeline.IngestionMeta
	Limits             PopulationLimits
	ExpectedGeneration uint64
	// WithoutDistributions skips the statement that computes the
	// distributions, for a caller that reads only the counts and samples;
	// the analysis then has none. WithoutSamples skips the samples likewise.
	WithoutDistributions bool
	WithoutSamples       bool
	// DistributionFields names the fields to distribute instead of the
	// default dimensions (NormalizePopulationDistributionField).
	DistributionFields []string
	// WithPresentFields also reports which fields the matching source
	// records carry (PopulationPresentFields).
	WithPresentFields bool
	// SampleBy names a field, as DistributionFields does, whose dominant and
	// rare values each get SamplesPerGroup representative source records
	// (PopulationSampleGroups).
	SampleBy        string
	SamplesPerGroup int
	// WithTimeHistogram also reports when the matching rows are dated
	// (PopulationTimeHistogram), in buckets of TimeBucket or, when that is
	// empty, of the finest unit that keeps the histogram short.
	WithTimeHistogram bool
	TimeBucket        string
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

// The operators of a PopulationPredicate. Values are compared without regard
// to case.
const (
	PopulationOperatorEquals     = "equals"
	PopulationOperatorContains   = "contains"
	PopulationOperatorStartsWith = "starts_with"
	PopulationOperatorEndsWith   = "ends_with"
)

// MaxPopulationPredicateValues is the number of alternative values one
// predicate can list.
const MaxPopulationPredicateValues = 20

// PopulationPredicate tests one field of an event against one or more values:
// the event matches when the field equals, contains, starts with or ends with
// any of them. Field is named as in a PopulationExactPredicate. With Exclude,
// an event that matches is left out of the condition instead.
type PopulationPredicate struct {
	Field    string   `json:"field"`
	Operator string   `json:"operator"`
	Values   []string `json:"values"`
	Exclude  bool     `json:"exclude,omitempty"`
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
	Predicates            []PopulationPredicate      `json:"predicates,omitempty"`
	ExcludeSearch         string                     `json:"exclude_search,omitempty"`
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
	Dimension  string `json:"dimension"`
	CountBasis string `json:"count_basis"`
	// DistinctValues is the number of values the matching source records
	// have in this dimension, the listed and the unlisted ones, and
	// SourceRecordsWithValue the number of records that have one. A list of
	// five dominant values out of 2,000 distinct ones is not the whole
	// picture, and a field that few records carry does not describe the rest.
	DistinctValues         int64                         `json:"distinct_values"`
	SourceRecordsWithValue int64                         `json:"source_records_with_value"`
	Values                 []PopulationDistributionValue `json:"dominant_values"`
	RareValues             []PopulationDistributionValue `json:"rare_values,omitempty"`
}

// PopulationPresentField is one field that matching source records carry in
// their object. Field is the object.<path> name a predicate or a distribution
// takes, Type the kind of value (string, number, boolean, array, object or
// mixed), and SourceRecords the number of matching records that carry it.
type PopulationPresentField struct {
	Field         string `json:"field"`
	Type          string `json:"type"`
	SourceRecords int64  `json:"source_records"`
}

// PopulationPresentFields lists the object fields of the matching source
// records, the most widely carried first. Total counts every field found;
// Fields holds at most MaxPopulationPresentFields of them. Complete is false
// when the records have more distinct shapes than were read, so the counts
// are lower bounds.
type PopulationPresentFields struct {
	SourceRecords int64                    `json:"source_records"`
	Total         int                      `json:"total"`
	Complete      bool                     `json:"complete"`
	Fields        []PopulationPresentField `json:"fields"`
}

// MaxPopulationPresentFields bounds the listed present fields, and
// MaxPopulationDistributionFields the fields one query distributes.
const (
	MaxPopulationPresentFields      = 60
	MaxPopulationDistributionFields = 8
	// maxPopulationObjectShapes bounds the distinct object shapes that the
	// present fields are read from.
	maxPopulationObjectShapes = 2000
)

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
	Hostname string `json:"hostname"`
	ScanID   string `json:"scan_id"`
	// Kind is empty for the scan of a host, and otherwise names what a
	// Thunderstorm service sent (see timeline.ScanEvidence.Kind).
	// ServiceHostname is the host of the service of a collection.
	Kind                          string     `json:"kind,omitempty"`
	ServiceHostname               string     `json:"service_hostname,omitempty"`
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
	PresentFields         *PopulationPresentFields     `json:"present_fields,omitempty"`
	SampleGroups          *PopulationSampleGroups      `json:"sample_groups,omitempty"`
	TimeHistogram         *PopulationTimeHistogram     `json:"time_histogram,omitempty"`
	Warnings              []string                     `json:"warnings"`
}

// ErrPopulationLeaseRequired indicates that a request-pinned method received
// no lease or a lease owned by a different DuckDB engine.
var ErrPopulationLeaseRequired = errors.New("population analysis requires an active query generation lease")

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
		Warnings: populationAnalysisWarnings(query.Meta),
	}
	normalizedPredicates, err := normalizePopulationExactPredicates(query.ExactPredicates)
	if err != nil {
		return nil, err
	}
	result.Condition.ExactPredicates = normalizedPredicates
	predicates, err := normalizePopulationPredicates(query.Predicates)
	if err != nil {
		return nil, err
	}
	result.Condition.Predicates = predicates
	result.Condition.ExcludeSearch = strings.TrimSpace(query.ExcludeSearch)
	selection := populationSelection{exact: normalizedPredicates, predicates: predicates, excludeSearch: result.Condition.ExcludeSearch}

	// Three statements, each scanning the events view once, answer the whole
	// analysis: the per-scan groups, which also yield the totals and the host
	// summaries, the distributions, and the samples. One host's scan groups
	// come from the cached scan evidence instead, and a query without
	// distributions skips their statement.
	cte, args, argNum := populationFilteredCTE(query.Filter, selection)
	matchedScans, err := e.populationAnalysisScanMatches(ctx, lease, query.Filter, selection, cte, args)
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
		result.Warnings = append(result.Warnings, noPopulationMetadataWarning)
	}

	result.Cohorts = buildPopulationCohorts(scans, matchedScans)

	hosts, hasMore := populationHostsFromScanMatches(matchedScans, limits.HostSummaries, limits.HostOffset, scans)
	result.Hosts = hosts
	result.HostsTotal = result.Matches.AffectedHosts
	result.HostsOffset = limits.HostOffset
	result.HostsHasMore = hasMore
	result.HostsTruncated = limits.HostOffset > 0 || hasMore

	if !query.WithoutDistributions {
		dimensions, err := populationDimensionsFor(query.DistributionFields)
		if err != nil {
			return nil, err
		}
		distributions, err := e.loadPopulationDistributions(ctx, cte, args, argNum, limits.DistributionValues, dimensions)
		if err != nil {
			return nil, err
		}
		result.Distributions = distributions
	}

	if !query.WithoutSamples {
		samples, err := e.loadPopulationSamples(ctx, cte, args, argNum, limits.RepresentativeSamples, NewScanStateResolver(query.Meta))
		if err != nil {
			return nil, err
		}
		result.RepresentativeSamples = samples
	}
	if query.WithPresentFields {
		present, err := e.loadPopulationPresentFields(ctx, cte, args)
		if err != nil {
			return nil, err
		}
		result.PresentFields = present
	}
	if strings.TrimSpace(query.SampleBy) != "" {
		groups, err := e.loadPopulationSampleGroups(ctx, cte, args, argNum, query.SampleBy, limits.DistributionValues, query.SamplesPerGroup, NewScanStateResolver(query.Meta))
		if err != nil {
			return nil, err
		}
		result.SampleGroups = groups
	}
	if query.WithTimeHistogram {
		histogram, err := e.loadPopulationTimeHistogram(ctx, cte, args, argNum, query.TimeBucket)
		if err != nil {
			return nil, err
		}
		result.TimeHistogram = histogram
	}
	return result, nil
}

// populationAnalysisWarnings are the warnings every analysis of a condition
// carries.
func populationAnalysisWarnings(meta *timeline.IngestionMeta) []string {
	warnings := []string{
		"Receiving and partial scans are observed-so-far populations. Absence of a match in those scans is not negative evidence.",
		"Timeline-row and source-record counts are different units and must not be used interchangeably.",
	}
	if liveProjectionHasMaterializationGap(meta) {
		warnings = append(warnings,
			"The live receiver has committed more source records than are currently queryable. Completed scans are temporarily population-ineligible until materialization catches up; non-matches are not negative evidence.")
	}
	return warnings
}

// noPopulationMetadataWarning says that a scope has no scan a prevalence
// could be read against.
const noPopulationMetadataWarning = "No reliable scan population metadata is available in this scope; matching evidence remains queryable, but prevalence has no completed eligible denominator."

func populationCountBases() PopulationCountBases {
	return PopulationCountBases{
		TimelineRows:  "normalized timeline rows matching the condition; one source record may contribute multiple timestamp rows",
		SourceRecords: "distinct imported source records, keyed by source provenance plus host, scan and raw-record identity when available; legacy rows without provenance use a host+scan+object+raw-record fallback",
		Hosts:         "distinct non-empty hostnames after trim and case normalization",
		Scans:         "distinct composite (normalized hostname, scan_id) identities; scan_id alone is never treated as unique",
	}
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
	cte, args, _ := populationFilteredCTE(EventsFilter{IncludeUntimed: true}, populationSelection{})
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

// populationSelection is the part of a population condition that the event
// filter does not carry: the normalized field predicates and the excluded
// text search.
type populationSelection struct {
	exact         []PopulationExactPredicate
	predicates    []PopulationPredicate
	excludeSearch string
}

func (selection populationSelection) empty() bool {
	return len(selection.exact) == 0 && len(selection.predicates) == 0 && selection.excludeSearch == ""
}

func populationFilteredCTE(filter EventsFilter, selection populationSelection) (string, []interface{}, int) {
	query := `SELECT events.*,
		` + scanIdentityHostnameSQL + ` AS population_hostname_key,
		` + scanIdentityScanIDSQL + ` AS population_scan_key,
		` + populationSourceRecordKeyExpression + ` AS population_source_record_key,
		` + detectionBearingPredicate + ` AS population_detection_bearing
		FROM events WHERE 1=1`
	query, args, argNum := appendPopulationConditionClauses(query, []interface{}{}, 1, filter, selection)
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

// appendPopulationConditionClauses appends the " AND ..." clauses of one
// population condition, its event filter and its selection, to query.
func appendPopulationConditionClauses(query string, args []interface{}, argNum int, filter EventsFilter, selection populationSelection) (string, []interface{}, int) {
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
	query, args, argNum = appendPopulationExactPredicates(query, args, argNum, selection.exact)
	query, args, argNum = appendPopulationPredicates(query, args, argNum, selection.predicates)
	return appendExcludedSearchFilter(query, args, argNum, selection.excludeSearch)
}

func appendPopulationHostnameFilter(query string, args []interface{}, argNum int, filter EventsFilter) (string, []interface{}, int) {
	expression := scanIdentityHostnameSQL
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

// normalizePopulationPredicates returns the predicates with normalized field
// names, their values without duplicates, in a stable order.
func normalizePopulationPredicates(values []PopulationPredicate) ([]PopulationPredicate, error) {
	result := make([]PopulationPredicate, 0, len(values))
	for _, predicate := range values {
		field, err := NormalizePopulationExactField(predicate.Field)
		if err != nil {
			return nil, fmt.Errorf("unsupported population predicate field %q: %w", predicate.Field, err)
		}
		switch predicate.Operator {
		case PopulationOperatorEquals, PopulationOperatorContains, PopulationOperatorStartsWith, PopulationOperatorEndsWith:
		default:
			return nil, fmt.Errorf("unsupported population predicate operator %q", predicate.Operator)
		}
		normalized := PopulationPredicate{Field: field, Operator: predicate.Operator, Exclude: predicate.Exclude}
		seen := make(map[string]struct{}, len(predicate.Values))
		for _, value := range predicate.Values {
			// An exact value is compared without the blanks around it, as a
			// PopulationExactPredicate is; a part of a value keeps them.
			if predicate.Operator == PopulationOperatorEquals {
				value = strings.TrimSpace(value)
			}
			if value == "" {
				return nil, errors.New("population predicates require non-empty values")
			}
			key := strings.ToLower(value)
			if _, duplicate := seen[key]; duplicate {
				continue
			}
			seen[key] = struct{}{}
			normalized.Values = append(normalized.Values, value)
		}
		if len(normalized.Values) == 0 {
			return nil, errors.New("population predicates require at least one value")
		}
		if len(normalized.Values) > MaxPopulationPredicateValues {
			return nil, fmt.Errorf("a population predicate accepts at most %d values", MaxPopulationPredicateValues)
		}
		sort.Slice(normalized.Values, func(i, j int) bool {
			return strings.ToLower(normalized.Values[i]) < strings.ToLower(normalized.Values[j])
		})
		result = append(result, normalized)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.Exclude != right.Exclude {
			return !left.Exclude
		}
		if left.Field != right.Field {
			return left.Field < right.Field
		}
		return left.Operator < right.Operator
	})
	return result, nil
}

// populationPredicateFunctions are the DuckDB string functions of the
// operators that test a part of a value.
var populationPredicateFunctions = map[string]string{
	PopulationOperatorContains:   "contains",
	PopulationOperatorStartsWith: "starts_with",
	PopulationOperatorEndsWith:   "ends_with",
}

// appendPopulationPredicates adds one test per predicate. Each test is TRUE
// or FALSE, never NULL, so an excluded predicate keeps the events without the
// field. An object path matches only a scalar value, as an exact predicate
// does.
func appendPopulationPredicates(query string, args []interface{}, argNum int, predicates []PopulationPredicate) (string, []interface{}, int) {
	for _, predicate := range predicates {
		var value, guard string
		if column, ok := populationExactColumn(predicate.Field); ok {
			value = fmt.Sprintf("LOWER(TRIM(COALESCE(%s, '')))", column)
		} else {
			safeObject := "CASE WHEN json_valid(COALESCE(raw_object, '')) THEN raw_object ELSE '{}' END"
			guard = fmt.Sprintf("COALESCE(json_type(json_extract(%s, $%d)) NOT IN ('ARRAY', 'OBJECT'), FALSE) AND ", safeObject, argNum)
			value = fmt.Sprintf("LOWER(TRIM(COALESCE(json_extract_string(%s, $%d), '')))", safeObject, argNum)
			args = append(args, "$."+strings.TrimPrefix(predicate.Field, "object."))
			argNum++
		}
		tests := make([]string, 0, len(predicate.Values))
		for _, candidate := range predicate.Values {
			if function, partial := populationPredicateFunctions[predicate.Operator]; partial {
				tests = append(tests, fmt.Sprintf("%s(%s, LOWER($%d))", function, value, argNum))
			} else {
				tests = append(tests, fmt.Sprintf("%s = LOWER(TRIM($%d))", value, argNum))
			}
			args = append(args, candidate)
			argNum++
		}
		test := "(" + guard + "(" + strings.Join(tests, " OR ") + "))"
		if predicate.Exclude {
			test = "NOT " + test
		}
		query += " AND " + test
	}
	return query, args, argNum
}

// appendExcludedSearchFilter leaves out the events that the text search of
// appendSearchFilter finds for search. A column without a value does not
// match, so its events stay.
func appendExcludedSearchFilter(query string, args []interface{}, argNum int, search string) (string, []interface{}, int) {
	if search == "" {
		return query, args, argNum
	}
	match, args, argNum := appendSearchFilter("", args, argNum, search)
	return query + " AND NOT COALESCE(" + strings.TrimPrefix(match, " AND ") + ", FALSE)", args, argNum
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
func (e *DuckDBEngine) populationAnalysisScanMatches(ctx context.Context, lease *QueryGenerationLease, filter EventsFilter, selection populationSelection, cte string, args []interface{}) ([]populationScanMatch, error) {
	hostnameKey, ok := populationSingleHostKey(filter, selection)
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
func populationSingleHostKey(filter EventsFilter, selection populationSelection) (string, bool) {
	if filter.Hostname == "" || !selection.empty() {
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
// value is computed per source record; NULL leaves the record out. A column
// dimension gives its SQL expression. A path dimension reads the first
// non-empty value of its JSON paths in the object, parsed once per record for
// all dimensions, and counts a value per object type.
type populationDistributionDimension struct {
	name       string
	expression string
	paths      []string
	// lower compares the values of a path dimension without regard to case,
	// as hashes are written in either.
	lower bool
	// scalarOnly leaves out an array or object at the path: a value a
	// predicate could not select.
	scalarOnly bool
	// artifact marks the four built-in path dimensions, which list their rare
	// values in dominant order.
	artifact bool
}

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
	{name: "path", paths: []string{"path", "image.path"}, artifact: true},
	{name: "sha256", paths: []string{"hashes.sha256", "image.hashes.sha256"}, lower: true, artifact: true},
	{name: "sha1", paths: []string{"hashes.sha1", "image.hashes.sha1"}, lower: true, artifact: true},
	{name: "md5", paths: []string{"hashes.md5", "image.hashes.md5"}, lower: true, artifact: true},
}

// populationColumnDimensions are the event columns that can be distributed
// besides the default dimensions.
var populationColumnDimensions = []populationDistributionDimension{
	{name: "level", expression: "NULLIF(TRIM(level), '')"},
	{name: "record_kind", expression: "NULLIF(TRIM(record_kind), '')"},
	{name: "object_id", expression: "NULLIF(TRIM(object_id), '')"},
}

// PopulationDistributionFields returns the names of the default dimensions
// and of the further columns a query can distribute, besides object.<path>
// fields.
func PopulationDistributionFields() (defaults, columns []string) {
	for _, dimension := range populationDistributionDimensions {
		defaults = append(defaults, dimension.name)
	}
	for _, dimension := range populationColumnDimensions {
		columns = append(columns, dimension.name)
	}
	return defaults, columns
}

// NormalizePopulationDistributionField returns the one spelling of a field to
// distribute: the name of a default dimension or of a further column in lower
// case, or an object.<path> field as NormalizePopulationExactField spells it.
func NormalizePopulationDistributionField(raw string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	for _, dimension := range slices.Concat(populationDistributionDimensions, populationColumnDimensions) {
		if dimension.name == lower {
			return lower, nil
		}
	}
	if !strings.HasPrefix(lower, "object.") {
		return "", errors.New("supported fields are the default dimensions, level, record_kind, object_id, or object.<key>[.<key>...]")
	}
	return NormalizePopulationExactField(raw)
}

// populationDimensionsFor returns the dimensions of fields in the order
// given, each once, or the default dimensions for none.
func populationDimensionsFor(fields []string) ([]populationDistributionDimension, error) {
	if len(fields) == 0 {
		return populationDistributionDimensions, nil
	}
	if len(fields) > MaxPopulationDistributionFields {
		return nil, fmt.Errorf("a population query distributes at most %d fields", MaxPopulationDistributionFields)
	}
	known := slices.Concat(populationDistributionDimensions, populationColumnDimensions)
	dimensions := make([]populationDistributionDimension, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, raw := range fields {
		name, err := NormalizePopulationDistributionField(raw)
		if err != nil {
			return nil, fmt.Errorf("unsupported population distribution field %q: %w", raw, err)
		}
		if _, duplicate := seen[name]; duplicate {
			continue
		}
		seen[name] = struct{}{}
		if index := slices.IndexFunc(known, func(dimension populationDistributionDimension) bool { return dimension.name == name }); index >= 0 {
			dimensions = append(dimensions, known[index])
			continue
		}
		dimensions = append(dimensions, populationDistributionDimension{name: name, paths: []string{strings.TrimPrefix(name, "object.")}, scalarOnly: true})
	}
	return dimensions, nil
}

// populationScoreBands is the output order of the score_band distribution,
// which has no rare values.
var populationScoreBands = []string{"unscored", "01-19", "20-39", "40-59", "60-79", "80-100", "over-100"}

// populationDimensionExpressions returns what a statement needs to compute
// dimensions per source record: the SQL expression of each dimension's value,
// the expression of the object type its values are counted under (” for a
// column dimension), and the select-list entry that extracts the JSON paths of
// all path dimensions with one parse of the object. The expressions read that
// entry, so they apply to a row of
//
//	SELECT *, <artifacts> FROM source_records
//
// A path is written into the statement, so it must be one that
// populationObjectPathPattern accepts.
func populationDimensionExpressions(dimensions []populationDistributionDimension) (expressions, objectTypes []string, artifacts string, err error) {
	var paths []string
	pathIndex := func(path string) (int, error) {
		if !populationObjectPathPattern.MatchString(path) {
			return 0, fmt.Errorf("unsupported population distribution path %q", path)
		}
		index := slices.Index(paths, path)
		if index < 0 {
			paths = append(paths, path)
			index = len(paths) - 1
		}
		return index + 1, nil // DuckDB lists start at 1
	}
	for _, dimension := range dimensions {
		expression, objectType := dimension.expression, "''"
		if len(dimension.paths) > 0 {
			objectType = "object_type"
			candidates := make([]string, 0, len(dimension.paths))
			for _, path := range dimension.paths {
				position, err := pathIndex(path)
				if err != nil {
					return nil, nil, "", err
				}
				candidate := fmt.Sprintf("NULLIF(TRIM(population_artifacts[%d]), '')", position)
				if dimension.scalarOnly {
					candidate = fmt.Sprintf("CASE WHEN population_artifact_types[%d] NOT IN ('ARRAY', 'OBJECT') THEN %s END", position, candidate)
				}
				candidates = append(candidates, candidate)
			}
			expression = "COALESCE(" + strings.Join(candidates, ", ") + ")"
			if len(candidates) == 1 {
				expression = candidates[0]
			}
			if dimension.lower {
				expression = "LOWER(" + expression + ")"
			}
		}
		expressions = append(expressions, expression)
		objectTypes = append(objectTypes, objectType)
	}
	artifacts = "NULL AS population_artifacts"
	if len(paths) > 0 {
		literals := make([]string, 0, len(paths))
		for _, path := range paths {
			literals = append(literals, "'$."+path+"'")
		}
		list := "[" + strings.Join(literals, ", ") + "]"
		artifacts = `CASE WHEN json_valid(raw_object) THEN json_extract_string(raw_object, ` + list + `) END AS population_artifacts`
		// Only a field the caller named needs the types: the built-in path
		// dimensions read paths that hold scalars.
		if slices.ContainsFunc(dimensions, func(dimension populationDistributionDimension) bool { return dimension.scalarOnly }) {
			artifacts += `,
					CASE WHEN json_valid(raw_object) THEN json_type(raw_object, ` + list + `) END AS population_artifact_types`
		}
	}
	return expressions, objectTypes, artifacts, nil
}

// loadPopulationDistributions computes every distribution in one statement:
// each source record contributes one value per dimension, and two rankings
// per dimension select the dominant values (most source records first) and
// the rare candidates (fewest source records and hosts first). Each
// distribution also reports how many distinct values the records have and how
// many records have one.
func (e *DuckDBEngine) loadPopulationDistributions(ctx context.Context, cte string, args []interface{}, argNum, limit int, dimensions []populationDistributionDimension) ([]PopulationDistribution, error) {
	expressions, objectTypes, artifacts, err := populationDimensionExpressions(dimensions)
	if err != nil {
		return nil, err
	}
	columns := make([]string, 0, len(dimensions))
	branches := make([]string, 0, len(dimensions))
	for index := range dimensions {
		columns = append(columns, fmt.Sprintf("%s AS value_%d", expressions[index], index))
		branches = append(branches, fmt.Sprintf(`SELECT %d AS dimension, value_%d AS value, %s AS object_type,
				population_hostname_key, population_detection_bearing, score
			FROM dimension_records`, index, index, objectTypes[index]))
	}
	// DuckDB inlines a CTE at every reference unless it is MATERIALIZED: the
	// dimensions share one scan of the events view and one JSON parse.
	query := cte + `,
		dimension_records AS MATERIALIZED (
			SELECT object_type, population_hostname_key, population_detection_bearing, score,
				` + strings.Join(columns, ",\n\t\t\t\t") + `
			FROM (
				SELECT *, ` + artifacts + `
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
				ROW_NUMBER() OVER (PARTITION BY dimension ORDER BY source_records ASC, affected_hosts ASC, max_score DESC, value, object_type) AS rare_rank,
				COUNT(*) OVER (PARTITION BY dimension) AS distinct_values,
				SUM(source_records) OVER (PARTITION BY dimension) AS records_with_value
			FROM dimension_counts
		)
		SELECT dimension, value, object_type, source_records, affected_hosts, detection_records, max_score,
			dominant_rank, rare_rank, distinct_values, records_with_value
		FROM ranked
		WHERE dominant_rank <= $` + fmt.Sprintf("%d", argNum) + ` OR rare_rank <= ($` + fmt.Sprintf("%d", argNum) + ` * 2) OR dimension = $` + fmt.Sprintf("%d", argNum+1) + `
		ORDER BY dimension, dominant_rank`
	scoreBand := slices.IndexFunc(dimensions, func(dimension populationDistributionDimension) bool { return dimension.name == "score_band" })
	queryArgs := append(append([]interface{}{}, args...), limit, scoreBand)
	rows, err := e.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rareCandidate struct {
		rank  int64
		value PopulationDistributionValue
	}
	type dimensionRows struct {
		dominant               []PopulationDistributionValue
		rare                   []rareCandidate
		distinct, recordsValue int64
	}
	byDimension := make([]dimensionRows, len(dimensions))
	for rows.Next() {
		var dimension int
		var value PopulationDistributionValue
		var dominantRank, rareRank, distinct, recordsValue int64
		if err := rows.Scan(&dimension, &value.Value, &value.ObjectType, &value.SourceRecords,
			&value.AffectedHosts, &value.DetectionBearingSourceRecords, &value.MaxScore, &dominantRank, &rareRank, &distinct, &recordsValue); err != nil {
			return nil, err
		}
		if dimension < 0 || dimension >= len(dimensions) {
			continue
		}
		collected := &byDimension[dimension]
		collected.distinct, collected.recordsValue = distinct, recordsValue
		if dimension == scoreBand || dominantRank <= int64(limit) {
			collected.dominant = append(collected.dominant, value)
		}
		if rareRank <= int64(limit)*2 {
			collected.rare = append(collected.rare, rareCandidate{rank: rareRank, value: value})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make([]PopulationDistribution, 0, len(dimensions))
	for index, dimension := range dimensions {
		collected := byDimension[index]
		values := collected.dominant
		distribution := PopulationDistribution{
			Dimension: dimension.name, CountBasis: "source_records",
			DistinctValues: collected.distinct, SourceRecordsWithValue: collected.recordsValue,
		}
		if dimension.name == "score_band" {
			sort.SliceStable(values, func(i, j int) bool {
				return slices.Index(populationScoreBands, values[i].Value) < slices.Index(populationScoreBands, values[j].Value)
			})
			if len(values) > limit {
				values = values[:limit]
			}
			distribution.Values = values
			result = append(result, distribution)
			continue
		}
		candidates := collected.rare
		if !dimension.artifact {
			// Dimensions list rare values by their rare rank. The four built-in
			// path dimensions have always listed their rare candidates in
			// dominant order, the order the rows arrive in.
			sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].rank < candidates[j].rank })
		}
		rare := make([]PopulationDistributionValue, 0, len(candidates))
		for _, candidate := range candidates {
			rare = append(rare, candidate.value)
		}
		distribution.Values = values
		distribution.RareValues = nonOverlappingPopulationValues(values, rare, limit)
		result = append(result, distribution)
	}
	return result, nil
}

// loadPopulationPresentFields reports which object fields the matching source
// records carry. It groups the records by the shape of their object, which
// json_structure gives as keys and value types without the values, and counts
// each field over the shapes: far fewer rows than records, and no value
// leaves the database.
func (e *DuckDBEngine) loadPopulationPresentFields(ctx context.Context, cte string, args []interface{}) (*PopulationPresentFields, error) {
	query := cte + fmt.Sprintf(`
		SELECT CAST(json_structure(raw_object) AS VARCHAR) AS shape, COUNT(*) AS source_records
		FROM source_records
		WHERE json_valid(COALESCE(raw_object, ''))
		GROUP BY shape
		ORDER BY source_records DESC, shape
		LIMIT %d`, maxPopulationObjectShapes+1)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type presence struct {
		records int64
		kinds   map[string]struct{}
	}
	fields := make(map[string]*presence)
	result := &PopulationPresentFields{Complete: true, Fields: []PopulationPresentField{}}
	shapes := 0
	for rows.Next() {
		var shape string
		var records int64
		if err := rows.Scan(&shape, &records); err != nil {
			return nil, err
		}
		if shapes++; shapes > maxPopulationObjectShapes {
			result.Complete = false
			break
		}
		result.SourceRecords += records
		var structure any
		if err := json.Unmarshal([]byte(shape), &structure); err != nil {
			continue
		}
		object, ok := structure.(map[string]any)
		if !ok {
			continue
		}
		collectPopulationObjectFields(object, "", 1, func(path, kind string) {
			field := fields[path]
			if field == nil {
				field = &presence{kinds: make(map[string]struct{}, 1)}
				fields[path] = field
			}
			field.records += records
			field.kinds[kind] = struct{}{}
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for path, field := range fields {
		kind := "mixed"
		if len(field.kinds) == 1 {
			for only := range field.kinds {
				kind = only
			}
		}
		result.Fields = append(result.Fields, PopulationPresentField{Field: "object." + path, Type: kind, SourceRecords: field.records})
	}
	sort.Slice(result.Fields, func(i, j int) bool {
		if result.Fields[i].SourceRecords != result.Fields[j].SourceRecords {
			return result.Fields[i].SourceRecords > result.Fields[j].SourceRecords
		}
		return result.Fields[i].Field < result.Fields[j].Field
	})
	result.Total = len(result.Fields)
	if len(result.Fields) > MaxPopulationPresentFields {
		result.Fields = result.Fields[:MaxPopulationPresentFields]
	}
	return result, nil
}

// populationSimpleKeyPattern is one key of an object.<path> field.
var populationSimpleKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// collectPopulationObjectFields reports every field of a json_structure
// object that an object.<path> field can name: keys of the simple form, down
// to maxPopulationObjectPathKeys keys. A nested object at the deepest level is
// reported as "object"; a key with a null value is not reported.
func collectPopulationObjectFields(object map[string]any, prefix string, depth int, report func(path, kind string)) {
	for key, value := range object {
		if !populationSimpleKeyPattern.MatchString(key) {
			continue
		}
		path := prefix + key
		switch typed := value.(type) {
		case map[string]any:
			if depth < maxPopulationObjectPathKeys {
				collectPopulationObjectFields(typed, path+".", depth+1, report)
			} else {
				report(path, "object")
			}
		case []any:
			report(path, "array")
		case string:
			switch upper := strings.ToUpper(typed); {
			case upper == "NULL":
			case upper == "VARCHAR" || upper == "UUID" || strings.HasPrefix(upper, "DATE") || strings.HasPrefix(upper, "TIME"):
				report(path, "string")
			case upper == "BOOLEAN":
				report(path, "boolean")
			case upper == "JSON":
				report(path, "mixed")
			default:
				report(path, "number")
			}
		}
	}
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
			Kind: status.kind, ServiceHostname: status.serviceHostname,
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
