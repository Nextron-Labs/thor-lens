package storage

import "context"

// BucketExclusions counts the rows in a filter's scope that the time-bucket
// queries (GetBucketsWithFilterContext and its by-type and by-score variants)
// leave out. Bucket rows plus all three counts equal what
// GetFilteredCountsWithFilterContext counts for the same filter without
// MinDate and MaxDate, with IncludeUntimed set when it has no From or To.
type BucketExclusions struct {
	// UntimedRows have no position on the timeline. An explicit From or To
	// already leaves them out of the scope, so they are counted only without
	// one.
	UntimedRows int64 `json:"untimed_rows"`
	// BeforeMinDateRows are timed rows dated before MinDate: epoch and other
	// sentinel stamps, but also genuinely old or timestomped files. Like
	// AfterMaxDateRows, they are outside the filter's date window, which
	// leaves them out of the facet counts too.
	BeforeMinDateRows int64 `json:"before_min_date_rows"`
	// AfterMaxDateRows are timed rows dated after MaxDate.
	AfterMaxDateRows int64 `json:"after_max_date_rows"`
	// MinDate and MaxDate are the window the bucket queries applied; an empty
	// one is open.
	MinDate string `json:"min_date"`
	MaxDate string `json:"max_date"`
}

// CountBucketExclusionsContext counts the rows the bucket queries drop for f:
// untimed rows, and timed rows before f.MinDate or after f.MaxDate, when set.
// It applies f's From/To bounds and non-temporal filters the way the bucket
// queries do.
func (e *DuckDBEngine) CountBucketExclusionsContext(ctx context.Context, f EventsFilter) (*BucketExclusions, error) {
	query := `
		SELECT COUNT(*) FILTER (WHERE NOT (` + timedEventsPredicate + `)) AS untimed_rows,
		       COUNT(*) FILTER (WHERE ` + timedEventsPredicate + ` AND $1 <> '' AND ts < CAST(NULLIF($1, '') AS TIMESTAMP_NS)) AS before_min_date_rows,
		       COUNT(*) FILTER (WHERE ` + timedEventsPredicate + ` AND $2 <> '' AND ts > CAST(NULLIF($2, '') AS TIMESTAMP_NS)) AS after_max_date_rows
		FROM events
		WHERE 1=1
	`
	args := []interface{}{f.MinDate, f.MaxDate}
	query, args, argNum := appendExplicitTimeBounds(query, args, 3, f.From, f.To, false)
	query, args, _ = appendNonTemporalEventFilters(query, args, argNum, f)

	result := &BucketExclusions{MinDate: f.MinDate, MaxDate: f.MaxDate}
	if err := e.db.QueryRowContext(ctx, query, args...).Scan(&result.UntimedRows, &result.BeforeMinDateRows, &result.AfterMaxDateRows); err != nil {
		return nil, err
	}
	return result, nil
}
