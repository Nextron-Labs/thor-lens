package storage

import "fmt"

// appendExclusionFilter appends to query the predicate that drops every row
// that matches one of patterns, the saved exclusion filters. It is the
// predicate the event list, facet count and histogram queries apply, so a
// query that uses it hides exactly the rows the analyst hid in the web UI.
func appendExclusionFilter(query string, args []interface{}, argNum int, patterns []string) (string, []interface{}, int) {
	return appendNonTemporalEventFilters(query, args, argNum, EventsFilter{ExclusionPatterns: patterns})
}

// appendExclusionPatternFilter appends to query the predicate that drops
// every row whose entity, title or raw object contains pattern, ignoring case.
// The raw object also matches pattern as JSON writes it, as in
// appendSearchFilter.
func appendExclusionPatternFilter(query string, args []interface{}, argNum int, pattern string) (string, []interface{}, int) {
	searchPattern := containsLikePattern(pattern)
	if encoded, differs := rawJSONText(pattern); differs {
		query += fmt.Sprintf(" AND NOT (entity ILIKE $%d ESCAPE '~' OR title ILIKE $%d ESCAPE '~' OR %s)", argNum, argNum+1, rawJSONTextMatch("raw_object", argNum+2, argNum+3))
		args = append(args, searchPattern, searchPattern, pattern, encoded)
		return query, args, argNum + 4
	}
	query += fmt.Sprintf(" AND NOT (entity ILIKE $%d ESCAPE '~' OR title ILIKE $%d ESCAPE '~' OR raw_object ILIKE $%d ESCAPE '~')", argNum, argNum+1, argNum+2)
	args = append(args, searchPattern, searchPattern, searchPattern)
	return query, args, argNum + 3
}
