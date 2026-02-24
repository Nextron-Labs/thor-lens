package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"time"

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
	Score         float64   `json:"score"`

	// Merged from annotations
	Tags         []string  `json:"tags,omitempty"`
	Bookmarked   bool      `json:"bookmarked,omitempty"`
	CommentCount int       `json:"comment_count,omitempty"`
	Comments     []Comment `json:"comments,omitempty"`
}

// Bucket represents a time-bucket aggregation result
type Bucket struct {
	Bucket string `json:"bucket"`
	Count  int64  `json:"count"`
}

// BucketByType represents a time-bucket with per-type counts for stacked histogram
type BucketByType struct {
	Bucket     string           `json:"bucket"`
	TypeCounts map[string]int64 `json:"type_counts"`
	Total      int64            `json:"total"`
}

// ScoreBucket represents a time-bucket with aggregated score
type ScoreBucket struct {
	Bucket   string  `json:"bucket"`
	MaxScore float64 `json:"max_score"`
	SumScore float64 `json:"sum_score"`
	Count    int64   `json:"count"`
}

// DefaultMinDate is the default minimum date for timeline filtering (excludes invalid timestamps)
const DefaultMinDate = "2000-01-01T00:00:00Z"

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

	// Create view with hive partitioning
	query := fmt.Sprintf(`
		CREATE OR REPLACE VIEW events AS
		SELECT * FROM read_parquet('%s', hive_partitioning=true)
	`, eventsPath)

	_, err := e.db.Exec(query)
	return err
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

// GetFilteredCounts returns object type and time kind counts filtered by time range
func (e *DuckDBEngine) GetFilteredCounts(from, to, minDate, maxDate string) (*FilteredCountsResult, error) {
	// Build WHERE clause for time filtering
	whereClause := "WHERE 1=1"
	args := []interface{}{}
	argNum := 1

	if minDate != "" {
		whereClause += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, minDate)
		argNum++
	}
	if maxDate != "" {
		whereClause += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, maxDate)
		argNum++
	}
	if from != "" {
		whereClause += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, from)
		argNum++
	}
	if to != "" {
		whereClause += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, to)
		argNum++
	}

	result := &FilteredCountsResult{
		ObjectTypes: make(map[string]int64),
		TimeKinds:   make(map[string]int64),
	}

	// Get object type counts
	query := fmt.Sprintf(`
		SELECT object_type, COUNT(*) as count
		FROM events
		%s
		GROUP BY object_type
		ORDER BY count DESC
	`, whereClause)

	rows, err := e.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var objectType string
		var count int64
		if err := rows.Scan(&objectType, &count); err != nil {
			rows.Close()
			return nil, err
		}
		result.ObjectTypes[objectType] = count
	}
	rows.Close()

	// Get time kind counts
	query = fmt.Sprintf(`
		SELECT COALESCE(time_kind, '') as time_kind, COUNT(*) as count
		FROM events
		%s
		GROUP BY time_kind
		ORDER BY count DESC
	`, whereClause)

	rows, err = e.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var timeKind string
		var count int64
		if err := rows.Scan(&timeKind, &count); err != nil {
			rows.Close()
			return nil, err
		}
		if timeKind == "" {
			timeKind = "(empty)"
		}
		result.TimeKinds[timeKind] = count
	}
	rows.Close()

	return result, nil
}

// GetBuckets returns time-bucketed event counts (with min date filter for timeline)
func (e *DuckDBEngine) GetBuckets(from, to, bucket, objectType, minDate string) ([]Bucket, error) {
	// Build query with optional filters
	// Cast ts to TIMESTAMP to work with date_trunc (which doesn't accept TIMESTAMPTZ)
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, COUNT(*) as count
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	// Apply minimum date filter (excludes invalid/empty timestamps)
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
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
		if err := rows.Scan(&ts, &b.Count); err != nil {
			return nil, err
		}
		b.Bucket = ts.Format(time.RFC3339)
		buckets = append(buckets, b)
	}

	return buckets, rows.Err()
}

// GetBucketsByType returns time-bucketed event counts grouped by object type (for stacked histogram)
func (e *DuckDBEngine) GetBucketsByType(from, to, bucket, minDate string) ([]BucketByType, error) {
	// Build query with optional filters
	// Cast ts to TIMESTAMP to work with date_trunc (which doesn't accept TIMESTAMPTZ)
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, object_type, COUNT(*) as count
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	// Apply minimum date filter (excludes invalid/empty timestamps)
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, to)
		argNum++
	}

	query += " GROUP BY 1, 2 ORDER BY 1, 2"

	rows, err := e.db.Query(query, args...)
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
		if err := rows.Scan(&ts, &objectType, &count); err != nil {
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
	From              string   // User-selected from date
	To                string   // User-selected to date
	MinDate           string   // Global min date from settings (excludes old events)
	MaxDate           string   // Global max date from settings (excludes future events)
	ObjectType        string
	ObjectTypes       []string
	ObjectTypeMode    string // "include" or "exclude"
	TimeKinds         []string // Filter by time_kind values
	TimeKindMode      string   // "include" or "exclude"
	Search            string
	EventIDs          []string // Filter to only these event IDs (for tag/bookmark filtering)
	MinScore          float64  // Filter events with score >= MinScore
	ExclusionPatterns []string // Patterns to exclude from results
	Limit             int
	Offset            int
}

// EventsResult contains the events and metadata about hidden events
type EventsResult struct {
	Events            []EventRow `json:"events"`
	HiddenByTimeRange int64      `json:"hidden_by_time_range"`
}

// GetEvents returns paged events with optional filters
func (e *DuckDBEngine) GetEvents(f EventsFilter) (*EventsResult, error) {
	// Use CAST for timestamp comparison to handle various ISO 8601 formats
	// Include score in SELECT, using COALESCE for backwards compatibility with old parquet files
	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type, title, entity, COALESCE(score, 0) as score
		FROM events
		WHERE 1=1
	`
	args := []interface{}{}
	argNum := 1

	// Apply global min date filter
	if f.MinDate != "" {
		query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, f.MinDate)
		argNum++
	}

	// Apply global max date filter
	if f.MaxDate != "" {
		query += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, f.MaxDate)
		argNum++
	}

	// Apply user-selected from date
	if f.From != "" {
		query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, f.From)
		argNum++
	}

	// Apply user-selected to date
	if f.To != "" {
		query += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, f.To)
		argNum++
	}

	if f.ObjectType != "" {
		query += fmt.Sprintf(" AND object_type = $%d", argNum)
		args = append(args, f.ObjectType)
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		placeholders := ""
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, ot)
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND object_type NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND object_type IN (%s)", placeholders)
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

	if f.Search != "" {
		query += fmt.Sprintf(" AND (title ILIKE $%d OR entity ILIKE $%d OR raw_object ILIKE $%d)", argNum, argNum+1, argNum+2)
		searchPattern := "%" + f.Search + "%"
		args = append(args, searchPattern, searchPattern, searchPattern)
		argNum += 3
	}

	// Filter by minimum score
	if f.MinScore > 0 {
		query += fmt.Sprintf(" AND COALESCE(score, 0) >= $%d", argNum)
		args = append(args, f.MinScore)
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
		query += fmt.Sprintf(" AND NOT (entity ILIKE $%d OR title ILIKE $%d OR raw_object ILIKE $%d)", argNum, argNum+1, argNum+2)
		searchPattern := "%" + pattern + "%"
		args = append(args, searchPattern, searchPattern, searchPattern)
		argNum += 3
	}

	query += " ORDER BY ts"
	query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", argNum, argNum+1)
	args = append(args, f.Limit, f.Offset)

	rows, err := e.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []EventRow
	for rows.Next() {
		var evt EventRow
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
		); err != nil {
			return nil, err
		}
		events = append(events, evt)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Count events that match filters but are outside time range
	hiddenCount := int64(0)
	if f.Search != "" && (f.MinDate != "" || f.MaxDate != "") {
		hiddenCount, _ = e.countHiddenEvents(f)
	}

	return &EventsResult{
		Events:            events,
		HiddenByTimeRange: hiddenCount,
	}, nil
}

// countHiddenEvents counts events that match the search but are outside the min/max date range
func (e *DuckDBEngine) countHiddenEvents(f EventsFilter) (int64, error) {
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
		query += fmt.Sprintf(" AND object_type = $%d", argNum)
		args = append(args, f.ObjectType)
		argNum++
	} else if len(f.ObjectTypes) > 0 {
		placeholders := ""
		for i, ot := range f.ObjectTypes {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += fmt.Sprintf("$%d", argNum)
			args = append(args, ot)
			argNum++
		}
		mode := strings.ToLower(f.ObjectTypeMode)
		if mode == "exclude" {
			query += fmt.Sprintf(" AND object_type NOT IN (%s)", placeholders)
		} else {
			query += fmt.Sprintf(" AND object_type IN (%s)", placeholders)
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

	if f.Search != "" {
		query += fmt.Sprintf(" AND (title ILIKE $%d OR entity ILIKE $%d)", argNum, argNum+1)
		searchPattern := "%" + f.Search + "%"
		args = append(args, searchPattern, searchPattern)
	}

	var count int64
	err := e.db.QueryRow(query, args...).Scan(&count)
	return count, err
}

// GetEventDetail returns full event detail by ID
func (e *DuckDBEngine) GetEventDetail(eventID string) (*EventRow, error) {
	query := `
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type, 
		       title, entity, raw_object, raw_reasons, raw_references, COALESCE(score, 0) as score
		FROM events
		WHERE event_id = $1
		LIMIT 1
	`

	var evt EventRow
	var rawReasons, rawReferences sql.NullString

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
		&evt.Score,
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
	query := `
		SELECT date_trunc($1, CAST(ts AS TIMESTAMP)) as bucket, 
		       MAX(COALESCE(score, 0)) as max_score,
		       SUM(COALESCE(score, 0)) as sum_score,
		       COUNT(*) as count
		FROM events
		WHERE 1=1
	`
	args := []interface{}{bucket}
	argNum := 2

	// Apply minimum date filter
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
	args = append(args, minDate)
	argNum++

	if from != "" {
		query += fmt.Sprintf(" AND ts >= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, from)
		argNum++
	}

	if to != "" {
		query += fmt.Sprintf(" AND ts <= CAST($%d AS TIMESTAMP)", argNum)
		args = append(args, to)
		argNum++
	}

	query += " GROUP BY 1 ORDER BY 1"

	rows, err := e.db.Query(query, args...)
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

