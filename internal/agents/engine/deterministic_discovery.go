package engine

import (
	"context"
	"fmt"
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

	pageSize, maxPages := discoveryPaging(policy.PageSize, policy.MaxPagesPerQuery)

	e.thinkingLog.AddWithContext(
		PhaseQuerying,
		"Running deterministic scenario discovery",
		fmt.Sprintf("Searching %d independently budgeted evidence families", len(policy.Families)),
		"",
		todo.ID,
	)

	// Identical configured queries share one bounded page walk. The walk key
	// retains the exact literal and object-type filter sent to the MCP server;
	// it never normalizes different forensic strings into one query. A retry
	// searches again only the queries whose walk failed.
	forgetFailedWalks(e.discoveryReads.discoveryWalks)
	familyQueryPools := make([][][]deterministicDiscoveryCandidate, len(policy.Families))
	var stats discoveryStats
	classified := 0

	for familyIndex, family := range policy.Families {
		pools, err := e.collectDeterministicDiscoveryPools(ctx, family, pageSize, maxPages, &stats)
		if err != nil {
			e.incrementMCPCalls(stats.calls)
			return err
		}
		for _, pool := range pools {
			classified += len(pool)
		}
		familyQueryPools[familyIndex] = pools
	}
	e.incrementMCPCalls(stats.calls)
	e.logSearchPageCap("deterministic discovery", stats.cappedQueries, pageSize, maxPages, todo.ID)
	if err := stats.noSurvivorsErr("deterministic discovery"); err != nil {
		return err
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
			"search_hits":           stats.hits,
			"classified_candidates": classified,
			"selected_candidates":   len(selected),
			"mcp_calls":             stats.calls,
			"search_failures":       stats.searchFailures,
			"hydration_failures":    stats.hydrationFailures,
			"truncated_queries":     stats.truncatedQueries,
		},
	})
	return stats.err("deterministic discovery", queued)
}

// collectDeterministicDiscoveryPools walks each of a family's configured
// queries, reusing the walk of an identical query this run already sent, and
// returns per query the hits that match the family, in discovery order. A
// failed search is counted and leaves its pool empty; only a cancelled run
// ends it early.
func (e *Engine) collectDeterministicDiscoveryPools(
	ctx context.Context,
	family scenario.DeterministicDiscoveryFamily,
	pageSize, maxPages int,
	stats *discoveryStats,
) ([][]deterministicDiscoveryCandidate, error) {
	if len(family.EventIDs) > 0 {
		// The family names its events: they are read by ID. A search for
		// what they have in common also returns every other event that
		// names it, and may not return the named ones among them.
		hits := make([]searchHit, 0, len(family.EventIDs))
		for rank, eventID := range family.EventIDs {
			if eventID = strings.TrimSpace(eventID); eventID != "" {
				hits = append(hits, searchHit{event: mcpclient.Event{EventID: eventID}, rank: rank})
			}
		}
		var query scenario.DeterministicDiscoveryQuery
		if len(family.Queries) > 0 {
			query = family.Queries[0]
		}
		candidates, err := e.classifyDeterministicDiscoveryHits(ctx, hits, family, query, stats)
		if err != nil {
			return nil, err
		}
		return [][]deterministicDiscoveryCandidate{candidates}, nil
	}
	walks := e.discoveryReads.discoveryWalks
	pools := make([][]deterministicDiscoveryCandidate, len(family.Queries))
	for queryIndex, query := range family.Queries {
		key := deterministicDiscoverySearchKey{
			text:       strings.TrimSpace(query.Text),
			objectType: strings.TrimSpace(query.ObjectType),
		}
		walk, cached := walks[key]
		if !cached {
			walk = e.searchDeterministicDiscoveryPages(ctx, query, pageSize, maxPages)
			walks[key] = walk
			stats.calls += walk.calls
		}
		stats.searched(key.text, len(walk.hits), walk.truncated, walk.err)
		if walk.err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			e.debugLog("Deterministic discovery family %q query %q failed: %v", family.ID, query.Text, walk.err)
			continue
		}
		candidates, err := e.classifyDeterministicDiscoveryHits(ctx, walk.hits, family, query, stats)
		if err != nil {
			return nil, err
		}
		pools[queryIndex] = candidates
	}
	for _, pool := range pools {
		sort.SliceStable(pool, func(left, right int) bool {
			return deterministicDiscoveryEventLess(pool[left].event, pool[right].event)
		})
	}
	return pools, nil
}

// classifyDeterministicDiscoveryHits hydrates one query's hits, reusing the
// details this run already read, and returns those that match family. Only a
// cancelled run ends it early.
func (e *Engine) classifyDeterministicDiscoveryHits(
	ctx context.Context,
	hits []searchHit,
	family scenario.DeterministicDiscoveryFamily,
	query scenario.DeterministicDiscoveryQuery,
	stats *discoveryStats,
) ([]deterministicDiscoveryCandidate, error) {
	events := make([]mcpclient.Event, len(hits))
	for index, hit := range hits {
		events[index] = hit.event
	}
	hydrated, calls := e.hydrateAll(ctx, events)
	stats.calls += calls
	var candidates []deterministicDiscoveryCandidate
	for index, result := range hydrated {
		stats.hydration(result.err)
		if result.err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			e.debugLog("Deterministic discovery could not hydrate event %s: %v", strings.TrimSpace(events[index].EventID), result.err)
			continue
		}
		if matchesDeterministicDiscoveryFamily(result.event, family) {
			candidates = append(candidates, deterministicDiscoveryCandidate{event: result.event, family: family, query: query})
		}
	}
	return candidates, nil
}

// discoveryRootsOnly reports a run that assesses the candidates its discovery
// selected and nothing found from them: a run that starts from an event.
func (e *Engine) discoveryRootsOnly() bool {
	policy := e.deterministicDiscoveryPolicy()
	return policy != nil && policy.RootsOnly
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
	quotas := make([]int, len(families))
	positions := make([][]int, len(families))
	nextQuery := make([]int, len(families))
	representedHosts := make([]map[string]struct{}, len(families))
	for familyIndex, family := range families {
		representedHosts[familyIndex] = make(map[string]struct{})
		if familyIndex < len(pools) {
			quotas[familyIndex] = family.Quota
			positions[familyIndex] = make([]int, len(pools[familyIndex]))
		}
	}
	seenEvents := make(map[string]struct{})
	return interleaveFamilies(quotas, func(familyIndex int) (deterministicDiscoveryCandidate, bool) {
		candidate, ok := nextDeterministicDiscoveryCandidate(
			pools[familyIndex],
			positions[familyIndex],
			&nextQuery[familyIndex],
			seenEvents,
			representedHosts[familyIndex],
		)
		if ok {
			seenEvents[scopedEvidenceKey(candidate.event)] = struct{}{}
			representedHosts[familyIndex][deterministicDiscoveryHostKey(candidate.event)] = struct{}{}
		}
		return candidate, ok
	})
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
