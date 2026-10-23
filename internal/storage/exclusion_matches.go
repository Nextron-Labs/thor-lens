package storage

import (
	"context"
	"database/sql"
)

// ExclusionMatches describes the timeline rows that one exclusion pattern
// hides.
type ExclusionMatches struct {
	// HiddenRows counts the rows the pattern hides and TotalRows all rows of
	// the case, timed and untimed.
	HiddenRows int64
	TotalRows  int64
	// MaxHiddenScore is the highest score among the hidden rows, or nil when
	// the pattern hides none.
	MaxHiddenScore *float64
}

// CountExclusionMatchesContext counts the rows that pattern hides from the
// event queries, over the whole case and regardless of any other saved
// pattern. It builds the predicate with the same filter code as those queries,
// so the count is what the saved filter really takes out of view.
func (e *DuckDBEngine) CountExclusionMatchesContext(ctx context.Context, pattern string) (*ExclusionMatches, error) {
	kept, args, _ := appendNonTemporalEventFilters("TRUE", nil, 1, EventsFilter{ExclusionPatterns: []string{pattern}})
	// A row the filter would not keep is hidden, including one whose
	// predicate is NULL, because a WHERE clause drops those rows as well.
	hidden := "NOT COALESCE(" + kept + ", FALSE)"
	query := `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE ` + hidden + `),
		       MAX(score) FILTER (WHERE ` + hidden + `)
		FROM events
	`
	var matches ExclusionMatches
	var maxScore sql.NullFloat64
	if err := e.db.QueryRowContext(ctx, query, args...).Scan(&matches.TotalRows, &matches.HiddenRows, &maxScore); err != nil {
		return nil, err
	}
	if maxScore.Valid {
		matches.MaxHiddenScore = &maxScore.Float64
	}
	return &matches, nil
}
