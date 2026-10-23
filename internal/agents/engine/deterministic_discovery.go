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
	defaultDeterministicDiscoveryPageSize = 100
	defaultDeterministicDiscoveryMaxPages = 5
	deterministicDiscoveryPriorityBase    = -20000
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

type deterministicDiscoverySearchResult struct {
	events    []mcpclient.Event
	calls     int
	truncated bool
	err       error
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
	searchCache := make(map[deterministicDiscoverySearchKey]deterministicDiscoverySearchResult)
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
				result, result.err = e.searchDeterministicDiscoveryPages(ctx, query, pageSize, maxPages)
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
			totalSearchHits += len(result.events)
			if result.truncated {
				truncatedQueries++
				if !slices.Contains(cappedQueries, key.text) {
					cappedQueries = append(cappedQueries, key.text)
				}
			}

			seenInQuery := make(map[string]struct{}, len(result.events))
			for _, event := range result.events {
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
					detailed, hydrateCalls, err = e.hydrateDeterministicDiscoveryEvent(ctx, event)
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
			seenEvents[deterministicDiscoveryEvidenceKey(candidate.event)] = struct{}{}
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
			if _, duplicate := seenEvents[deterministicDiscoveryEvidenceKey(candidate.event)]; duplicate {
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
		if _, duplicate := seenEvents[deterministicDiscoveryEvidenceKey(candidate.event)]; duplicate {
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
