package storage

import (
	"context"
	"database/sql"
)

// CountExclusionSetMatchesContext counts the rows that patterns hide together
// from the event queries, over the whole case: with the saved patterns, the
// rows the saved exclusion filters take out of view. A row that several
// patterns match counts once, and without patterns no row is hidden. Like
// CountExclusionMatchesContext, it builds the predicate with the filter code
// of the event queries.
func (e *DuckDBEngine) CountExclusionSetMatchesContext(ctx context.Context, patterns []string) (*ExclusionMatches, error) {
	kept, args, _ := appendExclusionFilter("TRUE", nil, 1, patterns)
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
