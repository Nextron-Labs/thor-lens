package engine

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	defaultScoreShadowHarvestPageSize     = 100
	defaultScoreShadowHarvestMaxPages     = 5
	defaultDeterministicDiscoveryPageSize = 100
	defaultDeterministicDiscoveryMaxPages = 5
)

type scoreShadowSearchHit struct {
	event      mcpclient.Event
	pageIndex  int
	searchRank int
}

type scoreShadowSearchPage struct {
	hits      []scoreShadowSearchHit
	calls     int
	truncated bool
	err       error
}

type deterministicDiscoverySearchResult struct {
	events    []mcpclient.Event
	calls     int
	truncated bool
	err       error
}

func (e *Engine) searchScoreShadowCandidatePages(
	ctx context.Context,
	query string,
	childMaxScore, pageSize, maxPages int,
) (scoreShadowSearchPage, error) {
	result := scoreShadowSearchPage{hits: make([]scoreShadowSearchHit, 0, pageSize)}
	seen := make(map[string]struct{})
	for pageIndex := 0; pageIndex < maxPages; pageIndex++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		maxScore := childMaxScore
		params := mcpclient.SearchParams{
			Query:          strings.TrimSpace(query),
			MaxScore:       &maxScore,
			IncludeUntimed: true,
			Limit:          pageSize,
			Offset:         pageIndex * pageSize,
		}
		events, err := e.mcpClient.SearchEvents(ctx, params)
		result.calls++
		if err != nil {
			return result, err
		}
		for withinPage, event := range events {
			if event.EventID == "" {
				continue
			}
			if _, duplicate := seen[event.EventID]; duplicate {
				continue
			}
			seen[event.EventID] = struct{}{}
			result.hits = append(result.hits, scoreShadowSearchHit{
				event: event, pageIndex: pageIndex, searchRank: pageIndex*pageSize + withinPage,
			})
			e.cacheEvent(event)
		}
		if len(events) < pageSize {
			return result, nil
		}
	}
	// Every allowed page was full, so more matches may remain.
	result.truncated = true
	return result, nil
}

func (e *Engine) searchDeterministicDiscoveryPages(
	ctx context.Context,
	query scenario.DeterministicDiscoveryQuery,
	pageSize, maxPages int,
) (deterministicDiscoverySearchResult, error) {
	result := deterministicDiscoverySearchResult{events: make([]mcpclient.Event, 0, pageSize)}
	seen := make(map[string]struct{})
	client, ok := e.mcpClient.(versionedSearchClient)
	if !ok {
		return result, fmt.Errorf("deterministic discovery requires versioned search pagination")
	}
	pinnedVersion := uint64(0)
	pinnedExclusionVersion := ""
	offset := 0
	for pageIndex := 0; pageIndex < maxPages; pageIndex++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		params := mcpclient.SearchParams{
			Query:            strings.TrimSpace(query.Text),
			IncludeUntimed:   true,
			ObjectType:       strings.TrimSpace(query.ObjectType),
			SortBy:           "discovery",
			SortDescending:   true,
			Limit:            pageSize,
			Offset:           offset,
			DataVersion:      pinnedVersion,
			ExclusionVersion: pinnedExclusionVersion,
		}
		var events []mcpclient.Event
		hasMore := false
		nextOffset := 0
		page, err := client.SearchEventsPage(ctx, params)
		result.calls++
		if err != nil {
			return result, err
		}
		if page == nil || page.DataVersion == 0 || strings.TrimSpace(page.ExclusionVersion) == "" {
			return result, fmt.Errorf("search_events did not return complete evidence and exclusion versions for stable pagination")
		}
		if pinnedVersion == 0 {
			pinnedVersion = page.DataVersion
		} else if page.DataVersion != pinnedVersion {
			return result, fmt.Errorf("case data changed during deterministic discovery pagination")
		}
		if pinnedExclusionVersion == "" {
			pinnedExclusionVersion = page.ExclusionVersion
		} else if page.ExclusionVersion != pinnedExclusionVersion {
			return result, fmt.Errorf("exclusion filters changed during deterministic discovery pagination")
		}
		events = page.Events
		hasMore = page.HasMore
		nextOffset = page.NextOffset
		for _, event := range events {
			eventID := strings.TrimSpace(event.EventID)
			if eventID == "" {
				continue
			}
			eventKey := strings.ToLower(eventID)
			if _, duplicate := seen[eventKey]; duplicate {
				continue
			}
			seen[eventKey] = struct{}{}
			result.events = append(result.events, event)
			e.cacheEvent(event)
		}
		if !hasMore {
			return result, nil
		}
		if nextOffset <= offset {
			return result, fmt.Errorf("search_events returned a non-advancing pagination offset")
		}
		offset = nextOffset
	}
	// The last allowed page still reported more matches.
	result.truncated = true
	return result, nil
}

func (e *Engine) hydrateScoreShadowEvent(ctx context.Context, event mcpclient.Event) (mcpclient.Event, int, error) {
	if strings.TrimSpace(event.RawObject) != "" {
		e.cacheEvent(event)
		return event, 0, nil
	}
	detailed, err := e.mcpClient.GetEvent(ctx, event.EventID)
	if err != nil {
		return event, 1, err
	}
	if detailed == nil {
		return event, 1, fmt.Errorf("event %s was not found during score-shadow hydration", event.EventID)
	}
	e.cacheEvent(*detailed)
	return *detailed, 1, nil
}

func (e *Engine) hydrateDeterministicDiscoveryEvent(
	ctx context.Context,
	event mcpclient.Event,
) (mcpclient.Event, int, error) {
	// Search list responses may already contain the raw fields used by the
	// classifier. Avoid an unnecessary detail call in that case, while still
	// hydrating compact responses before admitting them.
	if strings.TrimSpace(event.RawObject) != "" ||
		strings.TrimSpace(event.RawReasons) != "" ||
		strings.TrimSpace(event.RawReferences) != "" ||
		strings.TrimSpace(event.RawRecord) != "" {
		e.cacheEvent(event)
		return event, 0, nil
	}
	detailed, err := e.mcpClient.GetEvent(ctx, event.EventID)
	if err != nil {
		return event, 1, err
	}
	if detailed == nil {
		return event, 1, fmt.Errorf("event was not found")
	}
	e.cacheEvent(*detailed)
	return *detailed, 1, nil
}

// Equivalent timestamp rows for one artifact within one source scan should
// not consume a family's quota. When a legacy record has no scan ID, retain
// its source file as the source scope instead, so separate imports from the
// same host cannot silently collapse into one occurrence.
func deterministicDiscoveryEvidenceKey(event mcpclient.Event) string {
	sourceScope := strings.TrimSpace(event.ScanID)
	if sourceScope != "" {
		sourceScope = "scan:" + sourceScope
	} else if sourceFile := event.SourceFile; sourceFile != "" {
		sourceScope = "source:" + sourceFile
	} else {
		sourceScope = "legacy-case"
	}
	return deterministicDiscoveryKeyPart(strings.ToLower(strings.TrimSpace(event.Hostname))) +
		deterministicDiscoveryKeyPart(sourceScope) +
		deterministicDiscoveryKeyPart(deterministicDiscoveryArtifactKey(event))
}

// Discovery de-duplication is deliberately case-sensitive for artifact and
// scan identities. Windows duplicates normally retain the exact generated
// ObjectID, while lower-casing here would silently merge distinct Linux/macOS
// paths and mixed-case THOR scan IDs. Length prefixes avoid delimiter-driven
// collisions without changing the evidence values.
func deterministicDiscoveryArtifactKey(event mcpclient.Event) string {
	if event.ObjectID != "" {
		return "object:" + deterministicDiscoveryKeyPart(event.ObjectID)
	}
	return "fallback:" +
		deterministicDiscoveryKeyPart(event.ObjectType) +
		deterministicDiscoveryKeyPart(event.Title) +
		deterministicDiscoveryKeyPart(event.Entity)
}

func deterministicDiscoveryKeyPart(value string) string {
	return fmt.Sprintf("%d:%s", len(value), value)
}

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
