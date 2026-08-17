package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	eventtypes "github.com/NextronSystems/thor-lens/internal/types"
	_ "github.com/marcboeker/go-duckdb"
)

// EventRow represents an event from query results
type EventRow struct {
	EventID       string    `json:"event_id"`
	ObjectID      string    `json:"object_id"`
	Ts            time.Time `json:"ts"`
	TsPrecision   string    `json:"ts_precision"`
	TimeKind      string    `json:"time_kind"`
	ObjectType    string    `json:"object_type"`
	Title         string    `json:"title"`
	Entity        string    `json:"entity"`
	RawObject     string    `json:"raw_object,omitempty"`
	RawReasons    string    `json:"raw_reasons,omitempty"`
	RawReferences string    `json:"raw_references,omitempty"`
	RawRecord     string    `json:"raw_record,omitempty"`
	Score         float64   `json:"score"`
	Hostname      string    `json:"hostname,omitempty"`
	Level         string    `json:"level,omitempty"`

	// Merged from annotations
	Tags               []string         `json:"tags,omitempty"`
	TagDetails         []Tag            `json:"tag_details,omitempty"`
	Bookmarked         bool             `json:"bookmarked,omitempty"`
	BookmarkCategories []string         `json:"bookmark_categories,omitempty"`
	Bookmarks          []Bookmark       `json:"bookmarks,omitempty"`
	CommentCount       int              `json:"comment_count,omitempty"`
	Comments           []Comment        `json:"comments,omitempty"`
	CaseDisposition    *CaseDisposition `json:"case_disposition,omitempty"`
}

// Bucket represents a time-bucket aggregation result
type Bucket struct {
	Bucket   string  `json:"bucket"`
	Count    int64   `json:"count"`
	MaxScore float64 `json:"max_score"`
}

// BucketByType represents a time-bucket with per-type counts for stacked histogram
type BucketByType struct {
	Bucket     string           `json:"bucket"`
	TypeCounts map[string]int64 `json:"type_counts"`
	Total      int64            `json:"total"`
	MaxScore   float64          `json:"max_score"`
}

// ScoreBucket represents a time-bucket with aggregated score
type ScoreBucket struct {
	Bucket   string  `json:"bucket"`
	MaxScore float64 `json:"max_score"`
	SumScore float64 `json:"sum_score"`
	Count    int64   `json:"count"`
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

// DefaultMinDate is the default minimum date for timeline filtering (excludes invalid timestamps)
const DefaultMinDate = "2000-01-01T00:00:00Z"

const timedEventsPredicate = "NOT (COALESCE(time_kind, '') = 'UNTIMED' OR COALESCE(ts_precision, '') = 'none')"

var entityRegistry = eventtypes.NewRegistry()

func canonicalEntity(storedEntity, objectType, rawObject, rawReasons string) string {
	if strings.TrimSpace(rawObject) != "" {
		handler := entityRegistry.Get(objectType)
		derived := handler.ExtractEntity(json.RawMessage(rawObject))
		if reasonAware, ok := handler.(eventtypes.ReasonAwareTypeHandler); ok {
			derived = reasonAware.ExtractEntityWithReasons(json.RawMessage(rawObject), json.RawMessage(rawReasons))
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
}

// NewDuckDBEngine creates a new DuckDB query engine
func NewDuckDBEngine(caseDir string) (*DuckDBEngine, error) {
	// Open in-memory DuckDB
	db, err := sql.Open("duckdb", "")
	if err != nil {
		return nil, fmt.Errorf("failed to open DuckDB: %w", err)
	}

	engine := &DuckDBEngine{
		db:      db,
		caseDir: caseDir,
	}

	// Create view over Parquet files
	if err := engine.createView(); err != nil {
		db.Close()
		return nil, err
	}

	return engine, nil
}

// createView creates a view over the Parquet files
func (e *DuckDBEngine) createView() error {
	eventsPath := filepath.Join(e.caseDir, "events", "**", "*.parquet")
	eventsPath = strings.ReplaceAll(eventsPath, "'", "''")

	// Cases are immutable and use one canonical schema, so DuckDB can bind the
	// dataset directly without inspecting and unioning every Parquet schema.
	query := fmt.Sprintf(`
		CREATE OR REPLACE VIEW events AS
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, raw_object, raw_reasons, raw_references,
		       COALESCE(raw_record, '') AS raw_record,
		       CAST(score AS DOUBLE) AS score,
		       COALESCE(hostname, '') AS hostname,
		       COALESCE(level, '') AS level,
		       CAST("month" AS DATE) AS event_month
		FROM read_parquet('%s', hive_partitioning=true)
	`, eventsPath)

	_, err := e.db.Exec(query)
	return err
}

// GetSchema returns the normalized events view schema.
func (e *DuckDBEngine) GetSchema() ([]ColumnInfo, error) {
	rows, err := e.db.Query("PRAGMA table_info('events')")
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

// GetTopEntities returns the most common non-empty entities with optional filters.
func (e *DuckDBEngine) GetTopEntities(objectType string, minScore float64, limit int) ([]EntityCount, error) {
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

	query += fmt.Sprintf(`
		GROUP BY entity, object_type
		ORDER BY count DESC, max_score DESC
		LIMIT $%d
	`, argNum)
	args = append(args, limit)

	rows, err := e.db.Query(query, args...)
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

// GetObjectTypeCounts returns counts by object type
func (e *DuckDBEngine) GetObjectTypeCounts() (map[string]int64, error) {
	rows, err := e.db.Query(`
		SELECT object_type, COUNT(*) as count
		FROM events
		GROUP BY object_type
		ORDER BY count DESC
	`)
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

// GetTimeKindCounts returns counts by time_kind
func (e *DuckDBEngine) GetTimeKindCounts() (map[string]int64, error) {
	rows, err := e.db.Query(`
		SELECT COALESCE(time_kind, '') as time_kind, COUNT(*) as count
		FROM events
		GROUP BY time_kind
		ORDER BY count DESC
	`)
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
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, minDate)
		argNum++
	}
	if maxDate != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP)",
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
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, from)
		argNum++
	}
	if to != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP)",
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
	// Build WHERE clause for time filtering
	whereClause := "WHERE 1=1"
	args := []interface{}{}
	argNum := 1

	whereClause, args, argNum = appendConfiguredTimeBounds(
		whereClause, args, argNum, f.MinDate, f.MaxDate, f.IncludeUntimed,
	)
	whereClause, args, argNum = appendExplicitTimeBounds(whereClause, args, argNum, f.From, f.To, f.IncludeUntimedInRange)
	if len(f.TimeKinds) > 0 {
		placeholders := make([]string, 0, len(f.TimeKinds))
		for _, timeKind := range f.TimeKinds {
			placeholders = append(placeholders, fmt.Sprintf("$%d", argNum))
			if timeKind == "(empty)" {
				timeKind = ""
			}
			args = append(args, timeKind)
			argNum++
		}
		operator := "IN"
		if strings.EqualFold(f.TimeKindMode, "exclude") {
			operator = "NOT IN"
		}
		whereClause += " AND COALESCE(time_kind, '') " + operator + " (" + strings.Join(placeholders, ", ") + ")"
	}
	if len(f.EventIDs) > 0 {
		placeholders := make([]string, 0, len(f.EventIDs))
		for _, eventID := range f.EventIDs {
			placeholders = append(placeholders, fmt.Sprintf("$%d", argNum))
			args = append(args, eventID)
			argNum++
		}
		whereClause += " AND event_id IN (" + strings.Join(placeholders, ", ") + ")"
	}

	result := &FilteredCountsResult{
		ObjectTypes: make(map[string]int64),
		TimeKinds:   make(map[string]int64),
	}

	// GROUPING SETS computes both facets from a single Parquet scan. Running two
	// independent GROUP BY queries roughly doubled filter latency on large cases.
	query := fmt.Sprintf(`
		SELECT object_type, COALESCE(time_kind, '') AS time_kind,
		       GROUPING_ID(object_type, COALESCE(time_kind, '')) AS facet,
		       COUNT(*) AS count
		FROM events
		%s
		GROUP BY GROUPING SETS (
			(object_type),
			(COALESCE(time_kind, ''))
		)
		ORDER BY facet, count DESC
	`, whereClause)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var objectType, timeKind sql.NullString
		var facet int64
		var count int64
		if err := rows.Scan(&objectType, &timeKind, &facet, &count); err != nil {
			return nil, err
		}
		switch facet {
		case 1:
			if objectType.Valid {
				result.ObjectTypes[objectType.String] = count
			}
		case 2:
			value := timeKind.String
			if value == "" {
				value = "(empty)"
			}
			result.TimeKinds[value] = count
		}
	}
	return result, rows.Err()
}

// GetBuckets returns time-bucketed event counts (with min date filter for timeline)
func (e *DuckDBEngine) GetBuckets(from, to, bucket, objectType, minDate string) ([]Bucket, error) {
	// Build query with optional filters
	// Cast ts to TIMESTAMP to work with date_trunc (which doesn't accept TIMESTAMPTZ)
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, COUNT(*) as count, MAX(score) as max_score
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate

	// Apply minimum date filter (excludes invalid/empty timestamps)
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(
		" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
		argNum, argNum,
	)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, to)
		argNum++
	}

	if objectType != "" {
		query += fmt.Sprintf(" AND object_type = $%d", argNum)
		args = append(args, objectType)
		argNum++
	}

	query += " GROUP BY 1 ORDER BY 1"

	rows, err := e.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var buckets []Bucket
	for rows.Next() {
		var b Bucket
		var ts time.Time
		if err := rows.Scan(&ts, &b.Count, &b.MaxScore); err != nil {
			return nil, err
		}
		b.Bucket = ts.Format(time.RFC3339)
		buckets = append(buckets, b)
	}

	return buckets, rows.Err()
}

// GetBucketsByType returns time-bucketed event counts grouped by object type (for stacked histogram)
func (e *DuckDBEngine) GetBucketsByType(from, to, bucket, minDate string) ([]BucketByType, error) {
	return e.GetBucketsByTypeContext(context.Background(), from, to, bucket, minDate)
}

// GetBucketsByTypeContext returns count histogram buckets and supports
// cancellation when a newer UI request supersedes the current one.
func (e *DuckDBEngine) GetBucketsByTypeContext(ctx context.Context, from, to, bucket, minDate string) ([]BucketByType, error) {
	// Build query with optional filters
	// Cast ts to TIMESTAMP to work with date_trunc (which doesn't accept TIMESTAMPTZ)
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, object_type, COUNT(*) as count, MAX(score) as max_score
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate

	// Apply minimum date filter (excludes invalid/empty timestamps)
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(
		" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
		argNum, argNum,
	)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, to)
		argNum++
	}

	query += " GROUP BY 1, 2 ORDER BY 1, 2"

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Collect results into a map keyed by bucket
	bucketMap := make(map[string]*BucketByType)
	for rows.Next() {
		var ts time.Time
		var objectType string
		var count int64
		var maxScore float64
		if err := rows.Scan(&ts, &objectType, &count, &maxScore); err != nil {
			return nil, err
		}
		bucketKey := ts.Format(time.RFC3339)
		if bucketMap[bucketKey] == nil {
			bucketMap[bucketKey] = &BucketByType{
				Bucket:     bucketKey,
				TypeCounts: make(map[string]int64),
			}
		}
		bucketMap[bucketKey].TypeCounts[objectType] = count
		bucketMap[bucketKey].Total += count
		if maxScore > bucketMap[bucketKey].MaxScore {
			bucketMap[bucketKey].MaxScore = maxScore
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
	Search                string
	EventIDs              []string // Filter to only these event IDs (for tag/bookmark filtering)
	MinScore              float64  // Filter events with score >= MinScore
	MaxScore              *float64 // Optional inclusive maximum score; pointer preserves max_score=0
	ExclusionPatterns     []string // Patterns to exclude from results
	Hostname              string   // Filter by single hostname
	Hostnames             []string // Filter by multiple hostnames
	PartitionMonth        string   // Optional month hint for a point lookup
	SortBy                string   // "timestamp" (default) or "score"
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
	// Use CAST for timestamp comparison to handle various ISO 8601 formats.
	query := `
		SELECT event_id, ts
		FROM events
		WHERE 1=1
	`
	args := []interface{}{}
	argNum := 1

	query, args, argNum = appendConfiguredTimeBounds(
		query, args, argNum, f.MinDate, f.MaxDate, f.IncludeUntimed,
	)
	query, args, argNum = appendExplicitTimeBounds(query, args, argNum, f.From, f.To, f.IncludeUntimedInRange)
	if f.PartitionMonth != "" {
		query += fmt.Sprintf(
			" AND event_month = CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE)",
			argNum,
		)
		args = append(args, f.PartitionMonth)
		argNum++
	}

	if f.ObjectType != "" {
		query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) = $%d", argNum)
		args = append(args, strings.ToLower(strings.TrimSpace(f.ObjectType)))
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		placeholders := ""
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, strings.ToLower(strings.TrimSpace(ot)))
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) IN (%s)", placeholders)
		}
	}

	// Filter by time_kind values
	if len(f.TimeKinds) > 0 {
		placeholders := ""
		for i, tk := range f.TimeKinds {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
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
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') IN (%s)", placeholders)
		}
	}

	query, args, argNum = appendSearchFilter(query, args, argNum, f.Search)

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

	// Filter by specific event IDs (used for tag/bookmark filtering)
	if len(f.EventIDs) > 0 {
		placeholders := ""
		for i, eventID := range f.EventIDs {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, eventID)
			argNum++
		}
		query += fmt.Sprintf(" AND event_id IN (%s)", placeholders)
	}

	// Apply exclusion patterns - exclude events matching any pattern
	for _, pattern := range f.ExclusionPatterns {
		// Use ILIKE for case-insensitive matching, check entity, title, and raw_object
		query += fmt.Sprintf(" AND NOT (entity ILIKE $%d ESCAPE '~' OR title ILIKE $%d ESCAPE '~' OR raw_object ILIKE $%d ESCAPE '~')", argNum, argNum+1, argNum+2)
		searchPattern := containsLikePattern(pattern)
		args = append(args, searchPattern, searchPattern, searchPattern)
		argNum += 3
	}

	// Filter by hostname
	if f.Hostname != "" {
		query += fmt.Sprintf(" AND hostname = $%d", argNum)
		args = append(args, f.Hostname)
		argNum++
	} else if len(f.Hostnames) > 0 {
		placeholders := ""
		for i, h := range f.Hostnames {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, h)
			argNum++
		}
		query += fmt.Sprintf(" AND hostname IN (%s)", placeholders)
	}

	pageOffset := f.Offset
	sortBy := strings.ToLower(f.SortBy)
	sortTimedPredicate := timedEventsPredicate
	if f.NonChronologicalLast {
		sortTimedPredicate = "(" + timedEventsPredicate + " AND EXTRACT(YEAR FROM CAST(ts AS TIMESTAMP)) > 1601)"
	}
	if f.AnchorEventID != "" && !f.AnchorTimestamp.IsZero() &&
		(sortBy == "" || sortBy == "timestamp") && !f.SortDescending {
		anchoredOffset, err := e.timestampAnchorOffset(
			ctx,
			query,
			args,
			argNum,
			f.AnchorEventID,
			f.AnchorTimestamp,
			f.AnchorUntimed,
			requestedLimit,
		)
		if err != nil {
			return nil, err
		}
		pageOffset = anchoredOffset
	}

	// Include the exact filtered result count with the page. This avoids a
	// second count query while giving the UI trustworthy scope information.
	query = strings.Replace(
		query,
		"SELECT event_id, ts",
		"SELECT event_id, ts, COUNT(*) OVER() AS total",
		1,
	)

	switch sortBy {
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
		query += " ORDER BY " + unscoredRank + ", score " + direction + ", CASE WHEN " + sortTimedPredicate + " THEN 0 ELSE 1 END, ts, event_id"
	default:
		direction := "ASC"
		if f.SortDescending {
			direction = "DESC"
		}
		query += " ORDER BY CASE WHEN " + sortTimedPredicate + " THEN 0 ELSE 1 END, ts " + direction + ", event_id"
	}
	query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", argNum, argNum+1)
	args = append(args, requestedLimit+1, pageOffset)

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pageKeys := make([]eventPageKey, 0, requestedLimit+1)
	var total int64
	for rows.Next() {
		var key eventPageKey
		if err := rows.Scan(&key.eventID, &key.ts, &total); err != nil {
			return nil, err
		}
		pageKeys = append(pageKeys, key)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	hasMore := len(pageKeys) > requestedLimit
	if hasMore {
		pageKeys = pageKeys[:requestedLimit]
	}
	events, err := e.loadEventSummaries(ctx, pageKeys)
	if err != nil {
		return nil, err
	}

	// Count events that match filters but are outside time range
	hiddenCount := int64(0)
	if f.Search != "" && (f.MinDate != "" || f.MaxDate != "") {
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

// timestampAnchorOffset returns an offset for a full page centered as closely
// as possible on the selected event. filteredQuery must contain the complete
// event WHERE clause but no ORDER BY or LIMIT.
func (e *DuckDBEngine) timestampAnchorOffset(
	ctx context.Context,
	filteredQuery string,
	filterArgs []interface{},
	nextArg int,
	anchorEventID string,
	anchorTimestamp time.Time,
	anchorUntimed bool,
	limit int,
) (int, error) {
	anchorSource := strings.Replace(
		filteredQuery,
		"SELECT event_id, ts",
		"SELECT event_id, ts, "+timedEventsPredicate+" AS is_timed",
		1,
	)
	timestampArg := fmt.Sprintf("$%d", nextArg)
	eventIDArg := fmt.Sprintf("$%d", nextArg+1)
	withinGroupPrecedes := fmt.Sprintf(
		"(ts < CAST(%s AS TIMESTAMP) OR (ts = CAST(%s AS TIMESTAMP) AND event_id < %s))",
		timestampArg,
		timestampArg,
		eventIDArg,
	)
	precedesAnchor := "(is_timed AND " + withinGroupPrecedes + ")"
	if anchorUntimed {
		precedesAnchor = "(is_timed OR (NOT is_timed AND " + withinGroupPrecedes + "))"
	}

	query := `
		SELECT
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE ` + precedesAnchor + `) AS preceding
		FROM (` + anchorSource + `) AS filtered_events
	`
	args := append([]interface{}{}, filterArgs...)
	args = append(args, anchorTimestamp, anchorEventID)

	var total int64
	var preceding int64
	if err := e.db.QueryRowContext(ctx, query, args...).Scan(&total, &preceding); err != nil {
		return 0, err
	}

	offset := int(preceding) - limit/2
	if offset < 0 {
		offset = 0
	}
	maxOffset := int(total) - limit
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	return offset, nil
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
	placeholders := make([]string, 0, len(pageKeys))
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
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)+1))
		args = append(args, key.eventID)
	}

	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, score, hostname, level
		FROM events
		WHERE event_month >= CAST(date_trunc('month', CAST($1 AS TIMESTAMP)) AS DATE)
		  AND event_month <= CAST(date_trunc('month', CAST($2 AS TIMESTAMP)) AS DATE)
		  AND event_id IN (` + strings.Join(placeholders, ", ") + `)
	`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	eventsByID := make(map[string]EventRow, len(pageKeys))
	for rows.Next() {
		var event EventRow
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
		); err != nil {
			return nil, err
		}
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

// GetEventsAroundTime returns a balanced selection of events around center.
// The pivot is always selected when it is present, and the remaining capacity
// alternates between the nearest events before and after the center. Events at
// the exact center that are not the pivot participate as a third group. The
// final result is chronological for readability.
func (e *DuckDBEngine) GetEventsAroundTime(center, from, to time.Time, pivotEventID string, limit int) (*EventsAroundTimeResult, error) {
	if limit <= 0 {
		limit = 100
	}

	query := `
		WITH window_index AS (
			SELECT event_id, ts,
			       COUNT(*) OVER () AS total,
			       CASE
			           WHEN $4 <> '' AND event_id = $4 THEN 0
			           WHEN ts < CAST($1 AS TIMESTAMP) THEN 1
			           WHEN ts > CAST($1 AS TIMESTAMP) THEN 2
			           ELSE 3
			       END AS proximity_side,
			       ABS(epoch(CAST(ts AS TIMESTAMP)) - epoch(CAST($1 AS TIMESTAMP))) AS proximity_distance
			FROM events
			WHERE ` + timedEventsPredicate + `
			  AND event_month >= CAST(date_trunc('month', CAST($2 AS TIMESTAMP)) AS DATE)
			  AND event_month <= CAST(date_trunc('month', CAST($3 AS TIMESTAMP)) AS DATE)
			  AND ts >= CAST($2 AS TIMESTAMP)
			  AND ts <= CAST($3 AS TIMESTAMP)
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
			LIMIT $5
		)
		SELECT e.event_id, e.object_id, e.ts, e.ts_precision, e.time_kind, e.object_type,
		       e.title, e.entity, e.score, e.hostname, e.level,
		       COALESCE(e.raw_object, ''), COALESCE(e.raw_reasons, ''), selected_ids.total
		FROM selected_ids
		JOIN events AS e ON e.event_id = selected_ids.event_id
		ORDER BY e.ts, e.event_id
	`

	rows, err := e.db.Query(
		query,
		center.UTC().Format(time.RFC3339Nano),
		from.UTC().Format(time.RFC3339Nano),
		to.UTC().Format(time.RFC3339Nano),
		pivotEventID,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]EventRow, 0, limit)
	var total int64
	for rows.Next() {
		var evt EventRow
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
			&rawObject,
			&rawReasons,
			&total,
		); err != nil {
			return nil, err
		}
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
	args := []interface{}{}
	argNum := 1

	// We want events that match the search but are OUTSIDE the time range
	// So: (ts < minDate OR ts > maxDate) AND matches other filters
	var timeConditions []string

	if f.MinDate != "" {
		timeConditions = append(timeConditions, fmt.Sprintf("ts < CAST($%d AS TIMESTAMP)", argNum))
		args = append(args, f.MinDate)
		argNum++
	}

	if f.MaxDate != "" {
		timeConditions = append(timeConditions, fmt.Sprintf("ts > CAST($%d AS TIMESTAMP)", argNum))
		args = append(args, f.MaxDate)
		argNum++
	}

	if len(timeConditions) == 0 {
		return 0, nil
	}

	// Events outside the global time range
	query += " AND (" + timeConditions[0]
	for i := 1; i < len(timeConditions); i++ {
		query += " OR " + timeConditions[i]
	}
	query += ")"

	// Apply other filters (object type, time kinds, search)
	if f.ObjectType != "" {
		query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) = $%d", argNum)
		args = append(args, strings.ToLower(strings.TrimSpace(f.ObjectType)))
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		placeholders := ""
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, strings.ToLower(strings.TrimSpace(ot)))
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND LOWER(TRIM(object_type)) IN (%s)", placeholders)
		}
	}

	if len(f.TimeKinds) > 0 {
		placeholders := ""
		for i, tk := range f.TimeKinds {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			if tk == "(empty)" {
				args = append(args, "")
			} else {
				args = append(args, tk)
			}
			argNum++
		}
		mode := strings.ToLower(f.TimeKindMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND COALESCE(time_kind, '') IN (%s)", placeholders)
		}
	}

	query, args, argNum = appendSearchFilter(query, args, argNum, f.Search)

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

	if len(f.EventIDs) > 0 {
		placeholders := ""
		for i, eventID := range f.EventIDs {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, eventID)
			argNum++
		}
		query += fmt.Sprintf(" AND event_id IN (%s)", placeholders)
	}

	for _, pattern := range f.ExclusionPatterns {
		query += fmt.Sprintf(" AND NOT (entity ILIKE $%d ESCAPE '~' OR title ILIKE $%d ESCAPE '~' OR raw_object ILIKE $%d ESCAPE '~')", argNum, argNum+1, argNum+2)
		searchPattern := containsLikePattern(pattern)
		args = append(args, searchPattern, searchPattern, searchPattern)
		argNum += 3
	}

	if f.Hostname != "" {
		query += fmt.Sprintf(" AND hostname = $%d", argNum)
		args = append(args, f.Hostname)
		argNum++
	} else if len(f.Hostnames) > 0 {
		placeholders := ""
		for i, hostname := range f.Hostnames {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, hostname)
			argNum++
		}
		query += fmt.Sprintf(" AND hostname IN (%s)", placeholders)
	}

	var count int64
	err := e.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

func containsLikePattern(value string) string {
	return "%" + escapeLike(value) + "%"
}

func appendSearchFilter(query string, args []interface{}, argNum int, search string) (string, []interface{}, int) {
	if search == "" {
		return query, args, argNum
	}

	query += fmt.Sprintf(
		" AND (object_id ILIKE $%d ESCAPE '~' OR title ILIKE $%d ESCAPE '~' OR entity ILIKE $%d ESCAPE '~' OR raw_object ILIKE $%d ESCAPE '~' OR COALESCE(raw_references, '') ILIKE $%d ESCAPE '~')",
		argNum, argNum+1, argNum+2, argNum+3, argNum+4,
	)
	searchPattern := containsLikePattern(search)
	args = append(args, searchPattern, searchPattern, searchPattern, searchPattern, searchPattern)
	return query, args, argNum + 5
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

// GetHostnameCounts returns counts by hostname
func (e *DuckDBEngine) GetHostnameCounts() (map[string]int64, error) {
	rows, err := e.db.Query(`
		SELECT hostname, COUNT(*) as count
		FROM events
		GROUP BY hostname
		ORDER BY count DESC
	`)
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

// GetEventDetail returns full event detail by ID
func (e *DuckDBEngine) GetEventDetail(eventID string) (*EventRow, error) {
	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, raw_object, raw_reasons, raw_references, raw_record,
		       score, hostname, level
		FROM events
		WHERE event_id = $1
		LIMIT 1
	`

	var evt EventRow
	var rawReasons, rawReferences, rawRecord sql.NullString

	err := e.db.QueryRow(query, eventID).Scan(
		&evt.EventID,
		&evt.ObjectID,
		&evt.Ts,
		&evt.TsPrecision,
		&evt.TimeKind,
		&evt.ObjectType,
		&evt.Title,
		&evt.Entity,
		&evt.RawObject,
		&rawReasons,
		&rawReferences,
		&rawRecord,
		&evt.Score,
		&evt.Hostname,
		&evt.Level,
	)
	if err != nil {
		return nil, err
	}

	if rawReasons.Valid {
		evt.RawReasons = rawReasons.String
	}
	if rawReferences.Valid {
		evt.RawReferences = rawReferences.String
	}
	if rawRecord.Valid {
		evt.RawRecord = rawRecord.String
	}
	evt.Entity = canonicalEntity(evt.Entity, evt.ObjectType, evt.RawObject, evt.RawReasons)

	return &evt, nil
}

// EventExists checks if an event with the given ID exists in the Parquet data
func (e *DuckDBEngine) EventExists(eventID string) (bool, error) {
	var count int
	err := e.db.QueryRow("SELECT COUNT(*) FROM events WHERE event_id = $1", eventID).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetBucketsByScore returns time-bucketed max scores for score-based histogram
func (e *DuckDBEngine) GetBucketsByScore(from, to, bucket, minDate string) ([]ScoreBucket, error) {
	return e.GetBucketsByScoreContext(context.Background(), from, to, bucket, minDate)
}

// GetBucketsByScoreContext returns score histogram buckets and supports
// cancellation when a newer UI request supersedes the current one.
func (e *DuckDBEngine) GetBucketsByScoreContext(ctx context.Context, from, to, bucket, minDate string) ([]ScoreBucket, error) {
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, 
		       MAX(score) as max_score,
		       SUM(score) as sum_score,
		       COUNT(*) as count
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	query += " AND " + timedEventsPredicate

	// Apply minimum date filter
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(
		" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
		argNum, argNum,
	)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(
			" AND event_month >= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts >= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(
			" AND event_month <= CAST(date_trunc('month', CAST($%d AS TIMESTAMP)) AS DATE) AND ts <= CAST($%d AS TIMESTAMP)",
			argNum, argNum,
		)
		args = append(args, to)
		argNum++
	}

	query += " GROUP BY 1 ORDER BY 1"

	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var buckets []ScoreBucket
	for rows.Next() {
		var b ScoreBucket
		var ts time.Time
		if err := rows.Scan(&ts, &b.MaxScore, &b.SumScore, &b.Count); err != nil {
			return nil, err
		}
		b.Bucket = ts.Format(time.RFC3339)
		buckets = append(buckets, b)
	}

	return buckets, rows.Err()
}

// Close closes the DuckDB connection
func (e *DuckDBEngine) Close() error {
	return e.db.Close()
}
