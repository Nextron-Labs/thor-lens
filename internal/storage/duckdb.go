package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	eventtypes "github.com/NextronSystems/thor-lens/internal/types"
	_ "github.com/marcboeker/go-duckdb"
)

// EventRow represents an event from query results
type EventRow struct {
	EventID       string     `json:"event_id"`
	ObjectID      string     `json:"object_id"`
	Ts            time.Time  `json:"ts"`
	TsPrecision   string     `json:"ts_precision"`
	TimeKind      string     `json:"time_kind"`
	ObservedAt    *time.Time `json:"observed_at,omitempty"`
	TimeBasis     string     `json:"time_basis,omitempty"`
	ObjectType    string     `json:"object_type"`
	Title         string     `json:"title"`
	Entity        string     `json:"entity"`
	StoredEntity  string     `json:"-"`
	RawObject     string     `json:"raw_object,omitempty"`
	RawReasons    string     `json:"raw_reasons,omitempty"`
	RawReferences string     `json:"raw_references,omitempty"`
	RawRecord     string     `json:"raw_record,omitempty"`
	Score         float64    `json:"score"`
	// ThorScore is the score THOR gave the event, set in an event detail
	// whose score is another one because a reason of it is muted.
	ThorScore              *float64   `json:"thor_score,omitempty"`
	Hostname               string     `json:"hostname,omitempty"`
	Level                  string     `json:"level,omitempty"`
	Module                 string     `json:"module,omitempty"`
	ScanID                 string     `json:"scan_id,omitempty"`
	RecordKind             string     `json:"record_kind,omitempty"`
	SourceFile             string     `json:"source_file,omitempty"`
	SourceLine             int64      `json:"source_line,omitempty"`
	ScanState              string     `json:"scan_state,omitempty"`
	ScanCompletionEvidence string     `json:"scan_completion_evidence,omitempty"`
	ScanCoverage           string     `json:"scan_coverage,omitempty"`
	ScanPopulationEligible *bool      `json:"scan_population_eligible,omitempty"`
	ScanFirstReceivedAt    *time.Time `json:"scan_first_received_at,omitempty"`
	ScanLastReceivedAt     *time.Time `json:"scan_last_received_at,omitempty"`

	// Merged from annotations
	Tags               []string         `json:"tags,omitempty"`
	TagDetails         []Tag            `json:"tag_details,omitempty"`
	Bookmarked         bool             `json:"bookmarked,omitempty"`
	BookmarkCategories []string         `json:"bookmark_categories,omitempty"`
	Bookmarks          []Bookmark       `json:"bookmarks,omitempty"`
	CommentCount       int              `json:"comment_count,omitempty"`
	Comments           []Comment        `json:"comments,omitempty"`
	CaseDisposition    *CaseDisposition `json:"case_disposition,omitempty"`
	CaseLane           string           `json:"case_lane,omitempty"`
	CaseLaneReason     string           `json:"case_lane_reason,omitempty"`
	AIAssessments      []AIAssessment   `json:"ai_assessments,omitempty"`
}

// Bucket represents a time-bucket aggregation result
type Bucket struct {
	Bucket         string           `json:"bucket"`
	Count          int64            `json:"count"`
	MaxScore       float64          `json:"max_score"`
	HostnameCounts map[string]int64 `json:"hostname_counts,omitempty"`
	// LatestTs is the latest timestamp inside the bucket after the filters.
	LatestTs time.Time `json:"latest_ts"`
}

// BucketByType represents a time-bucket with per-type counts for stacked histogram
type BucketByType struct {
	Bucket         string           `json:"bucket"`
	TypeCounts     map[string]int64 `json:"type_counts"`
	HostnameCounts map[string]int64 `json:"hostname_counts,omitempty"`
	Total          int64            `json:"total"`
	MaxScore       float64          `json:"max_score"`
	// LatestTs is the latest timestamp inside the bucket after the filters.
	LatestTs time.Time `json:"latest_ts"`
}

// ScoreBucket represents a time-bucket with aggregated score
type ScoreBucket struct {
	Bucket         string           `json:"bucket"`
	MaxScore       float64          `json:"max_score"`
	SumScore       float64          `json:"sum_score"`
	Count          int64            `json:"count"`
	HostnameCounts map[string]int64 `json:"hostname_counts,omitempty"`
	// LatestTs is the latest timestamp inside the bucket after the filters.
	LatestTs time.Time `json:"latest_ts"`
}

// ColumnInfo describes a column exposed by the normalized events view.
type ColumnInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// EntityCount describes a frequently occurring entity.
type EntityCount struct {
	Entity     string  `json:"entity"`
	ObjectType string  `json:"object_type"`
	Count      int64   `json:"count"`
	MaxScore   float64 `json:"max_score"`
	FirstSeen  string  `json:"first_seen"`
	LastSeen   string  `json:"last_seen"`
}

// DefaultMinDate is the lower bound of the web UI's histograms when a request
// sends no min_date. The bucket queries apply only the bounds of their filter.
const DefaultMinDate = "2000-01-01T00:00:00Z"

const timedEventsPredicate = "NOT (COALESCE(time_kind, '') = 'UNTIMED' OR COALESCE(ts_precision, '') = 'none')"

// detectionBearingPredicate accepts non-empty JSON arrays and objects only.
// This avoids treating textual placeholders such as null, [], {}, whitespace,
// or malformed JSON as detection reasons.
const detectionBearingPredicate = `(CASE
	WHEN LOWER(COALESCE(record_kind, '')) = 'diagnostic' THEN FALSE
	WHEN TRIM(COALESCE(raw_reasons, '')) = '' OR NOT json_valid(raw_reasons) THEN FALSE
	WHEN json_type(raw_reasons) = 'ARRAY' THEN COALESCE(json_array_length(raw_reasons), 0) > 0
	WHEN json_type(raw_reasons) = 'OBJECT' THEN COALESCE(array_length(json_keys(raw_reasons)), 0) > 0
	ELSE FALSE
END)`

var entityRegistry = eventtypes.NewRegistry()

func canonicalEntity(storedEntity, objectType, rawObject, rawReasons string) string {
	if strings.TrimSpace(rawObject) != "" {
		handler := entityRegistry.Get(objectType)
		object := eventtypes.NewObject(json.RawMessage(rawObject))
		derived := handler.ExtractEntity(object)
		if reasonAware, ok := handler.(eventtypes.ReasonAwareTypeHandler); ok {
			derived = reasonAware.ExtractEntityWithReasons(object, json.RawMessage(rawReasons))
		}
		if strings.TrimSpace(derived) != "" {
			return derived
		}
	}
	return storedEntity
}

// DuckDBEngine provides query capabilities over Parquet files
type DuckDBEngine struct {
	db      *sql.DB
	caseDir string
	gate    queryGenerationGate

	scanEvidence    populationScanEvidenceCache
	systemTreeExtra systemTreeExtraCache
	ruleTables      ruleTablesCache
}

var ErrQueryGenerationChanged = errors.New("query generation changed")

type queryGenerationGate struct {
	mu         sync.RWMutex
	generation uint64
	// mutes counts the generations a change of the muted reasons published:
	// they change scores, not the evidence (see dataGeneration).
	mutes uint64
}

// QueryGenerationLease pins one complete API request or MCP tool call to a
// publication generation. Acquired leases must be released when the request
// completes; publication callbacks borrow a lease owned by the commit operation.
//
// A lease is a read lock: a publication waits for every lease, and every
// lease acquired after a waiting publication waits for it. Hold one only while
// querying, never while waiting for a client, such as reading its request
// body or writing its answer; the case API reads the body before and sends
// the answer after its lease (server.APIHandler.WithQuerySnapshot).
type QueryGenerationLease struct {
	gate       *queryGenerationGate
	generation uint64
	release    func()
	once       sync.Once

	// publication marks the lease a publication callback borrows. The
	// callback may already have changed the evidence that generation names.
	publication bool
}

func (lease *QueryGenerationLease) Generation() uint64 {
	if lease == nil {
		return 0
	}
	return lease.generation
}

func (lease *QueryGenerationLease) Release() {
	if lease == nil || lease.release == nil {
		return
	}
	lease.once.Do(lease.release)
}

// NewDuckDBEngine creates a new DuckDB query engine with the default options.
func NewDuckDBEngine(caseDir string) (*DuckDBEngine, error) {
	return NewDuckDBEngineWithOptions(caseDir, DuckDBOptions{})
}

// NewDuckDBEngineWithOptions creates a DuckDB query engine with options.
func NewDuckDBEngineWithOptions(caseDir string, options DuckDBOptions) (*DuckDBEngine, error) {
	dsn, err := duckDBDSN(options)
	if err != nil {
		return nil, err
	}
	// Open in-memory DuckDB
	db, err := sql.Open("duckdb", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open DuckDB: %w", err)
	}

	engine := &DuckDBEngine{
		db:      db,
		caseDir: caseDir,
	}
	engine.gate.generation = 1

	// Create view over Parquet files
	if err := engine.createView(); err != nil {
		db.Close()
		return nil, err
	}

	return engine, nil
}

// AcquireQueryGeneration prevents a live publication from becoming visible in
// the middle of a multi-statement request. expected=0 accepts the current
// generation; a non-zero mismatch is reported while still under the gate.
func (e *DuckDBEngine) AcquireQueryGeneration(expected uint64) (*QueryGenerationLease, error) {
	e.gate.mu.RLock()
	generation := e.gate.generation
	if expected != 0 && expected != generation {
		e.gate.mu.RUnlock()
		return nil, fmt.Errorf("%w: requested %d, current %d", ErrQueryGenerationChanged, expected, generation)
	}
	return &QueryGenerationLease{gate: &e.gate, generation: generation, release: e.gate.mu.RUnlock}, nil
}

// CommitQueryGeneration serializes an atomic evidence/meta publication against
// all leased readers and advances the visible generation only after success.
func (e *DuckDBEngine) CommitQueryGeneration(update func() error) (uint64, error) {
	return e.CommitQueryGenerationWithLease(func(_ *QueryGenerationLease) error {
		if update != nil {
			return update()
		}
		return nil
	})
}

// CommitQueryGenerationWithLease also lets a publication validate evidence
// references after all API/MCP readers and writers have drained. The callback
// borrows a lease under the exclusive lock: use WithLease query methods instead
// of acquiring a nested read lock. The lease is valid only during the callback;
// Release is a no-op because this method owns its lifetime.
func (e *DuckDBEngine) CommitQueryGenerationWithLease(update func(*QueryGenerationLease) error) (uint64, error) {
	e.gate.mu.Lock()
	defer e.gate.mu.Unlock()
	if update != nil {
		lease := &QueryGenerationLease{gate: &e.gate, generation: e.gate.generation, publication: true}
		if err := update(lease); err != nil {
			return e.gate.generation, err
		}
	}
	e.gate.generation++
	return e.gate.generation, nil
}

func (e *DuckDBEngine) CurrentQueryGeneration() uint64 {
	e.gate.mu.RLock()
	defer e.gate.mu.RUnlock()
	return e.gate.generation
}

// dataGeneration counts the publications that changed the evidence: the
// query generation without those of the muted reasons. What is built from
// the evidence alone, and not from the scores, stays valid while it is the
// same.
func (e *DuckDBEngine) dataGeneration() uint64 {
	e.gate.mu.RLock()
	defer e.gate.mu.RUnlock()
	return e.gate.generation - e.gate.mutes
}

// literalFilePattern returns path as a DuckDB file pattern that matches only
// path itself: each pattern character becomes a set holding just that
// character. DuckDB's patterns know *, ? and [...] sets (with ! for "not");
// ] alone and braces are plain characters.
func literalFilePattern(path string) string {
	var pattern strings.Builder
	for _, character := range path {
		switch character {
		case '*', '?', '[':
			pattern.WriteByte('[')
			pattern.WriteRune(character)
			pattern.WriteByte(']')
		default:
			pattern.WriteRune(character)
		}
	}
	return pattern.String()
}

// createView creates a view over the Parquet files. DuckDB expands the file
// pattern for every query, so the view also reads the parts that a live
// publication adds later. The case path is a literal part of that pattern: a
// case named demo[1] would otherwise read the case demo1. A path with a folder
// that DuckDB would read as a column is refused (checkPartitionFolders).
func (e *DuckDBEngine) createView() error {
	eventsDir := filepath.Join(e.caseDir, "events")
	eventsPath := literalFilePattern(eventsDir) + string(filepath.Separator) + filepath.Join("**", "*.parquet")
	eventsPath = strings.ReplaceAll(eventsPath, "'", "''")
	if err := e.checkPartitionFolders(eventsDir, eventsPath); err != nil {
		return err
	}

	// Inspect the physical schema before binding the normalized view. Cases are
	// immutable, but older imports legitimately lack columns introduced by
	// newer THOR Lens versions. union_by_name also permits an interrupted-era
	// case containing compatible files from more than one schema generation.
	inspectQuery := fmt.Sprintf(
		"SELECT * FROM read_parquet('%s', hive_partitioning=true, union_by_name=true) LIMIT 0",
		eventsPath,
	)
	rows, err := e.db.Query(inspectQuery)
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if err != nil {
		_ = rows.Close()
		return err
	}
	columnTypes, err := rows.ColumnTypes()
	_ = rows.Close()
	if err != nil {
		return err
	}
	available := make(map[string]struct{}, len(columns))
	physicalTypes := make(map[string]string, len(columns))
	for index, column := range columns {
		available[strings.ToLower(column)] = struct{}{}
		if index < len(columnTypes) {
			physicalTypes[strings.ToLower(column)] = strings.ToUpper(columnTypes[index].DatabaseTypeName())
		}
	}
	hasColumn := func(name string) bool {
		_, ok := available[strings.ToLower(name)]
		return ok
	}
	optionalString := func(name string) string {
		if hasColumn(name) {
			return fmt.Sprintf("COALESCE(\"%s\", '') AS \"%s\"", name, name)
		}
		return fmt.Sprintf("CAST('' AS VARCHAR) AS \"%s\"", name)
	}
	optionalTimestamp := func(name string) string {
		if hasColumn(name) {
			// Older Arrow writers stored UTC timestamps as TIMESTAMP WITH TIME
			// ZONE. Preserve that schema's microsecond range after converting it to
			// an equivalent UTC wall-clock timestamp: legacy cases can contain real
			// or sentinel dates before TIMESTAMP_NS begins in 1677. Current Parquet
			// files remain TIMESTAMP_NS and retain their nanosecond precision.
			physicalType := physicalTypes[strings.ToLower(name)]
			if strings.Contains(physicalType, "WITH TIME ZONE") || strings.Contains(physicalType, "TIMESTAMPTZ") {
				return fmt.Sprintf("CAST(\"%s\" AS TIMESTAMP) AS \"%s\"", name, name)
			}
			return fmt.Sprintf("CAST(\"%s\" AS TIMESTAMP_NS) AS \"%s\"", name, name)
		}
		return fmt.Sprintf("CAST(NULL AS TIMESTAMP_NS) AS \"%s\"", name)
	}
	optionalInt64 := func(name string) string {
		if hasColumn(name) {
			return fmt.Sprintf("COALESCE(CAST(\"%s\" AS BIGINT), 0) AS \"%s\"", name, name)
		}
		return fmt.Sprintf("CAST(0 AS BIGINT) AS \"%s\"", name)
	}

	// The view reads the muted reasons of the case (SetMutedReasons). A case
	// from before reasons were stored has nothing to mute.
	if _, err := e.db.Exec(mutedReasonMacrosSQL); err != nil {
		return fmt.Errorf("prepare the muted reasons: %w", err)
	}
	scoreSQL := "CAST(score AS DOUBLE)"
	if hasColumn("raw_reasons") {
		hostSQL := "''"
		if hasColumn("hostname") {
			hostSQL = `lens_host_key("hostname")`
		}
		scoreSQL = mutedScoreSQL(hostSQL)
	}
	query := fmt.Sprintf(`
		CREATE OR REPLACE VIEW events AS
		SELECT event_id, object_id, %s, ts_precision, time_kind, object_type,
		       title, entity, raw_object, %s, %s,
		       %s,
		       `+scoreSQL+` AS score,
		       CAST(score AS DOUBLE) AS thor_score,
		       %s,
		       %s,
		       %s,
		       %s,
		       %s,
		       %s,
		       %s,
		       %s,
		       %s,
		       CAST("month" AS DATE) AS event_month
		FROM read_parquet('%s', hive_partitioning=true, union_by_name=true), `+mutedReasonsFromSQL+`
	`, optionalTimestamp("ts"), optionalString("raw_reasons"), optionalString("raw_references"),
		optionalString("raw_record"), optionalString("hostname"), optionalString("level"),
		optionalTimestamp("observed_at"), optionalString("time_basis"), optionalString("module"),
		optionalString("scan_id"), optionalString("record_kind"), optionalString("source_file"),
		optionalInt64("source_line"), eventsPath)

	_, err = e.db.Exec(query)
	return err
}

// GetSchemaContext returns the normalized events view schema and stops when
// its request context is cancelled.
func (e *DuckDBEngine) GetSchemaContext(ctx context.Context) ([]ColumnInfo, error) {
	rows, err := e.db.QueryContext(ctx, "PRAGMA table_info('events')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var columns []ColumnInfo
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull bool
		var defaultValue sql.NullString
		var pk bool
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, ColumnInfo{Name: name, Type: columnType})
	}

	return columns, rows.Err()
}

// GetTopEntitiesContext returns the most common non-empty entities with
// optional filters, leaving out the rows that match one of exclusionPatterns,
// and stops when its request context is cancelled. Entities that tie on count
// and maximum score follow in entity and object type order.
func (e *DuckDBEngine) GetTopEntitiesContext(ctx context.Context, objectType string, minScore float64, limit int, exclusionPatterns []string) ([]EntityCount, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 200 {
		limit = 200
	}

	query := `
		SELECT entity, object_type, COUNT(*) as count, MAX(score) as max_score,
		       MIN(ts) as first_seen, MAX(ts) as last_seen
		FROM events
		WHERE entity <> ''
	`
	args := []interface{}{}
	argNum := 1

	if objectType != "" {
		query += fmt.Sprintf(" AND object_type = $%d", argNum)
		args = append(args, objectType)
		argNum++
	}
	if minScore > 0 {
		query += fmt.Sprintf(" AND score >= $%d", argNum)
		args = append(args, minScore)
		argNum++
	}
	query, args, argNum = appendExclusionFilter(query, args, argNum, exclusionPatterns)

	query += fmt.Sprintf(`
		GROUP BY entity, object_type
		ORDER BY count DESC, max_score DESC, entity, object_type
		LIMIT $%d
	`, argNum)
	args = append(args, limit)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entities []EntityCount
	for rows.Next() {
		var ec EntityCount
		var firstSeen, lastSeen time.Time
		if err := rows.Scan(&ec.Entity, &ec.ObjectType, &ec.Count, &ec.MaxScore, &firstSeen, &lastSeen); err != nil {
			return nil, err
		}
		ec.FirstSeen = firstSeen.Format(time.RFC3339)
		ec.LastSeen = lastSeen.Format(time.RFC3339)
		entities = append(entities, ec)
	}

	return entities, rows.Err()
}

// GetObjectTypeCountsContext returns counts by object type, leaving out the
// rows that match one of exclusionPatterns, and stops when its request context
// is cancelled. It groups the types as the object type filter compares them
// (see objectTypeCountsSQL).
func (e *DuckDBEngine) GetObjectTypeCountsContext(ctx context.Context, exclusionPatterns []string) (map[string]int64, error) {
	return e.GetObjectTypeCountsInWindowContext(ctx, "", "", exclusionPatterns)
}

// GetObjectTypeCountsInWindowContext is GetObjectTypeCountsContext in the
// date window from minDate to maxDate (see countScope).
func (e *DuckDBEngine) GetObjectTypeCountsInWindowContext(ctx context.Context, minDate, maxDate string, exclusionPatterns []string) (map[string]int64, error) {
	where, args := countScope("WHERE TRUE", minDate, maxDate, exclusionPatterns)
	rows, err := e.db.QueryContext(ctx, objectTypeCountsSQL("events", where)+`
		ORDER BY count DESC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int64)
	for rows.Next() {
		var objectType string
		var count int64
		if err := rows.Scan(&objectType, &count); err != nil {
			return nil, err
		}
		counts[objectType] = count
	}

	return counts, rows.Err()
}

// GetTimeKindCountsContext returns counts by time_kind, leaving out the rows
// that match one of exclusionPatterns, and stops when its request context is
// cancelled.
func (e *DuckDBEngine) GetTimeKindCountsContext(ctx context.Context, exclusionPatterns []string) (map[string]int64, error) {
	return e.GetTimeKindCountsInWindowContext(ctx, "", "", exclusionPatterns)
}

// GetTimeKindCountsInWindowContext is GetTimeKindCountsContext in the date
// window from minDate to maxDate (see countScope).
func (e *DuckDBEngine) GetTimeKindCountsInWindowContext(ctx context.Context, minDate, maxDate string, exclusionPatterns []string) (map[string]int64, error) {
	query, args := countScope(`
		SELECT COALESCE(time_kind, '') as time_kind, COUNT(*) as count
		FROM events
		WHERE TRUE`, minDate, maxDate, exclusionPatterns)
	rows, err := e.db.QueryContext(ctx, query+`
		GROUP BY time_kind
		ORDER BY count DESC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int64)
	for rows.Next() {
		var timeKind string
		var count int64
		if err := rows.Scan(&timeKind, &count); err != nil {
			return nil, err
		}
		if timeKind == "" {
			timeKind = "(empty)"
		}
		counts[timeKind] = count
	}

	return counts, rows.Err()
}

// FilteredCountsResult contains counts filtered by time range
type FilteredCountsResult struct {
	ObjectTypes map[string]int64 `json:"object_types"`
	TimeKinds   map[string]int64 `json:"time_kinds"`
	TimeBases   map[string]int64 `json:"time_bases"`
	RecordKinds map[string]int64 `json:"record_kinds"`
	Hostnames   map[string]int64 `json:"hostnames"`
	ScanStates  map[string]int64 `json:"scan_states"`
}

// countScope appends to query, which ends in a WHERE clause, the scope of a
// count over the whole case: every untimed row and the timed rows dated from
// minDate to maxDate, each open when empty, that none of exclusionPatterns
// hides. The web UI's facet counts have this scope without a time range.
func countScope(query, minDate, maxDate string, exclusionPatterns []string) (string, []interface{}) {
	query, args, argNum := appendConfiguredTimeBounds(query, nil, 1, minDate, maxDate, true)
	query, args, _ = appendExclusionFilter(query, args, argNum, exclusionPatterns)
	return query, args
}

func appendConfiguredTimeBounds(query string, args []interface{}, argNum int, minDate, maxDate string, includeUntimed bool) (string, []interface{}, int) {
	if minDate == "" && maxDate == "" {
		return query, args, argNum
	}
	if includeUntimed {
		query += " AND ((event_month = DATE '1970-01-01' AND NOT (" +
			timedEventsPredicate + ")) OR (" + timedEventsPredicate
	}
	if minDate != "" {
		query += fmt.Sprintf(
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP_NS)",
			argNum, argNum,
		)
		args = append(args, minDate)
		argNum++
	}
	if maxDate != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP_NS)",
			argNum, argNum,
		)
		args = append(args, maxDate)
		argNum++
	}
	if includeUntimed {
		query += "))"
	}
	return query, args, argNum
}

func appendExplicitTimeBounds(query string, args []interface{}, argNum int, from, to string, includeUntimed bool) (string, []interface{}, int) {
	if from == "" && to == "" {
		return query, args, argNum
	}
	if includeUntimed {
		query += " AND (NOT (" + timedEventsPredicate + ") OR (" + timedEventsPredicate
	} else {
		query += " AND " + timedEventsPredicate
	}
	if from != "" {
		query += fmt.Sprintf(
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP_NS)",
			argNum, argNum,
		)
		args = append(args, from)
		argNum++
	}
	if to != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP_NS)",
			argNum, argNum,
		)
		args = append(args, to)
		argNum++
	}
	if includeUntimed {
		query += "))"
	}
	return query, args, argNum
}

// GetFilteredCounts returns object type and time kind counts filtered by time range.
func (e *DuckDBEngine) GetFilteredCounts(from, to, minDate, maxDate string) (*FilteredCountsResult, error) {
	return e.GetFilteredCountsWithFilter(EventsFilter{
		From:    from,
		To:      to,
		MinDate: minDate,
		MaxDate: maxDate,
	})
}

// GetFilteredCountsForEventIDs returns filtered counts restricted to the supplied events.
func (e *DuckDBEngine) GetFilteredCountsForEventIDs(from, to, minDate, maxDate string, eventIDs []string) (*FilteredCountsResult, error) {
	return e.GetFilteredCountsWithFilter(EventsFilter{
		From:     from,
		To:       to,
		MinDate:  minDate,
		MaxDate:  maxDate,
		EventIDs: eventIDs,
	})
}

// GetFilteredCountsWithFilter returns facet counts for the active event filter context.
func (e *DuckDBEngine) GetFilteredCountsWithFilter(f EventsFilter) (*FilteredCountsResult, error) {
	return e.GetFilteredCountsWithFilterContext(context.Background(), f)
}

// GetFilteredCountsWithFilterContext returns facet counts and cancels the
// underlying DuckDB scan when the caller no longer needs the result.
func (e *DuckDBEngine) GetFilteredCountsWithFilterContext(ctx context.Context, f EventsFilter) (*FilteredCountsResult, error) {
	// Build the shared scope once. Facet dimensions are applied separately below
	// so each facet can omit its own active selection while honoring the other
	// dimensions.
	whereClause := "WHERE 1=1"
	args := []interface{}{}
	argNum := 1

	whereClause, args, argNum = appendConfiguredTimeBounds(
		whereClause, args, argNum, f.MinDate, f.MaxDate, f.IncludeUntimed,
	)
	whereClause, args, argNum = appendExplicitTimeBounds(whereClause, args, argNum, f.From, f.To, f.IncludeUntimedInRange)
	sharedFilter := f
	sharedFilter.ObjectType = ""
	sharedFilter.ObjectTypes = nil
	sharedFilter.TimeKinds = nil
	sharedFilter.TimeBases = nil
	sharedFilter.RecordKinds = nil
	sharedFilter.Hostname = ""
	sharedFilter.Hostnames = nil
	sharedFilter.Scan = nil
	whereClause, args, argNum = appendNonTemporalEventFilters(whereClause, args, argNum, sharedFilter)

	objectTypeWhere, args, argNum := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetObjectType)
	timeKindWhere, args, argNum := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetTimeKind)
	timeBasisWhere, args, argNum := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetTimeBasis)
	recordKindWhere, args, argNum := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetRecordKind)
	hostnameWhere, args, argNum := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetHostname)
	scanStateWhere, args, _ := appendFacetEventFilters("WHERE 1=1", args, argNum, f, eventFacetScanState)
	scanStates := scanStatesByIdentity(f.Scan)

	result := &FilteredCountsResult{
		ObjectTypes: make(map[string]int64),
		TimeKinds:   make(map[string]int64),
		TimeBases:   make(map[string]int64),
		RecordKinds: make(map[string]int64),
		Hostnames:   make(map[string]int64),
		ScanStates:  make(map[string]int64),
	}

	// The materialized CTE keeps the expensive shared Parquet scope to one scan.
	// Each UNION arm then applies every facet dimension except the one it counts,
	// preserving alternative choices for multi-select controls. The scan-state
	// arm counts events per scan identity, and the loop below adds them up by
	// the state meta.json gives that identity: a SQL expression would compare
	// every event with every known scan.
	query := fmt.Sprintf(`
		WITH scoped_events AS MATERIALIZED (
			SELECT object_type,
			       COALESCE(time_kind, '') AS time_kind,
			       COALESCE(time_basis, '') AS time_basis,
			       COALESCE(record_kind, '') AS record_kind,
			       COALESCE(hostname, '') AS hostname,
			       COALESCE(scan_id, '') AS scan_id
			FROM events
			%s
		), facet_counts AS (
			SELECT 'object_types' AS facet, value, '' AS identity_scan_id, count
			FROM (%s)
			UNION ALL
			SELECT 'time_kinds' AS facet, time_kind AS value, '' AS identity_scan_id, COUNT(*) AS count
			FROM scoped_events %s GROUP BY time_kind
			UNION ALL
			SELECT 'time_bases' AS facet, time_basis AS value, '' AS identity_scan_id, COUNT(*) AS count
			FROM scoped_events %s GROUP BY time_basis
			UNION ALL
			SELECT 'record_kinds' AS facet, record_kind AS value, '' AS identity_scan_id, COUNT(*) AS count
			FROM scoped_events %s GROUP BY record_kind
			UNION ALL
			SELECT 'hostnames' AS facet, hostname AS value, '' AS identity_scan_id, COUNT(*) AS count
			FROM scoped_events %s GROUP BY hostname
			UNION ALL
			SELECT 'scan_states' AS facet, %s AS value, %s AS identity_scan_id, COUNT(*) AS count
			FROM scoped_events %s GROUP BY %s, %s
		)
		SELECT facet, value, identity_scan_id, count
		FROM facet_counts
		ORDER BY facet, count DESC, value
	`, whereClause, objectTypeCountsSQL("scoped_events", objectTypeWhere), timeKindWhere, timeBasisWhere, recordKindWhere, hostnameWhere,
		scanIdentityHostnameSQL, scanIdentityScanIDSQL, scanStateWhere, scanIdentityHostnameSQL, scanIdentityScanIDSQL)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var facet string
		var value, identityScanID sql.NullString
		var count int64
		if err := rows.Scan(&facet, &value, &identityScanID, &count); err != nil {
			return nil, err
		}
		switch facet {
		case "object_types":
			if value.Valid {
				result.ObjectTypes[value.String] = count
			}
		case "time_kinds":
			name := value.String
			if name == "" {
				name = "(empty)"
			}
			result.TimeKinds[name] = count
		case "time_bases":
			name := value.String
			if name == "" {
				name = "(empty)"
			}
			result.TimeBases[name] = count
		case "record_kinds":
			name := value.String
			if name == "" {
				name = "(empty)"
			}
			result.RecordKinds[name] = count
		case "hostnames":
			name := value.String
			if name == "" {
				name = "(unknown)"
			}
			result.Hostnames[name] = count
		case "scan_states":
			state, known := scanStates[ScanIdentity{Hostname: value.String, ScanID: identityScanID.String}]
			if !known {
				state = ScanStateUnknown
			}
			result.ScanStates[string(state)] += count
		}
	}
	return result, rows.Err()
}

// scanStatesByIdentity maps each scan of a resolved filter, keyed as
// scanIdentityHostnameSQL and scanIdentityScanIDSQL give an event's identity,
// to its state. Events of any other identity are unknown. An identity listed
// under two states keeps the first of receiving, complete and partial.
func scanStatesByIdentity(filter *ScanFilter) map[ScanIdentity]ScanState {
	states := make(map[ScanIdentity]ScanState)
	if filter == nil {
		return states
	}
	for _, state := range []ScanState{ScanStateReceiving, ScanStateComplete, ScanStatePartial} {
		for _, identity := range filter.ByState[state] {
			key := boundScanIdentity(identity)
			if _, listed := states[key]; !listed {
				states[key] = state
			}
		}
	}
	return states
}

// GetBuckets returns time-bucketed event counts (with min date filter for timeline)
func (e *DuckDBEngine) GetBuckets(from, to, bucket, objectType, minDate string) ([]Bucket, error) {
	return e.GetBucketsWithFilterContext(context.Background(), bucket, EventsFilter{
		From: from, To: to, MinDate: minDate, ObjectType: objectType,
	})
}

// GetBucketsWithFilterContext returns timeline counts for the same event
// filter context used by the list view. Untimed evidence is always excluded
// because it has no meaningful histogram position. f.MinDate and f.MaxDate
// bound the timed rows; an empty bound is open.
func (e *DuckDBEngine) GetBucketsWithFilterContext(ctx context.Context, bucket string, f EventsFilter) ([]Bucket, error) {
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket,
		       COALESCE(hostname, '') AS hostname,
		       COUNT(*) as count, MAX(score) as max_score, MAX(ts) as latest_ts
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate
	query, args, argNum = appendConfiguredTimeBounds(query, args, argNum, f.MinDate, f.MaxDate, false)
	query, args, argNum = appendExplicitTimeBounds(query, args, argNum, f.From, f.To, false)
	query, args, argNum = appendNonTemporalEventFilters(query, args, argNum, f)

	query += " GROUP BY 1, 2 ORDER BY 1, 2"

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var buckets []Bucket
	for rows.Next() {
		var ts, latestTs time.Time
		var hostname string
		var count int64
		var maxScore float64
		if err := rows.Scan(&ts, &hostname, &count, &maxScore, &latestTs); err != nil {
			return nil, err
		}
		bucketKey := ts.Format(time.RFC3339)
		if len(buckets) == 0 || buckets[len(buckets)-1].Bucket != bucketKey {
			buckets = append(buckets, Bucket{
				Bucket: bucketKey, HostnameCounts: make(map[string]int64),
			})
		}
		current := &buckets[len(buckets)-1]
		current.Count += count
		if maxScore > current.MaxScore {
			current.MaxScore = maxScore
		}
		if latestTs.After(current.LatestTs) {
			current.LatestTs = latestTs.UTC()
		}
		current.HostnameCounts[displayHostname(hostname)] += count
	}

	return buckets, rows.Err()
}

// GetBucketsByType returns time-bucketed event counts grouped by object type (for stacked histogram)
func (e *DuckDBEngine) GetBucketsByType(from, to, bucket, minDate string) ([]BucketByType, error) {
	return e.GetBucketsByTypeWithFilterContext(context.Background(), bucket, EventsFilter{
		From: from, To: to, MinDate: minDate,
	})
}

// GetBucketsByTypeWithFilterContext returns stacked histogram buckets for a
// complete event filter context.
func (e *DuckDBEngine) GetBucketsByTypeWithFilterContext(ctx context.Context, bucket string, f EventsFilter) ([]BucketByType, error) {
	// Build query with optional filters
	// Cast ts to TIMESTAMP to work with date_trunc (which doesn't accept TIMESTAMPTZ)
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, object_type,
		       COALESCE(hostname, '') AS hostname,
		       COUNT(*) as count, MAX(score) as max_score, MAX(ts) as latest_ts
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate
	query, args, argNum = appendConfiguredTimeBounds(query, args, argNum, f.MinDate, f.MaxDate, false)
	query, args, argNum = appendExplicitTimeBounds(query, args, argNum, f.From, f.To, false)
	query, args, argNum = appendNonTemporalEventFilters(query, args, argNum, f)

	query += " GROUP BY 1, 2, 3 ORDER BY 1, 2, 3"

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Collect results into a map keyed by bucket
	bucketMap := make(map[string]*BucketByType)
	for rows.Next() {
		var ts, latestTs time.Time
		var objectType, hostname string
		var count int64
		var maxScore float64
		if err := rows.Scan(&ts, &objectType, &hostname, &count, &maxScore, &latestTs); err != nil {
			return nil, err
		}
		bucketKey := ts.Format(time.RFC3339)
		if bucketMap[bucketKey] == nil {
			bucketMap[bucketKey] = &BucketByType{
				Bucket:         bucketKey,
				TypeCounts:     make(map[string]int64),
				HostnameCounts: make(map[string]int64),
			}
		}
		bucketMap[bucketKey].TypeCounts[objectType] += count
		bucketMap[bucketKey].HostnameCounts[displayHostname(hostname)] += count
		bucketMap[bucketKey].Total += count
		if maxScore > bucketMap[bucketKey].MaxScore {
			bucketMap[bucketKey].MaxScore = maxScore
		}
		if latestTs.After(bucketMap[bucketKey].LatestTs) {
			bucketMap[bucketKey].LatestTs = latestTs.UTC()
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Convert map to sorted slice
	var buckets []BucketByType
	for _, b := range bucketMap {
		buckets = append(buckets, *b)
	}

	// Sort by bucket time
	for i := 0; i < len(buckets)-1; i++ {
		for j := i + 1; j < len(buckets); j++ {
			if buckets[i].Bucket > buckets[j].Bucket {
				buckets[i], buckets[j] = buckets[j], buckets[i]
			}
		}
	}

	return buckets, nil
}

// EventsFilter holds all filter parameters for GetEvents
type EventsFilter struct {
	From                  string // User-selected from date
	To                    string // User-selected to date
	MinDate               string // Global min date from settings (excludes old events)
	MaxDate               string // Global max date from settings (excludes future events)
	IncludeUntimed        bool   // Include untimed evidence alongside the configured global range
	IncludeUntimedInRange bool   // Include untimed evidence alongside explicit From/To bounds
	ObjectType            string
	ObjectTypes           []string
	ObjectTypeMode        string   // "include" or "exclude"
	TimeKinds             []string // Filter by time_kind values
	TimeKindMode          string   // "include" or "exclude"
	TimeBases             []string // Filter by time_basis values
	TimeBasisMode         string   // "include" or "exclude"
	RecordKinds           []string // Filter by record_kind values
	RecordKindMode        string   // "include" or "exclude"
	Search                string
	Entities              []string // Exact entity values, compared trimmed and case-insensitively
	EventIDs              []string // Filter to only these event IDs (for tag/bookmark filtering)
	MinScore              float64  // Filter events with score >= MinScore
	MaxScore              *float64 // Optional inclusive maximum score; pointer preserves max_score=0
	DetectionBearing      *bool    // Optional true/false filter for structurally non-empty reasons
	ExclusionPatterns     []string // Patterns to exclude from results
	Hostname              string   // Filter by single hostname
	Hostnames             []string // Filter by multiple hostnames
	Scan                  *ScanFilter
	PartitionMonth        string // Optional month hint for a point lookup
	SortBy                string // "timestamp" (default), "score", "observation", or fixed "discovery" relevance
	SortDescending        bool
	NonChronologicalLast  bool // Keep invalid/sentinel timestamps after dated evidence
	Limit                 int
	Offset                int
	AnchorEventID         string    // Center timestamp-sorted results around this event
	AnchorTimestamp       time.Time // Timestamp of AnchorEventID
	AnchorUntimed         bool      // Whether the anchor sorts after all timed events
}

// EventsResult contains the events and metadata about hidden events
type EventsResult struct {
	Events            []EventRow `json:"events"`
	Total             int64      `json:"total"`
	HiddenByTimeRange int64      `json:"hidden_by_time_range"`
	HasMore           bool       `json:"has_more"`
	Offset            int        `json:"offset"`
}

type eventPageKey struct {
	eventID string
	ts      time.Time
}

// EventsAroundTimeResult contains a balanced temporal neighborhood and its
// truncation metadata.
type EventsAroundTimeResult struct {
	Events  []EventRow `json:"events"`
	Total   int64      `json:"total"`
	HasMore bool       `json:"has_more"`
}

// GetEvents returns paged events with optional filters
func (e *DuckDBEngine) GetEvents(f EventsFilter) (*EventsResult, error) {
	return e.GetEventsContext(context.Background(), f)
}

// GetEventsContext returns paged events and interrupts the DuckDB query when
// its request context is cancelled.
func (e *DuckDBEngine) GetEventsContext(ctx context.Context, f EventsFilter) (*EventsResult, error) {
	requestedLimit := f.Limit
	if requestedLimit <= 0 {
		requestedLimit = 100
	}
	// listed holds the time window of the list; query, from WHERE on, every
	// other filter. Use CAST for timestamp comparison to handle various ISO
	// 8601 formats.
	listed := "TRUE"
	args := []interface{}{}
	argNum := 1
	listed, args, argNum = appendConfiguredTimeBounds(
		listed, args, argNum, f.MinDate, f.MaxDate, f.IncludeUntimed,
	)
	listed, args, argNum = appendExplicitTimeBounds(listed, args, argNum, f.From, f.To, f.IncludeUntimedInRange)
	query := " WHERE 1=1"
	if f.PartitionMonth != "" {
		query += fmt.Sprintf(
			" AND event_month = CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE)",
			argNum,
		)
		args = append(args, f.PartitionMonth)
		argNum++
	}

	if f.ObjectType != "" {
		query += fmt.Sprintf(" AND %s = $%d", objectTypeKeySQL, argNum)
		args = append(args, strings.ToLower(strings.TrimSpace(f.ObjectType)))
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		var placeholders strings.Builder
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			args = append(args, strings.ToLower(strings.TrimSpace(ot)))
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND %s NOT IN (%s)", objectTypeKeySQL, placeholders.String())
		} else {
			query += fmt.Sprintf(" AND %s IN (%s)", objectTypeKeySQL, placeholders.String())
		}
	}

	// Filter by time_kind values
	if len(f.TimeKinds) > 0 {
		var placeholders strings.Builder
		for i, tk := range f.TimeKinds {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			// Handle "(empty)" as empty string
			if tk == "(empty)" {
				args = append(args, "")
			} else {
				args = append(args, tk)
			}
			argNum++
		}
		mode := strings.ToLower(f.TimeKindMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') NOT IN (%s)", placeholders.String())
		} else {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') IN (%s)", placeholders.String())
		}
	}
	query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(time_basis, '')", f.TimeBases, f.TimeBasisMode, true)
	query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(record_kind, '')", f.RecordKinds, f.RecordKindMode, true)

	query, args, argNum = appendSearchFilter(query, args, argNum, f.Search)
	query, args, argNum = appendEntityFilter(query, args, argNum, f.Entities)

	// Filter by minimum score
	if f.MinScore > 0 {
		query += fmt.Sprintf(" AND score >= $%d", argNum)
		args = append(args, f.MinScore)
		argNum++
	}
	if f.MaxScore != nil {
		query += fmt.Sprintf(" AND score <= $%d", argNum)
		args = append(args, *f.MaxScore)
		argNum++
	}
	query = appendDetectionBearingFilter(query, f.DetectionBearing)

	// Filter by specific event IDs (used for tag/bookmark filtering)
	query, args, argNum = appendEventIDFilter(query, args, argNum, f.EventIDs)

	// Apply exclusion patterns - exclude events matching any pattern
	for _, pattern := range f.ExclusionPatterns {
		query, args, argNum = appendExclusionPatternFilter(query, args, argNum, pattern)
	}

	// Filter by hostname
	if f.Hostname != "" {
		query += fmt.Sprintf(" AND hostname = $%d", argNum)
		args = append(args, storedHostnameFilterValue(f.Hostname))
		argNum++
	} else if len(f.Hostnames) > 0 {
		var placeholders strings.Builder
		for i, h := range f.Hostnames {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			args = append(args, storedHostnameFilterValue(h))
			argNum++
		}
		query += fmt.Sprintf(" AND hostname IN (%s)", placeholders.String())
	}
	query, args, argNum = appendScanFilter(query, args, argNum, f.Scan)

	// A search also counts the rows it finds outside the configured window. A
	// point lookup (PartitionMonth) counts none: nobody reads them.
	hidden := "FALSE"
	countHidden := f.Search != "" && (f.MinDate != "" || f.MaxDate != "") && f.PartitionMonth == ""
	if countHidden {
		hidden, args, argNum = outsideTimeWindowPredicate(args, argNum, f.MinDate, f.MaxDate)
	}

	pageOffset := f.Offset
	sortBy := strings.ToLower(f.SortBy)
	sortTimedPredicate := timedEventsPredicate
	if f.NonChronologicalLast {
		// TIMESTAMP_NS cannot represent legacy year-zero/1601 sentinels. New
		// Parquet writes normalize those values into 1677; old microsecond files
		// retain their original year. Both must remain outside chronology.
		sortTimedPredicate = "(" + timedEventsPredicate + " AND EXTRACT(YEAR FROM CAST(ts AS TIMESTAMP)) > 1677)"
	}
	// The page centred as closely as possible on the anchor starts half a page
	// before it, and no later than a full last page.
	anchored := f.AnchorEventID != "" && !f.AnchorTimestamp.IsZero() &&
		(sortBy == "" || sortBy == "timestamp") && !f.SortDescending
	anchorOffset := "0"
	if anchored {
		anchorOffset = fmt.Sprintf(
			"LEAST(GREATEST(COUNT(*) FILTER (WHERE %s) - $%d, 0), GREATEST(COUNT(*) - $%d, 0))",
			anchorPrecedesPredicate(argNum, f.AnchorUntimed), argNum+2, argNum+3,
		)
		args = append(args, f.AnchorTimestamp.UTC().Format(time.RFC3339Nano), f.AnchorEventID, requestedLimit/2, requestedLimit)
		argNum += 4
		pageOffset = 0
	}

	// The columns that the order of the list reads.
	columns := "event_id, ts, time_kind, ts_precision"
	orderBy := ""
	switch sortBy {
	case "discovery":
		// Deterministic scenario sweeps must diversify hosts and prefer useful
		// forensic artifact times before LIMIT/OFFSET is applied. Doing this in
		// storage prevents a noisy host or thousands of ACCESS rows from hiding
		// another host's best occurrence outside the bounded discovery window.
		unscoredRank := "CASE WHEN COALESCE(score, 0) > 0 THEN 0 ELSE 1 END"
		timeKindRank := "CASE " +
			"WHEN NOT (" + sortTimedPredicate + ") THEN 3 " +
			"WHEN UPPER(COALESCE(time_kind, '')) LIKE '%CREATE%' " +
			"OR UPPER(COALESCE(time_kind, '')) LIKE '%BIRTH%' " +
			"OR UPPER(COALESCE(time_kind, '')) LIKE '%MODIF%' " +
			"OR UPPER(COALESCE(time_kind, '')) LIKE '%WRITE%' " +
			"OR UPPER(COALESCE(time_kind, '')) LIKE '%CHANGE%' THEN 0 " +
			"WHEN UPPER(COALESCE(time_kind, '')) LIKE '%ACCESS%' THEN 2 " +
			"ELSE 1 END"
		hostKey := "LOWER(COALESCE(NULLIF(TRIM(hostname), ''), '(unknown host)'))"
		withinHostOrder := unscoredRank + ", score DESC, " + timeKindRank + ", ts DESC, event_id"
		columns += ", score, hostname"
		orderBy = " ORDER BY ROW_NUMBER() OVER (PARTITION BY " + hostKey + " ORDER BY " + withinHostOrder + "), " +
			withinHostOrder + ", " + hostKey
	case "score":
		direction := "ASC"
		unscoredRank := "CASE WHEN COALESCE(score, 0) > 0 THEN 1 ELSE 0 END"
		if f.SortDescending {
			direction = "DESC"
			unscoredRank = "CASE WHEN COALESCE(score, 0) > 0 THEN 0 ELSE 1 END"
		}
		// A zero score means that no detection score was assigned. Treat it as
		// the lowest value for ascending order, but keep it after scored evidence
		// when showing the highest scores first.
		columns += ", score"
		orderBy = " ORDER BY " + unscoredRank + ", score " + direction + ", CASE WHEN " + sortTimedPredicate + " THEN 0 ELSE 1 END, ts " + direction + ", event_id"
	case "observation":
		direction := "ASC"
		if f.SortDescending {
			direction = "DESC"
		}
		columns += ", observed_at"
		orderBy = " ORDER BY observed_at " + direction + " NULLS LAST, event_id"
	default:
		direction := "ASC"
		if f.SortDescending {
			direction = "DESC"
		}
		orderBy = " ORDER BY CASE WHEN " + sortTimedPredicate + " THEN 0 ELSE 1 END, ts " + direction + ", event_id"
	}

	// One pass over the events finds the rows of the list and, for a search,
	// those outside the configured window. The page, the total, the anchor's
	// offset and the hidden count are read from what it kept. A window count
	// (COUNT(*) OVER ()) would make DuckDB run the scan and the search on one
	// thread, about ten times as long on a large case.
	query = `WITH scanned AS MATERIALIZED (
			SELECT ` + columns + `, ` + listed + ` AS listed, ` + hidden + ` AS outside_window
			FROM events` + query + ` AND ((` + listed + `) OR (` + hidden + `))
		),
		filtered AS (SELECT * FROM scanned WHERE listed),
		summary AS (
			SELECT COUNT(*) AS total,
			       (SELECT COUNT(*) FROM scanned WHERE outside_window) AS hidden,
			       ` + anchorOffset + ` AS anchor_offset
			FROM filtered
		)
		SELECT event_id, ts, total, hidden, anchor_offset
		FROM filtered, summary` + orderBy + fmt.Sprintf(" LIMIT $%d", argNum)
	args = append(args, requestedLimit+1)
	if anchored {
		query += " OFFSET (SELECT anchor_offset FROM summary)"
	} else {
		// A constant offset keeps the top-N sort of the page.
		query += fmt.Sprintf(" OFFSET $%d", argNum+1)
		args = append(args, pageOffset)
	}

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pageKeys := make([]eventPageKey, 0, requestedLimit+1)
	var total, hiddenCount, anchoredOffset int64
	for rows.Next() {
		var key eventPageKey
		if err := rows.Scan(&key.eventID, &key.ts, &total, &hiddenCount, &anchoredOffset); err != nil {
			return nil, err
		}
		pageKeys = append(pageKeys, key)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	if anchored {
		pageOffset = int(anchoredOffset)
	}
	hasMore := len(pageKeys) > requestedLimit
	if hasMore {
		pageKeys = pageKeys[:requestedLimit]
	}
	events, err := e.loadEventSummaries(ctx, pageKeys)
	if err != nil {
		return nil, err
	}

	// An empty page has no row to carry the count of the matching events
	// outside the time range.
	if countHidden && len(pageKeys) == 0 {
		hiddenCount, err = e.countHiddenEvents(ctx, f)
		if err != nil {
			return nil, err
		}
	}

	return &EventsResult{
		Events:            events,
		Total:             total,
		HiddenByTimeRange: hiddenCount,
		HasMore:           hasMore,
		Offset:            pageOffset,
	}, nil
}

// anchorPrecedesPredicate is true for the rows that come before the anchor
// in timestamp order: the anchor's timestamp is bound at timestampArg and its
// event ID after it. Untimed rows come after the timed ones.
func anchorPrecedesPredicate(timestampArg int, anchorUntimed bool) string {
	withinGroupPrecedes := fmt.Sprintf(
		"(ts < CAST($%d AS TIMESTAMP_NS) OR (ts = CAST($%d AS TIMESTAMP_NS) AND event_id < $%d))",
		timestampArg, timestampArg, timestampArg+1,
	)
	isTimed := "(" + timedEventsPredicate + ")"
	if anchorUntimed {
		return "(" + isTimed + " OR (NOT " + isTimed + " AND " + withinGroupPrecedes + "))"
	}
	return "(" + isTimed + " AND " + withinGroupPrecedes + ")"
}

// outsideTimeWindowPredicate is true for the rows before minDate or after
// maxDate, the configured window of the Timeline.
func outsideTimeWindowPredicate(args []interface{}, argNum int, minDate, maxDate string) (string, []interface{}, int) {
	var conditions []string
	if minDate != "" {
		conditions = append(conditions, fmt.Sprintf("ts < CAST($%d AS TIMESTAMP_NS)", argNum))
		args = append(args, minDate)
		argNum++
	}
	if maxDate != "" {
		conditions = append(conditions, fmt.Sprintf("ts > CAST($%d AS TIMESTAMP_NS)", argNum))
		args = append(args, maxDate)
		argNum++
	}
	if len(conditions) == 0 {
		return "FALSE", args, argNum
	}
	return "(" + strings.Join(conditions, " OR ") + ")", args, argNum
}

// loadEventSummaries fetches the display columns only after the inexpensive
// filtering/Top-N query has selected one page of event IDs.
func (e *DuckDBEngine) loadEventSummaries(ctx context.Context, pageKeys []eventPageKey) ([]EventRow, error) {
	if len(pageKeys) == 0 {
		return []EventRow{}, nil
	}

	minDate := pageKeys[0].ts.UTC().Format("2006-01-02")
	maxDate := minDate
	args := []interface{}{minDate, minDate}
	eventIDs := make([]string, 0, len(pageKeys))
	for _, key := range pageKeys {
		eventDate := key.ts.UTC().Format("2006-01-02")
		if eventDate < minDate {
			minDate = eventDate
			args[0] = minDate
		}
		if eventDate > maxDate {
			maxDate = eventDate
			args[1] = maxDate
		}
		eventIDs = append(eventIDs, key.eventID)
	}

	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, score, hostname, level, observed_at, time_basis,
		       module, scan_id, record_kind, source_file, source_line
		FROM events
		WHERE event_month >= CAST(date_trunc('month', CAST($1 AS TIMESTAMP)) AS DATE)
		  AND event_month <= CAST(date_trunc('month', CAST($2 AS TIMESTAMP)) AS DATE)
	`
	query, args, _ = appendEventIDFilter(query, args, len(args)+1, eventIDs)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	eventsByID := make(map[string]EventRow, len(pageKeys))
	for rows.Next() {
		var event EventRow
		var observedAt sql.NullTime
		if err := rows.Scan(
			&event.EventID,
			&event.ObjectID,
			&event.Ts,
			&event.TsPrecision,
			&event.TimeKind,
			&event.ObjectType,
			&event.Title,
			&event.Entity,
			&event.Score,
			&event.Hostname,
			&event.Level,
			&observedAt,
			&event.TimeBasis,
			&event.Module,
			&event.ScanID,
			&event.RecordKind,
			&event.SourceFile,
			&event.SourceLine,
		); err != nil {
			return nil, err
		}
		setObservedAt(&event, observedAt)
		eventsByID[event.EventID] = event
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	events := make([]EventRow, 0, len(pageKeys))
	for _, key := range pageKeys {
		event, ok := eventsByID[key.eventID]
		if !ok {
			return nil, fmt.Errorf("selected event %q disappeared while loading its summary", key.eventID)
		}
		events = append(events, event)
	}
	return events, nil
}

// GetEventsAroundTimeExcludingContext returns a balanced selection of events
// around center. The pivot is always selected when it is present, and the
// remaining capacity alternates between the nearest events before and after
// the center. Events at the exact center that are not the pivot participate as
// a third group. The final result is chronological for readability. It leaves
// out the events that match one of exclusionPatterns, the saved exclusion
// filters; the pivot stays even when a pattern matches it, because the caller
// named it.
func (e *DuckDBEngine) GetEventsAroundTimeExcludingContext(
	ctx context.Context,
	center, from, to time.Time,
	pivotEventID string,
	limit int,
	exclusionPatterns []string,
) (*EventsAroundTimeResult, error) {
	return e.getEventsAroundTime(ctx, center, from, to, pivotEventID, limit, exclusionPatterns)
}

func (e *DuckDBEngine) getEventsAroundTime(
	ctx context.Context,
	center, from, to time.Time,
	pivotEventID string,
	limit int,
	exclusionPatterns []string,
) (*EventsAroundTimeResult, error) {
	if limit <= 0 {
		limit = 100
	}
	args := []interface{}{
		center.UTC().Format(time.RFC3339Nano),
		from.UTC().Format(time.RFC3339Nano),
		to.UTC().Format(time.RFC3339Nano),
		pivotEventID,
	}
	scopeClause := ""
	if len(exclusionPatterns) > 0 {
		var kept string
		kept, args, _ = appendExclusionFilter("TRUE", args, len(args)+1, exclusionPatterns)
		scopeClause = " AND (event_id = $4 OR (" + kept + "))"
	}
	limitArg := len(args) + 1
	args = append(args, limit)

	query := fmt.Sprintf(`
		WITH window_index AS (
			SELECT event_id, ts,
			       COUNT(*) OVER () AS total,
			       CASE
			           WHEN $4 <> '' AND event_id = $4 THEN 0
			           WHEN ts < CAST($1 AS TIMESTAMP_NS) THEN 1
			           WHEN ts > CAST($1 AS TIMESTAMP_NS) THEN 2
			           ELSE 3
			       END AS proximity_side,
			       ABS(CAST(epoch_ns(ts) AS HUGEINT) - CAST(epoch_ns(CAST($1 AS TIMESTAMP_NS)) AS HUGEINT)) AS proximity_distance
			FROM events
			WHERE `+timedEventsPredicate+`
			  AND event_month >= CAST(date_trunc('month', CAST($2 AS TIMESTAMP)) AS DATE)
			  AND event_month <= CAST(date_trunc('month', CAST($3 AS TIMESTAMP)) AS DATE)
			  AND ts >= CAST($2 AS TIMESTAMP_NS)
			  AND ts <= CAST($3 AS TIMESTAMP_NS)
			  %s
		), ranked AS (
			SELECT event_id, ts, total, proximity_side, proximity_distance,
			       ROW_NUMBER() OVER (
			           PARTITION BY proximity_side
			           ORDER BY proximity_distance, ts, event_id
			       ) AS side_rank
			FROM window_index
		), selected_ids AS (
			SELECT event_id, total
			FROM ranked
			ORDER BY
			    CASE WHEN proximity_side = 0 THEN 0 ELSE 1 END,
			    CASE WHEN $4 = '' AND proximity_side = 3 THEN 0 ELSE 1 END,
			    CASE WHEN proximity_side = 0 THEN 0 ELSE side_rank END,
			    CASE proximity_side WHEN 1 THEN 0 WHEN 2 THEN 1 WHEN 3 THEN 2 ELSE 0 END,
			    proximity_distance,
			    ts,
			    event_id
			LIMIT $%d
		)
		SELECT e.event_id, e.object_id, e.ts, e.ts_precision, e.time_kind, e.object_type,
		       e.title, e.entity, e.score, e.hostname, e.level,
		       e.observed_at, e.time_basis, e.module, e.scan_id, e.record_kind,
		       e.source_file, e.source_line,
		       COALESCE(e.raw_object, ''), COALESCE(e.raw_reasons, ''), selected_ids.total
		FROM selected_ids
		JOIN events AS e ON e.event_id = selected_ids.event_id
		ORDER BY e.ts, e.event_id
	`, scopeClause, limitArg)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]EventRow, 0, limit)
	var total int64
	for rows.Next() {
		var evt EventRow
		var observedAt sql.NullTime
		var rawObject, rawReasons string
		if err := rows.Scan(
			&evt.EventID,
			&evt.ObjectID,
			&evt.Ts,
			&evt.TsPrecision,
			&evt.TimeKind,
			&evt.ObjectType,
			&evt.Title,
			&evt.Entity,
			&evt.Score,
			&evt.Hostname,
			&evt.Level,
			&observedAt,
			&evt.TimeBasis,
			&evt.Module,
			&evt.ScanID,
			&evt.RecordKind,
			&evt.SourceFile,
			&evt.SourceLine,
			&rawObject,
			&rawReasons,
			&total,
		); err != nil {
			return nil, err
		}
		setObservedAt(&evt, observedAt)
		evt.Entity = canonicalEntity(evt.Entity, evt.ObjectType, rawObject, rawReasons)
		events = append(events, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &EventsAroundTimeResult{
		Events:  events,
		Total:   total,
		HasMore: total > int64(len(events)),
	}, nil
}

// countHiddenEvents counts events that match the search but are outside the min/max date range
func (e *DuckDBEngine) countHiddenEvents(ctx context.Context, f EventsFilter) (int64, error) {
	query := `
		SELECT COUNT(*) 
		FROM events
		WHERE 1=1
	`
	if f.MinDate == "" && f.MaxDate == "" {
		return 0, nil
	}
	// We want events that match the search but are OUTSIDE the time range
	// So: (ts < minDate OR ts > maxDate) AND matches other filters
	outside, args, argNum := outsideTimeWindowPredicate(nil, 1, f.MinDate, f.MaxDate)
	query += " AND " + outside

	// Apply other filters (object type, time kinds, search)
	if f.ObjectType != "" {
		query += fmt.Sprintf(" AND %s = $%d", objectTypeKeySQL, argNum)
		args = append(args, strings.ToLower(strings.TrimSpace(f.ObjectType)))
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		var placeholders strings.Builder
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			args = append(args, strings.ToLower(strings.TrimSpace(ot)))
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND %s NOT IN (%s)", objectTypeKeySQL, placeholders.String())
		} else {
			query += fmt.Sprintf(" AND %s IN (%s)", objectTypeKeySQL, placeholders.String())
		}
	}

	if len(f.TimeKinds) > 0 {
		var placeholders strings.Builder
		for i, tk := range f.TimeKinds {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			if tk == "(empty)" {
				args = append(args, "")
			} else {
				args = append(args, tk)
			}
			argNum++
		}
		mode := strings.ToLower(f.TimeKindMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') NOT IN (%s)", placeholders.String())
		} else {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') IN (%s)", placeholders.String())
		}
	}
	query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(time_basis, '')", f.TimeBases, f.TimeBasisMode, true)
	query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(record_kind, '')", f.RecordKinds, f.RecordKindMode, true)

	query, args, argNum = appendSearchFilter(query, args, argNum, f.Search)
	query, args, argNum = appendEntityFilter(query, args, argNum, f.Entities)

	if f.MinScore > 0 {
		query += fmt.Sprintf(" AND score >= $%d", argNum)
		args = append(args, f.MinScore)
		argNum++
	}
	if f.MaxScore != nil {
		query += fmt.Sprintf(" AND score <= $%d", argNum)
		args = append(args, *f.MaxScore)
		argNum++
	}
	query = appendDetectionBearingFilter(query, f.DetectionBearing)

	query, args, argNum = appendEventIDFilter(query, args, argNum, f.EventIDs)

	for _, pattern := range f.ExclusionPatterns {
		query, args, argNum = appendExclusionPatternFilter(query, args, argNum, pattern)
	}

	if f.Hostname != "" {
		query += fmt.Sprintf(" AND hostname = $%d", argNum)
		args = append(args, storedHostnameFilterValue(f.Hostname))
		argNum++
	} else if len(f.Hostnames) > 0 {
		var placeholders strings.Builder
		for i, hostname := range f.Hostnames {
			if i > 0 {
				placeholders.WriteString(", ")
			}
			fmt.Fprintf(&placeholders, "$%d", argNum)
			args = append(args, storedHostnameFilterValue(hostname))
			argNum++
		}
		query += fmt.Sprintf(" AND hostname IN (%s)", placeholders.String())
	}
	query, args, argNum = appendScanFilter(query, args, argNum, f.Scan)

	var count int64
	err := e.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

// objectTypeKeySQL is what an object type filter compares with the requested
// type, which Go trims with strings.TrimSpace and lowers: the stored type
// trimmed the same way, in lower case.
var objectTypeKeySQL = "LOWER(" + trimSpaceSQL("object_type") + ")"

// objectTypeCountsSQL counts the rows of relation that match where per object
// type as objectTypeKeySQL groups them, so that every counted value filters
// to its count. It names a type by its most common spelling, the first in
// byte order among equally common ones: a type stored in one spelling keeps
// it. Only the first step reads every row, and it groups by the stored type
// as the counts did before; the steps that trim and lower see one row per
// stored spelling.
func objectTypeCountsSQL(relation, where string) string {
	return fmt.Sprintf(`SELECT FIRST(spelling ORDER BY spelling_count DESC, spelling) AS value,
			CAST(SUM(spelling_count) AS BIGINT) AS count
		FROM (
			SELECT %s AS spelling, SUM(stored_count) AS spelling_count
			FROM (SELECT object_type AS stored, COUNT(*) AS stored_count FROM %s %s GROUP BY object_type)
			GROUP BY spelling
		)
		GROUP BY LOWER(spelling)`, trimSpaceSQL("stored"), relation, where)
}

type eventFacetDimension uint8

const (
	eventFacetNone eventFacetDimension = iota
	eventFacetObjectType
	eventFacetTimeKind
	eventFacetTimeBasis
	eventFacetRecordKind
	eventFacetHostname
	eventFacetScanState
)

// appendFacetEventFilters applies the checkbox facet dimensions, except
// for omit. Facet-count queries use this to keep every alternative in the
// facet currently being counted while still respecting the other selections.
func appendFacetEventFilters(query string, args []interface{}, argNum int, f EventsFilter, omit eventFacetDimension) (string, []interface{}, int) {
	if omit != eventFacetObjectType {
		if f.ObjectType != "" {
			query += fmt.Sprintf(" AND %s = $%d", objectTypeKeySQL, argNum)
			args = append(args, strings.ToLower(strings.TrimSpace(f.ObjectType)))
			argNum++
		} else {
			values := make([]string, 0, len(f.ObjectTypes))
			for _, value := range f.ObjectTypes {
				values = append(values, strings.ToLower(strings.TrimSpace(value)))
			}
			query, args, argNum = appendListFilter(query, args, argNum, objectTypeKeySQL, values, f.ObjectTypeMode, false)
		}
	}
	if omit != eventFacetTimeKind {
		query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(time_kind, '')", f.TimeKinds, f.TimeKindMode, true)
	}
	if omit != eventFacetTimeBasis {
		query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(time_basis, '')", f.TimeBases, f.TimeBasisMode, true)
	}
	if omit != eventFacetRecordKind {
		query, args, argNum = appendListFilter(query, args, argNum, "COALESCE(record_kind, '')", f.RecordKinds, f.RecordKindMode, true)
	}
	if omit != eventFacetHostname {
		if f.Hostname != "" {
			query += fmt.Sprintf(" AND hostname = $%d", argNum)
			args = append(args, storedHostnameFilterValue(f.Hostname))
			argNum++
		} else {
			query, args, argNum = appendListFilter(query, args, argNum, "hostname", f.Hostnames, "include", true)
		}
	}
	if omit != eventFacetScanState {
		query, args, argNum = appendScanFilter(query, args, argNum, f.Scan)
	}
	return query, args, argNum
}

// appendNonTemporalEventFilters applies the filter dimensions shared by event
// pages, facet counts, and timeline histograms. Time bounds are deliberately
// handled by each caller because histograms must always exclude untimed rows.
func appendNonTemporalEventFilters(query string, args []interface{}, argNum int, f EventsFilter) (string, []interface{}, int) {
	query, args, argNum = appendFacetEventFilters(query, args, argNum, f, eventFacetNone)
	query, args, argNum = appendSearchFilter(query, args, argNum, f.Search)
	query, args, argNum = appendEntityFilter(query, args, argNum, f.Entities)

	if f.MinScore > 0 {
		query += fmt.Sprintf(" AND score >= $%d", argNum)
		args = append(args, f.MinScore)
		argNum++
	}
	if f.MaxScore != nil {
		query += fmt.Sprintf(" AND score <= $%d", argNum)
		args = append(args, *f.MaxScore)
		argNum++
	}
	query = appendDetectionBearingFilter(query, f.DetectionBearing)

	query, args, argNum = appendEventIDFilter(query, args, argNum, f.EventIDs)
	for _, pattern := range f.ExclusionPatterns {
		query, args, argNum = appendExclusionPatternFilter(query, args, argNum, pattern)
	}

	return query, args, argNum
}

func appendScanFilter(query string, args []interface{}, argNum int, filter *ScanFilter) (string, []interface{}, int) {
	if filter == nil || !filter.Active {
		return query, args, argNum
	}

	parts := make([]string, 0, 2)
	if len(filter.Included) > 0 {
		predicate, nextArgs, nextArgNum := appendScanIdentityPredicate(args, argNum, filter.Included)
		args, argNum = nextArgs, nextArgNum
		parts = append(parts, predicate)
	}
	if filter.IncludeUnknown {
		if len(filter.Known) == 0 {
			parts = append(parts, "TRUE")
		} else {
			predicate, nextArgs, nextArgNum := appendScanIdentityPredicate(args, argNum, filter.Known)
			args, argNum = nextArgs, nextArgNum
			parts = append(parts, "NOT "+predicate)
		}
	}
	predicate := "FALSE"
	if len(parts) > 0 {
		predicate = "(" + strings.Join(parts, " OR ") + ")"
	}
	if filter.Exclude {
		predicate = "NOT (" + predicate + ")"
	}
	return query + " AND " + predicate, args, argNum
}

// An event's scan identity in SQL. It matches a ScanIdentity when it equals
// boundScanIdentity of it.
var (
	scanIdentityHostnameSQL = "LOWER(" + trimSpaceSQL("hostname") + ")"
	scanIdentityScanIDSQL   = trimSpaceSQL("scan_id")
)

// scanIdentityWhitespace holds the characters strings.TrimSpace removes: the
// receiver's scan key, the importer's scan evidence and the row labels trim
// identities with it. TRIM without a list removes only the space separators
// and keeps tabs, line breaks, U+0085, U+2028 and U+2029.
const scanIdentityWhitespace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// trimSpaceSQL is column, or an empty string for NULL, trimmed as
// strings.TrimSpace trims it. TRIM with a list of characters decodes the list
// for every row and takes about 25 times as long as TRIM without one, a
// regular expression about 3 times as long, so only a value that begins or
// ends with whitespace goes through the regular expression.
func trimSpaceSQL(column string) string {
	codes := make([]string, 0, len(scanIdentityWhitespace))
	var class strings.Builder
	for _, character := range scanIdentityWhitespace {
		codes = append(codes, strconv.Itoa(int(character)))
		fmt.Fprintf(&class, `\x{%x}`, character)
	}
	return fmt.Sprintf(
		"(CASE WHEN unicode(%[1]s) IN (%[2]s) OR unicode(right(%[1]s, 1)) IN (%[2]s)"+
			" THEN regexp_replace(%[1]s, '^[%[3]s]+|[%[3]s]+$', '', 'g') ELSE %[1]s END)",
		"COALESCE("+column+", '')", strings.Join(codes, ", "), class.String(),
	)
}

// boundScanIdentity is the value of scanIdentityHostnameSQL and
// scanIdentityScanIDSQL that matches identity.
func boundScanIdentity(identity ScanIdentity) ScanIdentity {
	return ScanIdentity{
		Hostname: strings.ToLower(strings.TrimSpace(identity.Hostname)),
		ScanID:   strings.TrimSpace(identity.ScanID),
	}
}

// appendScanIdentityPredicate matches the events of the listed scans. The
// identities travel in one JSON parameter and form a table that DuckDB joins
// once. One OR term per scan made it compare every event with every scan, and
// two parameters per scan cost binding time that grows with the square of
// their number.
func appendScanIdentityPredicate(args []interface{}, argNum int, identities []ScanIdentity) (string, []interface{}, int) {
	if len(identities) == 0 {
		return "FALSE", args, argNum
	}
	type jsonScanIdentity struct {
		Hostname string `json:"identity_hostname"`
		ScanID   string `json:"identity_scan_id"`
	}
	rows := make([]jsonScanIdentity, 0, len(identities))
	for _, identity := range identities {
		rows = append(rows, jsonScanIdentity(boundScanIdentity(identity)))
	}
	// A slice of string pairs always encodes.
	encoded, _ := json.Marshal(rows)
	predicate := fmt.Sprintf(
		"EXISTS (SELECT 1 FROM (SELECT unnest(from_json($%d, "+
			`'[{"identity_hostname":"VARCHAR","identity_scan_id":"VARCHAR"}]'`+
			")) AS scan_identity) WHERE scan_identity.identity_hostname = %s AND scan_identity.identity_scan_id = %s)",
		argNum, scanIdentityHostnameSQL, scanIdentityScanIDSQL,
	)
	return predicate, append(args, string(encoded)), argNum + 1
}

func appendDetectionBearingFilter(query string, detectionBearing *bool) string {
	if detectionBearing == nil {
		return query
	}
	if *detectionBearing {
		return query + " AND " + detectionBearingPredicate
	}
	return query + " AND NOT (" + detectionBearingPredicate + ")"
}

func appendListFilter(query string, args []interface{}, argNum int, expression string, values []string, mode string, emptyAlias bool) (string, []interface{}, int) {
	if len(values) == 0 {
		return query, args, argNum
	}
	placeholders := make([]string, 0, len(values))
	for _, value := range values {
		if emptyAlias && (value == "(empty)" || value == "(unknown)") {
			value = ""
		}
		placeholders = append(placeholders, fmt.Sprintf("$%d", argNum))
		args = append(args, value)
		argNum++
	}
	operator := "IN"
	if strings.EqualFold(mode, "exclude") {
		operator = "NOT IN"
	}
	query += " AND " + expression + " " + operator + " (" + strings.Join(placeholders, ", ") + ")"
	return query, args, argNum
}

func containsLikePattern(value string) string {
	return "%" + escapeLike(value) + "%"
}

// rawJSONText returns text as it appears inside a JSON string in raw_object
// and raw_references, and whether that differs from text. Both columns hold
// JSON written with encoding/json's defaults, by THOR or by the importer:
// backslashes, quotes and control characters are escaped, and so are <, >,
// &, U+2028 and U+2029. Text with one of them is stored only in this form
// wherever it occurs inside a JSON string.
func rawJSONText(text string) (string, bool) {
	encoded, err := json.Marshal(text)
	if err != nil {
		return "", false
	}
	inner := string(encoded[1 : len(encoded)-1])
	return inner, inner != text
}

// rawJSONTextMatch returns the predicate that column, a raw JSON column,
// contains the text bound at textArg or its JSON form bound at encodedArg,
// ignoring case. contains(lower(...)) matches exactly what ILIKE does with
// the escaped pattern, since ILIKE lowers both sides with the same function,
// and has no wildcards. Two ILIKEs would scan the long raw text twice; this
// costs about what the single ILIKE did.
func rawJSONTextMatch(column string, textArg, encodedArg int) string {
	return fmt.Sprintf("contains(lower(%s), lower($%d)) OR contains(lower(%s), lower($%d))", column, textArg, column, encodedArg)
}

// searchRawColumns are the raw JSON columns the text search reads besides the
// object ID, the title, the entity and the two identifiers: the object, its detection reasons (the
// names of the rules and indicators that matched, their descriptions and the
// matched strings) and its references.
var searchRawColumns = []string{"raw_object", "COALESCE(raw_reasons, '')", "COALESCE(raw_references, '')"}

func appendSearchFilter(query string, args []interface{}, argNum int, search string) (string, []interface{}, int) {
	if search == "" {
		return query, args, argNum
	}

	searchPattern := containsLikePattern(search)
	tests := make([]string, 0, 4+len(searchRawColumns))
	for _, column := range []string{"object_id", "title", "entity"} {
		tests = append(tests, fmt.Sprintf("%s ILIKE $%d ESCAPE '~'", column, argNum))
		args = append(args, searchPattern)
		argNum++
	}
	// The event ID and the scan ID match only as a whole. Both are short
	// random strings, so a part of one would match by chance: a search for
	// the Windows event 4688 would list the rows whose event ID holds those
	// digits, and a word would list every event of a scan whose ID holds it.
	tests = append(tests, fmt.Sprintf("lower($%d) IN (lower(event_id), lower(COALESCE(scan_id, '')))", argNum))
	args = append(args, search)
	argNum++
	// A path such as C:\Windows is stored as C:\\Windows inside the raw
	// JSON, so the raw columns also match the term as JSON writes it.
	encoded, differs := rawJSONText(search)
	for _, column := range searchRawColumns {
		if differs {
			tests = append(tests, rawJSONTextMatch(column, argNum, argNum+1))
			args = append(args, search, encoded)
			argNum += 2
			continue
		}
		tests = append(tests, fmt.Sprintf("%s ILIKE $%d ESCAPE '~'", column, argNum))
		args = append(args, searchPattern)
		argNum++
	}
	return query + " AND (" + strings.Join(tests, " OR ") + ")", args, argNum
}

func escapeLike(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r == '%' || r == '_' || r == '~' {
			b.WriteRune('~')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func displayHostname(hostname string) string {
	if strings.TrimSpace(hostname) == "" {
		return "(unknown)"
	}
	return hostname
}

func storedHostnameFilterValue(hostname string) string {
	if hostname == "(unknown)" {
		return ""
	}
	return hostname
}

// GetHostnameCountsContext returns counts by hostname, leaving out the rows
// that match one of exclusionPatterns, and stops when its request context is
// cancelled. Like the hostname facet of GetFilteredCountsWithFilterContext it
// keys a count by the stored hostname, which the hostname filter compares
// exactly, and an empty one by "(unknown)".
func (e *DuckDBEngine) GetHostnameCountsContext(ctx context.Context, exclusionPatterns []string) (map[string]int64, error) {
	return e.GetHostnameCountsInWindowContext(ctx, "", "", exclusionPatterns)
}

// GetHostnameCountsInWindowContext is GetHostnameCountsContext in the date
// window from minDate to maxDate (see countScope).
func (e *DuckDBEngine) GetHostnameCountsInWindowContext(ctx context.Context, minDate, maxDate string, exclusionPatterns []string) (map[string]int64, error) {
	query, args := countScope(`
		SELECT hostname, COUNT(*) as count
		FROM events
		WHERE TRUE`, minDate, maxDate, exclusionPatterns)
	rows, err := e.db.QueryContext(ctx, query+`
		GROUP BY hostname
		ORDER BY count DESC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int64)
	for rows.Next() {
		var hostname string
		var count int64
		if err := rows.Scan(&hostname, &count); err != nil {
			return nil, err
		}
		if hostname == "" {
			hostname = "(unknown)"
		}
		counts[hostname] = count
	}

	return counts, rows.Err()
}

// GetEventDetailContext returns full event detail by ID and stops when its
// request context is cancelled.
func (e *DuckDBEngine) GetEventDetailContext(ctx context.Context, eventID string) (*EventRow, error) {
	query := "SELECT " + eventDetailColumns + " FROM events WHERE event_id = $1 LIMIT 1"
	return scanEventDetail(e.db.QueryRowContext(ctx, query, eventID))
}

func setObservedAt(event *EventRow, value sql.NullTime) {
	if !value.Valid {
		return
	}
	observedAt := value.Time.UTC()
	event.ObservedAt = &observedAt
}

// EventExistsContext checks if an event with the given ID exists in the Parquet
// data and stops when its request context is cancelled.
func (e *DuckDBEngine) EventExistsContext(ctx context.Context, eventID string) (bool, error) {
	var count int
	err := e.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE event_id = $1", eventID).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetBucketsByScore returns time-bucketed max scores for score-based histogram
func (e *DuckDBEngine) GetBucketsByScore(from, to, bucket, minDate string) ([]ScoreBucket, error) {
	return e.GetBucketsByScoreWithFilterContext(context.Background(), bucket, EventsFilter{
		From: from, To: to, MinDate: minDate,
	})
}

// GetBucketsByScoreWithFilterContext returns score histogram buckets for a
// complete event filter context.
func (e *DuckDBEngine) GetBucketsByScoreWithFilterContext(ctx context.Context, bucket string, f EventsFilter) ([]ScoreBucket, error) {
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket,
		       COALESCE(hostname, '') AS hostname,
		       MAX(score) as max_score,
		       SUM(score) as sum_score,
		       COUNT(*) as count,
		       MAX(ts) as latest_ts
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate
	query, args, argNum = appendConfiguredTimeBounds(query, args, argNum, f.MinDate, f.MaxDate, false)
	query, args, argNum = appendExplicitTimeBounds(query, args, argNum, f.From, f.To, false)
	query, args, argNum = appendNonTemporalEventFilters(query, args, argNum, f)

	query += " GROUP BY 1, 2 ORDER BY 1, 2"

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var buckets []ScoreBucket
	for rows.Next() {
		var ts, latestTs time.Time
		var hostname string
		var maxScore, sumScore float64
		var count int64
		if err := rows.Scan(&ts, &hostname, &maxScore, &sumScore, &count, &latestTs); err != nil {
			return nil, err
		}
		bucketKey := ts.Format(time.RFC3339)
		if len(buckets) == 0 || buckets[len(buckets)-1].Bucket != bucketKey {
			buckets = append(buckets, ScoreBucket{
				Bucket: bucketKey, HostnameCounts: make(map[string]int64),
			})
		}
		current := &buckets[len(buckets)-1]
		if maxScore > current.MaxScore {
			current.MaxScore = maxScore
		}
		current.SumScore += sumScore
		current.Count += count
		if latestTs.After(current.LatestTs) {
			current.LatestTs = latestTs.UTC()
		}
		current.HostnameCounts[displayHostname(hostname)] += count
	}

	return buckets, rows.Err()
}

// Close closes the DuckDB connection
func (e *DuckDBEngine) Close() error {
	e.gate.mu.Lock()
	defer e.gate.mu.Unlock()
	e.scanEvidence.clear()
	return e.db.Close()
}
