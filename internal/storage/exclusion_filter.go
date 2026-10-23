package storage

// appendExclusionFilter appends to query the predicate that drops every row
// that matches one of patterns, the saved exclusion filters. It is the
// predicate the event list, facet count and histogram queries apply, so a
// query that uses it hides exactly the rows the analyst hid in the web UI.
func appendExclusionFilter(query string, args []interface{}, argNum int, patterns []string) (string, []interface{}, int) {
	return appendNonTemporalEventFilters(query, args, argNum, EventsFilter{ExclusionPatterns: patterns})
}
