package engine

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// discoveryStats counts one pass of score-shadow candidate harvest or
// deterministic discovery. A failed search or detail call is counted and
// reported, never mistaken for a clean zero-hit result.
type discoveryStats struct {
	calls             int
	searches          int
	searchFailures    int
	hits              int
	truncatedQueries  int
	cappedQueries     []string
	hydrated          int
	hydrationFailures int
	lastSearchErr     error
	lastHydrationErr  error
}

// searched records one use of a query's page walk. truncated means the walk
// stopped at max_pages_per_query while more matches remained.
func (s *discoveryStats) searched(query string, hits int, truncated bool, err error) {
	if err != nil {
		s.searchFailures++
		s.lastSearchErr = err
		return
	}
	s.searches++
	s.hits += hits
	if truncated {
		s.truncatedQueries++
		if !slices.Contains(s.cappedQueries, query) {
			s.cappedQueries = append(s.cappedQueries, query)
		}
	}
}

// hydration records one attempt to load a search hit's detail row.
func (s *discoveryStats) hydration(err error) {
	if err != nil {
		s.hydrationFailures++
		s.lastHydrationErr = err
		return
	}
	s.hydrated++
}

// noSurvivorsErr reports a pass whose failures left nothing to classify.
func (s *discoveryStats) noSurvivorsErr(feature string) error {
	if s.searches == 0 && s.searchFailures > 0 {
		return fmt.Errorf("all %s searches failed; last error: %w", feature, s.lastSearchErr)
	}
	if s.hydrated == 0 && s.hydrationFailures > 0 {
		return fmt.Errorf("%s could not hydrate any of %d search hits: %w", feature, s.hydrationFailures, s.lastHydrationErr)
	}
	return nil
}

// err reports any failure of the pass. queued is the number of candidates
// that survived it.
func (s *discoveryStats) err(feature string, queued int) error {
	if err := s.noSurvivorsErr(feature); err != nil {
		return err
	}
	if s.searchFailures > 0 || s.hydrationFailures > 0 {
		return fmt.Errorf(
			"%s incomplete: %d search failure(s), %d hydration failure(s); %d surviving candidate(s) were queued",
			feature,
			s.searchFailures,
			s.hydrationFailures,
			queued,
		)
	}
	return nil
}

// logSearchPageCap names the queries whose matches did not fit in
// max_pages_per_query pages, as the seed query reports its own cap.
func (e *Engine) logSearchPageCap(feature string, queries []string, pageSize, maxPages int, todoID string) {
	if len(queries) == 0 {
		return
	}
	quoted := make([]string, 0, len(queries))
	for _, query := range queries {
		quoted = append(quoted, strconv.Quote(query))
	}
	e.thinkingLog.AddStructured(ThinkingEntry{
		Phase:   PhaseQuerying,
		Kind:    "search_page_cap",
		Summary: fmt.Sprintf("Capped %d %s search(es) at %d pages", len(queries), feature, maxPages),
		Details: fmt.Sprintf("More matching events exist beyond %d pages of %d for %s; raise page_size or max_pages_per_query to reach them.",
			maxPages, pageSize, strings.Join(quoted, ", ")),
		TodoID: todoID,
		Metadata: map[string]any{
			"page_size":           pageSize,
			"max_pages_per_query": maxPages,
			"capped_queries":      append([]string(nil), queries...),
		},
	})
}
