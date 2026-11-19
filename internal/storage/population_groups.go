package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// MaxPopulationSamplesPerGroup bounds the samples of one sample group.
const MaxPopulationSamplesPerGroup = 5

// PopulationSampleGroup is one value of the field a query samples by, with
// the counts of its distribution value and its representative source records.
// Rare marks a group that is listed for being among the rarest values and is
// not among the dominant ones: the place to look for an outlier.
type PopulationSampleGroup struct {
	Value                         string                     `json:"value"`
	ObjectType                    string                     `json:"object_type,omitempty"`
	Rare                          bool                       `json:"rare"`
	SourceRecords                 int64                      `json:"source_records"`
	AffectedHosts                 int64                      `json:"affected_hosts"`
	DetectionBearingSourceRecords int64                      `json:"detection_bearing_source_records"`
	MaxScore                      float64                    `json:"max_score"`
	Samples                       []PopulationRepresentative `json:"samples"`
}

// PopulationSampleGroups holds representative source records per value of
// Field: for the dominant values and for the rare ones, so that a few samples
// show the usual pattern and each deviation from it, where a flat list of the
// highest-scoring records may show one pattern only. DistinctValues counts
// every value of the field, the listed groups and the others.
type PopulationSampleGroups struct {
	Field           string                  `json:"field"`
	DistinctValues  int64                   `json:"distinct_values"`
	SamplesPerGroup int                     `json:"samples_per_group"`
	Groups          []PopulationSampleGroup `json:"groups"`
}

// loadPopulationSampleGroups selects the groups as loadPopulationDistributions
// ranks the values of a dimension, the limit most frequent and the limit
// rarest, and for each the first samples in the order of the flat samples:
// detection-bearing records and higher scores first. The samples of a group
// come from different hosts where the group has several.
func (e *DuckDBEngine) loadPopulationSampleGroups(ctx context.Context, cte string, args []interface{}, argNum int, field string, limit, perGroup int, resolver *ScanStateResolver) (*PopulationSampleGroups, error) {
	dimensions, err := populationDimensionsFor([]string{field})
	if err != nil {
		return nil, err
	}
	if dimensions[0].name == "score_band" {
		return nil, fmt.Errorf("unsupported population sample field %q: score bands are ranges, not values", field)
	}
	expressions, objectTypes, artifacts, err := populationDimensionExpressions(dimensions)
	if err != nil {
		return nil, err
	}
	perGroup = boundedPopulationLimit(perGroup, 1, MaxPopulationSamplesPerGroup)
	query := cte + fmt.Sprintf(`,
		grouped AS MATERIALIZED (
			SELECT *, %s AS group_value, %s AS group_object_type
			FROM (SELECT *, %s FROM source_records)
		), group_counts AS (
			SELECT group_value, group_object_type,
				COUNT(*) AS group_records,
				COUNT(DISTINCT CASE WHEN population_hostname_key <> '' THEN population_hostname_key END) AS group_hosts,
				COUNT(*) FILTER (WHERE population_detection_bearing) AS group_detection_records,
				COALESCE(MAX(score), 0) AS group_max_score
			FROM grouped WHERE group_value IS NOT NULL
			GROUP BY group_value, group_object_type
		), ranked_groups AS (
			SELECT *,
				ROW_NUMBER() OVER (ORDER BY group_records DESC, group_max_score DESC, group_value, group_object_type) AS dominant_rank,
				ROW_NUMBER() OVER (ORDER BY group_records ASC, group_hosts ASC, group_max_score DESC, group_value, group_object_type) AS rare_rank,
				COUNT(*) OVER () AS distinct_values
			FROM group_counts
		), chosen AS (
			SELECT * FROM ranked_groups WHERE dominant_rank <= $%d OR rare_rank <= $%d
		), host_ranked AS (
			SELECT grouped.*, chosen.group_records, chosen.group_hosts, chosen.group_detection_records, chosen.group_max_score,
				chosen.dominant_rank, chosen.rare_rank, chosen.distinct_values,
				ROW_NUMBER() OVER (
					PARTITION BY grouped.group_value, grouped.group_object_type, grouped.population_hostname_key
					ORDER BY grouped.population_detection_bearing DESC, grouped.score DESC, grouped.population_source_record_key, grouped.event_id
				) AS host_rank
			FROM grouped JOIN chosen ON grouped.group_value = chosen.group_value AND grouped.group_object_type = chosen.group_object_type
		), sampled AS (
			SELECT *, ROW_NUMBER() OVER (
					PARTITION BY group_value, group_object_type
					ORDER BY host_rank, population_detection_bearing DESC, score DESC, population_source_record_key, event_id
				) AS sample_rank
			FROM host_ranked
		)
		SELECT group_value, group_object_type, group_records, group_hosts, group_detection_records, group_max_score,
			dominant_rank, rare_rank, distinct_values,
			event_id, object_id, hostname, scan_id, object_type, module, title, entity,
			score, population_detection_bearing, source_file, source_line, population_timeline_rows_for_source
		FROM sampled
		WHERE sample_rank <= $%d
		ORDER BY dominant_rank, sample_rank`, expressions[0], objectTypes[0], artifacts, argNum, argNum, argNum+1)
	rows, err := e.db.QueryContext(ctx, query, append(append([]interface{}{}, args...), limit, perGroup)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := &PopulationSampleGroups{Field: dimensions[0].name, SamplesPerGroup: perGroup, Groups: []PopulationSampleGroup{}}
	type rankedGroup struct {
		group    PopulationSampleGroup
		dominant int64
		rare     int64
	}
	var groups []rankedGroup
	for rows.Next() {
		var group PopulationSampleGroup
		var dominantRank, rareRank int64
		var sample PopulationRepresentative
		if err := rows.Scan(&group.Value, &group.ObjectType, &group.SourceRecords, &group.AffectedHosts,
			&group.DetectionBearingSourceRecords, &group.MaxScore, &dominantRank, &rareRank, &result.DistinctValues,
			&sample.EventID, &sample.ObjectID, &sample.Hostname, &sample.ScanID, &sample.ObjectType, &sample.Module,
			&sample.Title, &sample.Entity, &sample.Score, &sample.DetectionBearing, &sample.SourceFile, &sample.SourceLine,
			&sample.TimelineRowsForSource); err != nil {
			return nil, err
		}
		event := EventRow{Hostname: sample.Hostname, ScanID: sample.ScanID}
		resolver.EnrichEvent(&event)
		sample.ScanState = event.ScanState
		// The rows of a group arrive together, in dominant order.
		if len(groups) == 0 || groups[len(groups)-1].dominant != dominantRank {
			group.Rare = dominantRank > int64(limit)
			groups = append(groups, rankedGroup{group: group, dominant: dominantRank, rare: rareRank})
		}
		current := &groups[len(groups)-1].group
		current.Samples = append(current.Samples, sample)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The dominant groups first, the most frequent leading; then the rare
	// ones, the rarest leading.
	slices.SortStableFunc(groups, func(left, right rankedGroup) int {
		switch {
		case left.group.Rare != right.group.Rare:
			if left.group.Rare {
				return 1
			}
			return -1
		case left.group.Rare:
			return int(left.rare - right.rare)
		default:
			return int(left.dominant - right.dominant)
		}
	})
	for _, ranked := range groups {
		result.Groups = append(result.Groups, ranked.group)
	}
	return result, nil
}

// PopulationTimeBucket counts the matching timeline rows dated in one bucket.
// Start is the beginning of the bucket in UTC.
type PopulationTimeBucket struct {
	Start         time.Time `json:"start"`
	TimelineRows  int64     `json:"timeline_rows"`
	SourceRecords int64     `json:"source_records"`
	AffectedHosts int64     `json:"affected_hosts"`
	MaxScore      float64   `json:"max_score"`
}

// PopulationTimeHistogram says when the matching timeline rows are dated: by
// the time of the artifact or occurrence that a row stands for, not by the
// time a scan found it. Only buckets with rows are listed. UntimedRows counts
// the matching rows without a timeline time, which no bucket holds.
// RequestedBucket is set when the unit asked for would have made more than
// MaxPopulationTimeBuckets buckets and a coarser one was used.
type PopulationTimeHistogram struct {
	Bucket          string                 `json:"bucket"`
	RequestedBucket string                 `json:"requested_bucket,omitempty"`
	CountBasis      string                 `json:"count_basis"`
	From            *time.Time             `json:"from,omitempty"`
	To              *time.Time             `json:"to,omitempty"`
	TimedRows       int64                  `json:"timed_rows"`
	UntimedRows     int64                  `json:"untimed_rows"`
	Buckets         []PopulationTimeBucket `json:"buckets"`
}

// MaxPopulationTimeBuckets bounds the span of a histogram in buckets of the
// unit a caller asks for; a histogram without a requested unit spans at most
// defaultPopulationTimeBuckets.
const (
	MaxPopulationTimeBuckets     = 200
	defaultPopulationTimeBuckets = 60
)

// populationTimeUnits are the bucket units of a histogram, the finest first,
// with the longest duration of one bucket.
var populationTimeUnits = []struct {
	name     string
	duration time.Duration
}{
	{"hour", time.Hour},
	{"day", 24 * time.Hour},
	{"week", 7 * 24 * time.Hour},
	{"month", 31 * 24 * time.Hour},
	{"year", 366 * 24 * time.Hour},
}

// PopulationTimeBucketUnits returns the units a histogram can be asked for.
func PopulationTimeBucketUnits() []string {
	units := make([]string, 0, len(populationTimeUnits))
	for _, unit := range populationTimeUnits {
		units = append(units, unit.name)
	}
	return units
}

// populationTimeUnit returns the unit for a histogram over span: the
// requested one, or the next coarser one that spans at most
// MaxPopulationTimeBuckets buckets; without a request the finest one that
// spans at most defaultPopulationTimeBuckets. The coarsest unit is the
// fallback in both cases.
func populationTimeUnit(requested string, span time.Duration) (string, error) {
	first, limit := 0, defaultPopulationTimeBuckets
	if requested != "" {
		first = slices.IndexFunc(populationTimeUnits, func(unit struct {
			name     string
			duration time.Duration
		}) bool {
			return unit.name == requested
		})
		if first < 0 {
			return "", fmt.Errorf("unsupported population time bucket %q", requested)
		}
		limit = MaxPopulationTimeBuckets
	}
	for _, unit := range populationTimeUnits[first:] {
		if span/unit.duration < time.Duration(limit) {
			return unit.name, nil
		}
	}
	return populationTimeUnits[len(populationTimeUnits)-1].name, nil
}

func (e *DuckDBEngine) loadPopulationTimeHistogram(ctx context.Context, cte string, args []interface{}, argNum int, requested string) (*PopulationTimeHistogram, error) {
	result := &PopulationTimeHistogram{CountBasis: "timeline_rows", Buckets: []PopulationTimeBucket{}}
	var from, to sql.NullTime
	if err := e.db.QueryRowContext(ctx, cte+`
		SELECT MIN(CAST(ts AS TIMESTAMP)) FILTER (WHERE `+timedEventsPredicate+`),
			MAX(CAST(ts AS TIMESTAMP)) FILTER (WHERE `+timedEventsPredicate+`),
			COUNT(*) FILTER (WHERE `+timedEventsPredicate+`),
			COUNT(*) FILTER (WHERE NOT (`+timedEventsPredicate+`))
		FROM filtered_rows`, args...).Scan(&from, &to, &result.TimedRows, &result.UntimedRows); err != nil {
		return nil, err
	}
	var span time.Duration
	if from.Valid && to.Valid {
		start, end := from.Time.UTC(), to.Time.UTC()
		result.From, result.To = &start, &end
		span = end.Sub(start)
	}
	unit, err := populationTimeUnit(requested, span)
	if err != nil {
		return nil, err
	}
	result.Bucket = unit
	if requested != "" && requested != unit {
		result.RequestedBucket = requested
	}
	if result.TimedRows == 0 {
		return result, nil
	}
	rows, err := e.db.QueryContext(ctx, cte+fmt.Sprintf(`
		SELECT date_trunc($%d, CAST(ts AS TIMESTAMP)) AS bucket,
			COUNT(*),
			COUNT(DISTINCT population_source_record_key),
			COUNT(DISTINCT CASE WHEN population_hostname_key <> '' THEN population_hostname_key END),
			COALESCE(MAX(score), 0)
		FROM filtered_rows
		WHERE `+timedEventsPredicate+`
		GROUP BY bucket
		ORDER BY bucket`, argNum), append(append([]interface{}{}, args...), unit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket PopulationTimeBucket
		if err := rows.Scan(&bucket.Start, &bucket.TimelineRows, &bucket.SourceRecords, &bucket.AffectedHosts, &bucket.MaxScore); err != nil {
			return nil, err
		}
		bucket.Start = bucket.Start.UTC()
		result.Buckets = append(result.Buckets, bucket)
	}
	return result, rows.Err()
}

// PopulationHostCount is the source records of one host under one value, a
// module or a score band.
type PopulationHostCount struct {
	Value         string  `json:"value"`
	SourceRecords int64   `json:"source_records"`
	MaxScore      float64 `json:"max_score"`
}

// PopulationHostProfile is the compact picture of one host: its counts, its
// score bands in band order, and its modules, the one with the most source
// records first.
type PopulationHostProfile struct {
	Counts     PopulationMatchCounts
	ScoreBands []PopulationHostCount
	Modules    []PopulationHostCount
}

// ComparePopulationHostsWithLeaseContext profiles the hosts that filter
// selects, by Hostname or Hostnames, with one scan of their events. The result
// is keyed by the normalized hostname, lower case and trimmed; a host without
// events has no entry.
func (e *DuckDBEngine) ComparePopulationHostsWithLeaseContext(ctx context.Context, lease *QueryGenerationLease, filter EventsFilter) (map[string]*PopulationHostProfile, error) {
	if lease == nil || lease.gate != &e.gate {
		return nil, ErrPopulationLeaseRequired
	}
	var module, scoreBand string
	for _, dimension := range populationDistributionDimensions {
		switch dimension.name {
		case "module":
			module = dimension.expression
		case "score_band":
			scoreBand = dimension.expression
		}
	}
	cte, args, _ := populationFilteredCTE(filter, populationSelection{})
	rows, err := e.db.QueryContext(ctx, cte+`
		SELECT population_hostname_key, population_scan_key, `+module+` AS module, `+scoreBand+` AS score_band,
			COUNT(*), COUNT(*) FILTER (WHERE population_detection_bearing),
			SUM(population_timeline_rows_for_source), COALESCE(MAX(score), 0)
		FROM source_records
		WHERE population_hostname_key <> ''
		GROUP BY ALL`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type hostCounts struct {
		profile *PopulationHostProfile
		scans   map[string]struct{}
		modules map[string]*PopulationHostCount
		bands   map[string]*PopulationHostCount
	}
	hosts := make(map[string]*hostCounts)
	add := func(counts map[string]*PopulationHostCount, value string, records int64, maxScore float64) {
		count := counts[value]
		if count == nil {
			count = &PopulationHostCount{Value: value}
			counts[value] = count
		}
		count.SourceRecords += records
		count.MaxScore = max(count.MaxScore, maxScore)
	}
	for rows.Next() {
		var hostname, scan, moduleName, band string
		var records, detections, timelineRows int64
		var maxScore float64
		if err := rows.Scan(&hostname, &scan, &moduleName, &band, &records, &detections, &timelineRows, &maxScore); err != nil {
			return nil, err
		}
		host := hosts[hostname]
		if host == nil {
			host = &hostCounts{
				profile: &PopulationHostProfile{Counts: PopulationMatchCounts{AffectedHosts: 1}},
				scans:   make(map[string]struct{}), modules: make(map[string]*PopulationHostCount), bands: make(map[string]*PopulationHostCount),
			}
			hosts[hostname] = host
		}
		counts := &host.profile.Counts
		counts.SourceRecords += records
		counts.DetectionBearingSourceRecords += detections
		counts.TimelineRows += timelineRows
		counts.MaxScore = max(counts.MaxScore, maxScore)
		if scan != "" {
			host.scans[scan] = struct{}{}
		}
		add(host.modules, moduleName, records, maxScore)
		add(host.bands, band, records, maxScore)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make(map[string]*PopulationHostProfile, len(hosts))
	for hostname, host := range hosts {
		profile := host.profile
		profile.Counts.AffectedScans = int64(len(host.scans))
		for _, band := range populationScoreBands {
			if count := host.bands[band]; count != nil {
				profile.ScoreBands = append(profile.ScoreBands, *count)
			}
		}
		for _, count := range host.modules {
			profile.Modules = append(profile.Modules, *count)
		}
		slices.SortFunc(profile.Modules, func(left, right PopulationHostCount) int {
			switch {
			case left.SourceRecords != right.SourceRecords:
				return int(right.SourceRecords - left.SourceRecords)
			case left.MaxScore != right.MaxScore:
				if left.MaxScore > right.MaxScore {
					return -1
				}
				return 1
			case left.Value < right.Value:
				return -1
			case left.Value > right.Value:
				return 1
			}
			return 0
		})
		result[hostname] = profile
	}
	return result, nil
}

// PopulationConditionQuery is one condition of a batch count: the event
// filter and the predicates of a PopulationQuery.
type PopulationConditionQuery struct {
	Filter          EventsFilter
	ExactPredicates []PopulationExactPredicate
	Predicates      []PopulationPredicate
	ExcludeSearch   string
}

// PopulationConditionCount is the count of one condition of a batch: its
// matches over the whole case and per cohort.
type PopulationConditionCount struct {
	Matches PopulationMatchCounts
	Cohorts []PopulationCohort
}

// PopulationConditionCounts answers a batch count, one count per condition in
// the order given.
type PopulationConditionCounts struct {
	DataVersion uint64
	Counts      []PopulationConditionCount
	Warnings    []string
}

// CountPopulationConditionsWithLeaseContext counts several conditions with
// one pass over the events: every row is tested against each condition, and
// the rows that match any are grouped per condition, host and scan as
// AnalyzePopulationWithLeaseContext groups the rows of one condition. Each
// count equals the Matches and Cohorts of that analysis.
func (e *DuckDBEngine) CountPopulationConditionsWithLeaseContext(ctx context.Context, lease *QueryGenerationLease, conditions []PopulationConditionQuery, meta *timeline.IngestionMeta) (*PopulationConditionCounts, error) {
	if lease == nil || lease.gate != &e.gate {
		return nil, ErrPopulationLeaseRequired
	}
	result := &PopulationConditionCounts{
		DataVersion: lease.Generation(), Counts: make([]PopulationConditionCount, len(conditions)), Warnings: populationAnalysisWarnings(meta),
	}
	if len(conditions) == 0 {
		return result, nil
	}
	var args []interface{}
	argNum := 1
	tests := make([]string, len(conditions))
	for index, condition := range conditions {
		exact, err := normalizePopulationExactPredicates(condition.ExactPredicates)
		if err != nil {
			return nil, err
		}
		predicates, err := normalizePopulationPredicates(condition.Predicates)
		if err != nil {
			return nil, err
		}
		selection := populationSelection{exact: exact, predicates: predicates, excludeSearch: strings.TrimSpace(condition.ExcludeSearch)}
		var clauses string
		clauses, args, argNum = appendPopulationConditionClauses("", args, argNum, condition.Filter, selection)
		tests[index] = fmt.Sprintf("CASE WHEN (TRUE%s) THEN %d END", clauses, index)
	}
	// The source-record key hashes the raw record, so it is computed only for
	// the rows that match a condition.
	rows, err := e.db.QueryContext(ctx, `
		WITH tagged AS (
			SELECT *, list_filter([`+strings.Join(tests, ",\n\t\t\t\t")+`], matched -> matched IS NOT NULL) AS population_conditions
			FROM events
		), matched AS (
			SELECT unnest(population_conditions) AS population_condition, hostname, score,
				`+scanIdentityHostnameSQL+` AS population_hostname_key,
				`+scanIdentityScanIDSQL+` AS population_scan_key,
				`+populationSourceRecordKeyExpression+` AS population_source_record_key,
				`+detectionBearingPredicate+` AS population_detection_bearing
			FROM tagged
			WHERE len(population_conditions) > 0
		)
		SELECT population_condition, population_hostname_key, MIN(hostname), population_scan_key,
			COUNT(*), COUNT(DISTINCT population_source_record_key),
			COUNT(DISTINCT population_source_record_key) FILTER (WHERE population_detection_bearing),
			MAX(score)
		FROM matched
		GROUP BY population_condition, population_hostname_key, population_scan_key
		ORDER BY population_condition, population_hostname_key, population_scan_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make([][]populationScanMatch, len(conditions))
	for rows.Next() {
		var index int
		var match populationScanMatch
		var maxScore sql.NullFloat64
		if err := rows.Scan(&index, &match.hostnameKey, &match.hostname, &match.scanID,
			&match.counts.TimelineRows, &match.counts.SourceRecords,
			&match.counts.DetectionBearingSourceRecords, &maxScore); err != nil {
			return nil, err
		}
		if index < 0 || index >= len(conditions) {
			continue
		}
		match.counts.MaxScore, match.scored = maxScore.Float64, maxScore.Valid
		if match.hostnameKey != "" {
			match.counts.AffectedHosts = 1
		}
		if match.hostnameKey != "" && match.scanID != "" {
			match.counts.AffectedScans = 1
		}
		matches[index] = append(matches[index], match)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	scans := ListPopulationScans(meta)
	if len(scans) == 0 {
		result.Warnings = append(result.Warnings, noPopulationMetadataWarning)
	}
	for index := range conditions {
		result.Counts[index].Matches, _ = populationTotalsFromScanMatches(matches[index])
		result.Counts[index].Cohorts = buildPopulationCohorts(scans, matches[index])
	}
	return result, nil
}
