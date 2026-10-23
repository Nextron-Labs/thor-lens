package engine

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	deterministicDiscoveryPriorityBase = -20000
)

// deterministicDiscoveryCandidate is an engine-owned discovery result. The
// scenario family and exact literal query are retained so the annotation gate
// can later prove why this event was admitted; model output never supplies or
// changes these fields.
type deterministicDiscoveryCandidate struct {
	event  mcpclient.Event
	family scenario.DeterministicDiscoveryFamily
	query  scenario.DeterministicDiscoveryQuery
}

type deterministicDiscoverySearchKey struct {
	text       string
	objectType string
}

// executeDeterministicDiscovery performs the trusted, bounded discovery phase
// before any event is sent to the LLM. It deliberately uses search_events'
// literal query contract and includes untimed evidence.
func (e *Engine) executeDeterministicDiscovery(ctx context.Context, todo *TodoItem) error {
	policy := e.deterministicDiscoveryPolicy()
	if policy == nil {
		return fmt.Errorf("deterministic discovery todo has no scenario policy")
	}

	pageSize := policy.PageSize
	if pageSize <= 0 {
		pageSize = defaultDeterministicDiscoveryPageSize
	}
	maxPages := policy.MaxPagesPerQuery
	if maxPages <= 0 {
		maxPages = defaultDeterministicDiscoveryMaxPages
	}

	e.thinkingLog.AddWithContext(
		PhaseQuerying,
		"Running deterministic scenario discovery",
		fmt.Sprintf("Searching %d independently budgeted evidence families", len(policy.Families)),
		"",
		todo.ID,
	)

	// Identical configured queries share one bounded page walk. The cache key
	// retains the exact literal and object-type filter sent to the MCP server;
	// it never normalizes different forensic strings into one query.
	searchCache := make(map[deterministicDiscoverySearchKey]searchWalk)
	hydrated := make(map[string]mcpclient.Event)
	familyQueryPools := make([][][]deterministicDiscoveryCandidate, len(policy.Families))
	totalCalls := 0
	totalSearchHits := 0
	totalClassified := 0
	searchFailures := 0
	successfulSearches := 0
	hydrationFailures := 0
	truncatedQueries := 0
	var cappedQueries []string
	var lastSearchError error
	var lastHydrationError error

	for familyIndex, family := range policy.Families {
		familyQueryPools[familyIndex] = make([][]deterministicDiscoveryCandidate, len(family.Queries))
		for queryIndex, query := range family.Queries {
			key := deterministicDiscoverySearchKey{
				text:       strings.TrimSpace(query.Text),
				objectType: strings.TrimSpace(query.ObjectType),
			}
			result, cached := searchCache[key]
			if !cached {
				result = e.searchDeterministicDiscoveryPages(ctx, query, pageSize, maxPages)
				searchCache[key] = result
				totalCalls += result.calls
			}
			if result.err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					e.incrementMCPCalls(totalCalls)
					return ctxErr
				}
				searchFailures++
				lastSearchError = result.err
				e.debugLog("Deterministic discovery family %q query %q failed: %v", family.ID, query.Text, result.err)
				continue
			}
			successfulSearches++
			totalSearchHits += len(result.hits)
			if result.truncated {
				truncatedQueries++
				if !slices.Contains(cappedQueries, key.text) {
					cappedQueries = append(cappedQueries, key.text)
				}
			}

			seenInQuery := make(map[string]struct{}, len(result.hits))
			for _, hit := range result.hits {
				event := hit.event
				eventID := strings.TrimSpace(event.EventID)
				if eventID == "" {
					continue
				}
				eventKey := strings.ToLower(eventID)
				if _, duplicate := seenInQuery[eventKey]; duplicate {
					continue
				}
				seenInQuery[eventKey] = struct{}{}

				detailed, exists := hydrated[eventKey]
				if !exists {
					var hydrateCalls int
					var err error
					detailed, hydrateCalls, err = e.hydrateIfCompact(ctx, event)
					totalCalls += hydrateCalls
					if err != nil {
						if ctxErr := ctx.Err(); ctxErr != nil {
							e.incrementMCPCalls(totalCalls)
							return ctxErr
						}
						hydrationFailures++
						lastHydrationError = err
						e.debugLog("Deterministic discovery could not hydrate event %s: %v", eventID, err)
						continue
					}
					hydrated[eventKey] = detailed
				}
				if !matchesDeterministicDiscoveryFamily(detailed, family) {
					continue
				}
				totalClassified++
				familyQueryPools[familyIndex][queryIndex] = append(
					familyQueryPools[familyIndex][queryIndex],
					deterministicDiscoveryCandidate{event: detailed, family: family, query: query},
				)
			}
			for queryPoolIndex := range familyQueryPools[familyIndex] {
				sort.SliceStable(familyQueryPools[familyIndex][queryPoolIndex], func(left, right int) bool {
					leftEvent := familyQueryPools[familyIndex][queryPoolIndex][left].event
					rightEvent := familyQueryPools[familyIndex][queryPoolIndex][right].event
					return deterministicDiscoveryEventLess(leftEvent, rightEvent)
				})
			}
		}
	}
	e.incrementMCPCalls(totalCalls)
	e.logSearchPageCap("deterministic discovery", cappedQueries, pageSize, maxPages, todo.ID)
	if successfulSearches == 0 && searchFailures > 0 {
		return fmt.Errorf("all deterministic discovery searches failed; last error: %w", lastSearchError)
	}
	if totalSearchHits > 0 && len(hydrated) == 0 {
		if lastHydrationError != nil {
			return fmt.Errorf("deterministic discovery could not hydrate any of %d search hits: %w", totalSearchHits, lastHydrationError)
		}
		return fmt.Errorf("deterministic discovery returned %d search hits without usable event IDs", totalSearchHits)
	}

	// Select one candidate per family per round, and one query per family per
	// turn. A noisy family or first query therefore cannot exhaust the run
	// before another configured persistence family is represented. Equivalent
	// rows collapse only inside one host/scan; cross-host occurrences remain
	// separate evidence for population analysis.
	selected := interleaveDeterministicDiscoveryCandidates(policy.Families, familyQueryPools)
	queued := 0
	for index, candidate := range selected {
		e.cacheEvent(candidate.event)
		if e.queueDeterministicDiscoveryRoot(
			candidate.event,
			candidate.family,
			candidate.query,
			deterministicDiscoveryPriorityBase+index,
		) {
			queued++
		}
	}

	e.thinkingLog.AddStructured(ThinkingEntry{
		Phase:       PhasePlanning,
		Kind:        "deterministic_discovery",
		Summary:     fmt.Sprintf("Queued %d deterministic discovery candidates", queued),
		Details:     "Configured literal searches were paginated, hydrated, classified, de-duplicated per artifact and source scan, and admitted with independent family quotas before LLM review.",
		TodoID:      todo.ID,
		ResultCount: &queued,
		Metadata: map[string]any{
			"families":              len(policy.Families),
			"search_hits":           totalSearchHits,
			"classified_candidates": totalClassified,
			"selected_candidates":   len(selected),
			"mcp_calls":             totalCalls,
			"search_failures":       searchFailures,
			"hydration_failures":    hydrationFailures,
			"truncated_queries":     truncatedQueries,
		},
	})
	if searchFailures > 0 || hydrationFailures > 0 {
		return fmt.Errorf(
			"deterministic discovery incomplete: %d search failure(s), %d hydration failure(s); %d surviving candidate(s) were queued",
			searchFailures,
			hydrationFailures,
			queued,
		)
	}
	return nil
}

func (e *Engine) deterministicDiscoveryPolicy() *scenario.DeterministicDiscoveryConfig {
	if e == nil || e.scenario == nil {
		return nil
	}
	return e.scenario.DeterministicDiscovery
}

// searchDeterministicDiscoveryPages walks one configured literal query in
// discovery order. Discovery admits candidates from the walk itself, so it
// needs pinned, versioned pages.
func (e *Engine) searchDeterministicDiscoveryPages(
	ctx context.Context,
	query scenario.DeterministicDiscoveryQuery,
	pageSize, maxPages int,
) searchWalk {
	if _, ok := e.mcpClient.(versionedSearchClient); !ok {
		return searchWalk{err: fmt.Errorf("deterministic discovery requires versioned search pagination")}
	}
	return e.walkSearchPages(ctx, mcpclient.SearchParams{
		Query:          strings.TrimSpace(query.Text),
		IncludeUntimed: true,
		ObjectType:     strings.TrimSpace(query.ObjectType),
		SortBy:         "discovery",
		SortDescending: true,
	}, pageSize, maxPages)
}

func (e *Engine) incrementMCPCalls(count int) {
	for range max(count, 0) {
		e.state.IncrementStat("mcp_calls")
	}
}

// interleaveDeterministicDiscoveryCandidates applies independent family
// quotas while retaining query diversity within each family. Equivalent rows
// are de-duplicated only within a host/scan scope.
func interleaveDeterministicDiscoveryCandidates(
	families []scenario.DeterministicDiscoveryFamily,
	pools [][][]deterministicDiscoveryCandidate,
) []deterministicDiscoveryCandidate {
	selected := make([]deterministicDiscoveryCandidate, 0)
	selectedByFamily := make([]int, len(families))
	positions := make([][]int, len(families))
	nextQuery := make([]int, len(families))
	representedHosts := make([]map[string]struct{}, len(families))
	for familyIndex := range families {
		representedHosts[familyIndex] = make(map[string]struct{})
		if familyIndex < len(pools) {
			positions[familyIndex] = make([]int, len(pools[familyIndex]))
		}
	}
	seenEvents := make(map[string]struct{})

	for {
		progress := false
		for familyIndex, family := range families {
			if selectedByFamily[familyIndex] >= family.Quota || familyIndex >= len(pools) {
				continue
			}
			candidate, ok := nextDeterministicDiscoveryCandidate(
				pools[familyIndex],
				positions[familyIndex],
				&nextQuery[familyIndex],
				seenEvents,
				representedHosts[familyIndex],
			)
			if !ok {
				continue
			}
			seenEvents[scopedEvidenceKey(candidate.event)] = struct{}{}
			representedHosts[familyIndex][deterministicDiscoveryHostKey(candidate.event)] = struct{}{}
			selected = append(selected, candidate)
			selectedByFamily[familyIndex]++
			progress = true
		}
		if !progress {
			break
		}
	}
	return selected
}

func nextDeterministicDiscoveryCandidate(
	pools [][]deterministicDiscoveryCandidate,
	positions []int,
	nextQuery *int,
	seenEvents map[string]struct{},
	representedHosts map[string]struct{},
) (deterministicDiscoveryCandidate, bool) {
	if candidate, ok := nextDeterministicDiscoveryCandidatePass(
		pools, positions, nextQuery, seenEvents, representedHosts, true,
	); ok {
		return candidate, true
	}
	return nextDeterministicDiscoveryCandidatePass(
		pools, positions, nextQuery, seenEvents, representedHosts, false,
	)
}

// nextDeterministicDiscoveryCandidatePass preserves query round-robin order
// while preferring a host that has not yet received a slot in this family.
// Candidates from already represented hosts are retained for the fallback
// pass; duplicate evidence can be discarded permanently.
func nextDeterministicDiscoveryCandidatePass(
	pools [][]deterministicDiscoveryCandidate,
	positions []int,
	nextQuery *int,
	seenEvents map[string]struct{},
	representedHosts map[string]struct{},
	preferNewHost bool,
) (deterministicDiscoveryCandidate, bool) {
	remaining := 0
	for queryIndex := range pools {
		remaining += len(pools[queryIndex]) - positions[queryIndex]
	}
	queriesChecked := 0
	for remaining > 0 && len(pools) > 0 && queriesChecked < len(pools) {
		queryIndex := *nextQuery % len(pools)
		*nextQuery = (*nextQuery + 1) % len(pools)
		queriesChecked++
		if positions[queryIndex] >= len(pools[queryIndex]) {
			continue
		}
		candidateIndex := -1
		for index := positions[queryIndex]; index < len(pools[queryIndex]); index++ {
			candidate := pools[queryIndex][index]
			if _, duplicate := seenEvents[scopedEvidenceKey(candidate.event)]; duplicate {
				continue
			}
			_, represented := representedHosts[deterministicDiscoveryHostKey(candidate.event)]
			if preferNewHost && represented {
				continue
			}
			candidateIndex = index
			break
		}
		if candidateIndex < 0 {
			continue
		}
		candidate := pools[queryIndex][candidateIndex]
		copy(
			pools[queryIndex][positions[queryIndex]+1:candidateIndex+1],
			pools[queryIndex][positions[queryIndex]:candidateIndex],
		)
		pools[queryIndex][positions[queryIndex]] = candidate
		positions[queryIndex]++
		eventID := strings.TrimSpace(candidate.event.EventID)
		if eventID == "" {
			continue
		}
		if _, duplicate := seenEvents[scopedEvidenceKey(candidate.event)]; duplicate {
			continue
		}
		return candidate, true
	}
	return deterministicDiscoveryCandidate{}, false
}

func deterministicDiscoveryEventLess(left, right mcpclient.Event) bool {
	if left.Score != right.Score {
		return left.Score > right.Score
	}
	leftTimeRank := deterministicDiscoveryTimeKindRank(left)
	rightTimeRank := deterministicDiscoveryTimeKindRank(right)
	if leftTimeRank != rightTimeRank {
		return leftTimeRank > rightTimeRank
	}
	leftTime, leftTimed := deterministicDiscoveryTimelineTime(left)
	rightTime, rightTimed := deterministicDiscoveryTimelineTime(right)
	if leftTimed != rightTimed {
		return leftTimed
	}
	if leftTimed && !leftTime.Equal(rightTime) {
		return leftTime.After(rightTime)
	}
	if leftHost, rightHost := deterministicDiscoveryHostKey(left), deterministicDiscoveryHostKey(right); leftHost != rightHost {
		return leftHost < rightHost
	}
	return strings.ToLower(left.EventID) < strings.ToLower(right.EventID)
}

func deterministicDiscoveryTimeKindRank(event mcpclient.Event) int {
	if event.Timestamp.IsZero() || strings.EqualFold(strings.TrimSpace(event.TimeKind), "UNTIMED") ||
		strings.EqualFold(strings.TrimSpace(event.TsPrecision), "none") {
		return 0
	}
	kind := strings.ToUpper(strings.TrimSpace(event.TimeKind))
	kind = strings.NewReplacer("-", "_", " ", "_").Replace(kind)
	switch {
	case strings.Contains(kind, "CREATE"), strings.Contains(kind, "BIRTH"),
		strings.Contains(kind, "MODIF"), strings.Contains(kind, "WRITE"),
		strings.Contains(kind, "CHANGE"):
		return 3
	case strings.Contains(kind, "ACCESS"):
		return 1
	default:
		return 2
	}
}

// Observation time is deliberately not a recency signal here: it says when
// THOR checked the artifact, not when the persistence mechanism changed.
func deterministicDiscoveryTimelineTime(event mcpclient.Event) (time.Time, bool) {
	if event.Timestamp.IsZero() || strings.EqualFold(strings.TrimSpace(event.TimeKind), "UNTIMED") ||
		strings.EqualFold(strings.TrimSpace(event.TsPrecision), "none") {
		return time.Time{}, false
	}
	return event.Timestamp, true
}

func deterministicDiscoveryHostKey(event mcpclient.Event) string {
	if hostname := strings.ToLower(strings.TrimSpace(event.Hostname)); hostname != "" {
		return hostname
	}
	return "(unknown host)"
}
