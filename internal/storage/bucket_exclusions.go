package storage

import "context"

// BucketExclusions counts the rows in a filter's scope that the time-bucket
// queries (GetBucketsWithFilterContext and its by-type and by-score variants)
// leave out. Bucket rows plus both counts equal what
// GetFilteredCountsWithFilterContext counts for the same From and To.
type BucketExclusions struct {
	// UntimedRows have no position on the timeline. An explicit From or To
	// already leaves them out of the scope, so they are counted only without
	// one.
	UntimedRows int64 `json:"untimed_rows"`
	// BeforeMinDateRows are timed rows dated before MinDate: epoch and other
	// sentinel stamps, but also genuinely old or timestomped files.
	BeforeMinDateRows int64 `json:"before_min_date_rows"`
	// MinDate is the lower bound the bucket queries applied.
	MinDate string `json:"min_date"`
}

// CountBucketExclusionsContext counts the rows the bucket queries drop for f:
// untimed rows, and timed rows before f.MinDate (DefaultMinDate when empty,
// as in the bucket queries). It applies f's From/To bounds and non-temporal
// filters the way the bucket queries do. f.MaxDate is not applied; rows after
// it are not counted.
func (e *DuckDBEngine) CountBucketExclusionsContext(ctx context.Context, f EventsFilter) (*BucketExclusions, error) {
	minDate := f.MinDate
	if minDate == "" {
		minDate = DefaultMinDate
	}
	query := `
		SELECT COUNT(*) FILTER (WHERE NOT (` + timedEventsPredicate + `)) AS untimed_rows,
		       COUNT(*) FILTER (WHERE ` + timedEventsPredicate + ` AND ts < CAST($1 AS TIMESTAMP_NS)) AS before_min_date_rows
		FROM events
		WHERE 1=1
	`
	args := []interface{}{minDate}
	query, args, argNum := appendExplicitTimeBounds(query, args, 2, f.From, f.To, false)
	query, args, _ = appendNonTemporalEventFilters(query, args, argNum, f)

	result := &BucketExclusions{MinDate: minDate}
	if err := e.db.QueryRowContext(ctx, query, args...).Scan(&result.UntimedRows, &result.BeforeMinDateRows); err != nil {
		return nil, err
	}
	return result, nil
}
