package engine

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	defaultScoreShadowHarvestPageSize = 100
	defaultScoreShadowHarvestMaxPages = 5
	defaultMaxDerivedSeedQueries      = 8
	maxScoreShadowHydrationProbes     = 250
)

// scoreShadowHarvestCandidate is a deterministic lineage proof produced before
// any per-event LLM call. The model may confirm it, but cannot strengthen or
// replace it when annotations are considered later.
type scoreShadowHarvestCandidate struct {
	Event            mcpclient.Event
	Seed             mcpclient.Event
	Family           string
	RelationType     string
	Relationship     string
	EvidenceEventIDs []string
	Verified         bool
	matchTermIndex   int
	queryIndex       int
	pageIndex        int
	searchRank       int
	assignmentScore  int
	timeDistance     time.Duration
	seedAlternatives []scoreShadowHarvestCandidate
}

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

func (e *Engine) harvestScoreShadowCandidates(
	ctx context.Context,
	seeds []mcpclient.Event,
) ([]scoreShadowHarvestCandidate, int, error) {
	policy := e.scoreShadowPolicy()
	if policy == nil || policy.CandidateHarvest == nil || len(seeds) == 0 {
		return nil, 0, nil
	}
	harvest := policy.CandidateHarvest
	pageSize := harvest.PageSize
	if pageSize <= 0 {
		pageSize = defaultScoreShadowHarvestPageSize
	}
	pageSize = min(pageSize, maxFollowUpResults)
	maxPages := harvest.MaxPagesPerQuery
	if maxPages <= 0 {
		maxPages = defaultScoreShadowHarvestMaxPages
	}

	// Repeated pivots are intentionally shared across families. Cache their
	// complete bounded page set so deterministic coverage does not multiply MCP
	// traffic. Search hits classify candidates; they never constitute a verified
	// relationship proof by themselves.
	searchCache := make(map[string]scoreShadowSearchPage)
	seedFeatures := make([]scoreShadowEventFeatures, len(seeds))
	for index := range seeds {
		seedFeatures[index] = newScoreShadowEventFeatures(&seeds[index])
	}
	familyPools := make([][]scoreShadowHarvestCandidate, len(harvest.Families))
	var stats discoveryStats
	for familyIndex, family := range harvest.Families {
		before := stats
		queries := scoreShadowFamilyQueries(seeds, family)
		pool := make(map[string]scoreShadowHarvestCandidate)
		for queryIndex, query := range queries {
			// Search backends may distinguish literal URL-encoded and decoded
			// strings. Cache exactly what is sent rather than merging queries that
			// merely normalize to similar display text.
			cacheKey := strings.TrimSpace(query)
			page, cached := searchCache[cacheKey]
			if !cached {
				var searchErr error
				page, searchErr = e.searchScoreShadowCandidatePages(ctx, query, policy.ChildMaxScore, pageSize, maxPages)
				page.err = searchErr
				searchCache[cacheKey] = page
				stats.calls += page.calls
				if searchErr != nil {
					if ctx.Err() != nil {
						return nil, stats.calls, ctx.Err()
					}
					e.thinkingLog.AddStructured(ThinkingEntry{
						Phase: PhaseError, Kind: "candidate_harvest_query_error",
						Summary:  fmt.Sprintf("Candidate harvest query %q failed", query),
						Details:  searchErr.Error(),
						Metadata: map[string]any{"family": family.ID, "query": query},
					})
				}
			}
			stats.searched(cacheKey, len(page.hits), page.truncated, page.err)

			for _, hit := range page.hits {
				candidate := hit.event
				if candidate.EventID == "" || candidate.Score < 0 || candidate.Score > float64(policy.ChildMaxScore) {
					continue
				}
				matchIndex := scoreShadowFamilyMatchIndex(candidate, family)
				if matchIndex < 0 {
					// List responses omit raw object data. The query is therefore
					// retained as a provisional classifier until GetEvent hydrates it.
					matchIndex = queryIndex % len(family.MatchTerms)
				}
				candidateHit := scoreShadowHarvestCandidate{
					Event: candidate, Family: family.ID, matchTermIndex: matchIndex,
					queryIndex: queryIndex, pageIndex: hit.pageIndex, searchRank: hit.searchRank,
					timeDistance: time.Duration(1<<63 - 1),
				}
				group := scopedEventGroupKey(candidate)
				if existing, exists := pool[group]; !exists || scoreShadowHarvestProbeLess(candidateHit, existing) {
					pool[group] = candidateHit
				}
			}
		}

		// Probe every configured query and page fairly before applying the quota.
		// This keeps later-page raw-only matches reachable without allowing a
		// broad family to issue an unbounded number of GetEvent calls.
		probeLimit := max(family.Quota*16, len(queries)*maxPages*4)
		probeLimit = min(probeLimit, maxScoreShadowHydrationProbes)
		probes := selectScoreShadowFamilyCandidates(pool, family, probeLimit)
		eligible := make(map[string]scoreShadowHarvestCandidate)
		for _, probe := range probes {
			hydrated, calls, hydrateErr := e.hydrateScoreShadowEvent(ctx, probe.Event)
			stats.calls += calls
			stats.hydration(hydrateErr)
			if hydrateErr != nil {
				if ctx.Err() != nil {
					return nil, stats.calls, ctx.Err()
				}
				e.debugLog("Candidate harvest could not hydrate event %s: %v", probe.Event.EventID, hydrateErr)
				continue
			}
			matchIndex := scoreShadowFamilyMatchIndex(hydrated, family)
			if matchIndex < 0 {
				continue
			}
			assignment, ok := bestScoreShadowSeed(hydrated, seeds, seedFeatures, family, matchIndex)
			if !ok {
				continue
			}
			assignment.queryIndex = probe.queryIndex
			assignment.pageIndex = probe.pageIndex
			assignment.searchRank = probe.searchRank
			group := scopedEventGroupKey(hydrated)
			if existing, exists := eligible[group]; !exists || scoreShadowHarvestLess(assignment, existing) {
				eligible[group] = assignment
			}
		}

		ordered := selectScoreShadowFamilyCandidates(eligible, family, max(family.Quota*4, family.Quota))
		familyPools[familyIndex] = ordered
		e.thinkingLog.AddStructured(ThinkingEntry{
			Phase:   PhasePlanning,
			Kind:    "candidate_harvest",
			Summary: fmt.Sprintf("Prepared %d eligible %s candidates for quota %d", len(ordered), family.ID, family.Quota),
			Details: "Candidates were paginated, de-duplicated by source object, assigned to a concrete high-score seed, and admitted with an independent family quota before LLM review.",
			Metadata: map[string]any{
				"family":              family.ID,
				"quota":               family.Quota,
				"search_candidates":   len(pool),
				"eligible_candidates": len(ordered),
				"verified_candidates": countVerifiedScoreShadowCandidates(ordered),
				"search_failures":     stats.searchFailures - before.searchFailures,
				"hydration_failures":  stats.hydrationFailures - before.hydrationFailures,
				"truncated_queries":   stats.truncatedQueries - before.truncatedQueries,
			},
		})
	}
	e.logSearchPageCap("score-shadow candidate harvest", stats.cappedQueries, pageSize, maxPages, "")

	// Interleave families and de-duplicate event IDs globally. Skipped global
	// duplicates automatically refill from the affected family's ordered pool.
	selected := make([]scoreShadowHarvestCandidate, 0)
	positions := make([]int, len(familyPools))
	selectedByFamily := make([]int, len(familyPools))
	seenGroups := make(map[string]struct{})
	assignedBySeed := make(map[string]int)
	seedCap := policy.MaxChildrenPerSeed
	if seedCap <= 0 {
		seedCap = defaultScoreShadowChildren
	}
	for {
		progress := false
		for familyIndex, pool := range familyPools {
			quota := harvest.Families[familyIndex].Quota
			if selectedByFamily[familyIndex] >= quota {
				continue
			}
			for positions[familyIndex] < len(pool) {
				candidate := pool[positions[familyIndex]]
				positions[familyIndex]++
				group := scopedEventGroupKey(candidate.Event)
				if _, duplicate := seenGroups[group]; duplicate {
					continue
				}
				candidate, available := selectAvailableScoreShadowSeed(candidate, assignedBySeed, seedCap)
				if !available {
					continue
				}
				seenGroups[group] = struct{}{}
				assignedBySeed[candidate.Seed.EventID]++
				selected = append(selected, candidate)
				selectedByFamily[familyIndex]++
				progress = true
				break
			}
		}
		if !progress {
			break
		}
	}
	return selected, stats.calls, stats.err("score-shadow candidate harvest", len(selected))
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

func (e *Engine) hydrateScoreShadowEvents(ctx context.Context, events []mcpclient.Event) ([]mcpclient.Event, int) {
	hydrated := make([]mcpclient.Event, 0, len(events))
	calls := 0
	for _, event := range events {
		detailed, eventCalls, err := e.hydrateScoreShadowEvent(ctx, event)
		calls += eventCalls
		if err != nil {
			e.thinkingLog.AddStructured(ThinkingEntry{
				Phase: PhaseError, Kind: "candidate_hydration_error",
				Summary: fmt.Sprintf("Could not hydrate seed %s", event.EventID), Details: err.Error(),
			})
			hydrated = append(hydrated, event)
			continue
		}
		hydrated = append(hydrated, detailed)
	}
	return hydrated, calls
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

func selectScoreShadowFamilyCandidates(
	pool map[string]scoreShadowHarvestCandidate,
	family scenario.ScoreShadowCandidateFamily,
	limit int,
) []scoreShadowHarvestCandidate {
	if len(pool) == 0 || limit <= 0 {
		return nil
	}
	// Query × page × match-term × object-type buckets keep a noisy first page,
	// term, or evidence type from consuming the complete hydration budget.
	// Bucket names are sorted for deterministic runs.
	bucketMap := make(map[string][]scoreShadowHarvestCandidate)
	for _, candidate := range pool {
		key := fmt.Sprintf("%03d:%03d:%03d:%s",
			max(candidate.queryIndex, 0), max(candidate.pageIndex, 0), max(candidate.matchTermIndex, 0),
			strings.ToLower(candidate.Event.ObjectType))
		bucketMap[key] = append(bucketMap[key], candidate)
	}
	bucketNames := make([]string, 0, len(bucketMap))
	for name := range bucketMap {
		bucketNames = append(bucketNames, name)
	}
	sort.Strings(bucketNames)
	for _, name := range bucketNames {
		bucket := bucketMap[name]
		sort.SliceStable(bucket, func(left, right int) bool {
			return scoreShadowHarvestLess(bucket[left], bucket[right])
		})
		bucketMap[name] = bucket
	}

	// Round-robin across match terms prevents one noisy command or artifact
	// spelling from consuming a family's complete budget.
	selected := make([]scoreShadowHarvestCandidate, 0, limit)
	positions := make(map[string]int, len(bucketNames))
	seenEvents := make(map[string]struct{})
	for len(selected) < limit {
		progress := false
		for _, name := range bucketNames {
			bucket := bucketMap[name]
			for positions[name] < len(bucket) {
				candidate := bucket[positions[name]]
				positions[name]++
				if _, duplicate := seenEvents[candidate.Event.EventID]; duplicate {
					continue
				}
				seenEvents[candidate.Event.EventID] = struct{}{}
				selected = append(selected, candidate)
				progress = true
				break
			}
			if len(selected) >= limit {
				break
			}
		}
		if !progress {
			break
		}
	}
	return selected
}

func scoreShadowHarvestProbeLess(left, right scoreShadowHarvestCandidate) bool {
	if left.pageIndex != right.pageIndex {
		return left.pageIndex < right.pageIndex
	}
	if left.searchRank != right.searchRank {
		return left.searchRank < right.searchRank
	}
	if left.Event.Score != right.Event.Score {
		return left.Event.Score < right.Event.Score
	}
	if left.queryIndex != right.queryIndex {
		return left.queryIndex < right.queryIndex
	}
	return left.Event.EventID < right.Event.EventID
}

func countVerifiedScoreShadowCandidates(candidates []scoreShadowHarvestCandidate) int {
	count := 0
	for _, candidate := range candidates {
		if candidate.Verified {
			count++
		}
	}
	return count
}

func scoreShadowFamilyQueries(seeds []mcpclient.Event, family scenario.ScoreShadowCandidateFamily) []string {
	queries := make([]string, 0, len(family.Queries)+defaultMaxDerivedSeedQueries)
	seen := make(map[string]struct{})
	appendQuery := func(query string) bool {
		query = strings.TrimSpace(query)
		if query == "" {
			return false
		}
		key := strings.ToLower(query)
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = struct{}{}
		queries = append(queries, query)
		return true
	}
	for _, query := range family.Queries {
		appendQuery(query)
	}
	if !family.DeriveSeedQueries {
		return queries
	}
	limit := family.MaxDerivedSeedQueries
	if limit <= 0 {
		limit = defaultMaxDerivedSeedQueries
	}
	derived := 0
	for _, seed := range seeds {
		if !scoreShadowSeedMatchesFamily(seed, family) {
			continue
		}
		for _, query := range scoreShadowDerivedSeedQueries(seed) {
			if appendQuery(query) {
				derived++
			}
			if derived >= limit {
				return queries
			}
		}
	}
	return queries
}

func scoreShadowSeedMatchesFamily(seed mcpclient.Event, family scenario.ScoreShadowCandidateFamily) bool {
	text := scoreShadowEventSearchText(seed)
	for _, term := range family.SeedTerms {
		if term = normalizeForensicSearchText(term); term != "" && strings.Contains(text, term) {
			return true
		}
	}
	return false
}

func scoreShadowDerivedSeedQueries(seed mcpclient.Event) []string {
	values := []string{seed.ObjectID, seed.Entity}
	paths := forensicPaths(&seed)
	sort.Strings(paths)
	values = append(values, paths...)
	references := eventReferenceSet(&seed)
	referenceValues := make([]string, 0, len(references))
	for reference := range references {
		referenceValues = append(referenceValues, reference)
	}
	sort.Strings(referenceValues)
	values = append(values, referenceValues...)

	result := make([]string, 0, len(values)*2)
	seen := make(map[string]struct{})
	appendPivot := func(value string) {
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if !scoreShadowDerivedPivotSafe(value) {
			return
		}
		key := strings.ToLower(value)
		if _, duplicate := seen[key]; duplicate {
			return
		}
		seen[key] = struct{}{}
		result = append(result, value)
	}
	for _, value := range values {
		appendPivot(value)
		appendPivot(scoreShadowArtifactLeaf(value))
	}
	return result
}

func scoreShadowDerivedPivotSafe(value string) bool {
	normalized := normalizeForensicSearchText(value)
	if len(normalized) < 5 || len(normalized) > 240 {
		return false
	}
	leaf := scoreShadowArtifactLeaf(normalized)
	if scoreShadowCommonArtifactLeaf(leaf) {
		return false
	}
	if strings.Contains(normalized, "/") {
		pathStart := strings.Index(normalized, "/")
		return pathStart >= 0 && isSpecificArtifactPath(normalized[pathStart:])
	}
	for _, suffix := range []string{".exe", ".dll", ".sys", ".ps1", ".bat", ".cmd", ".php", ".jsp", ".aspx", ".conf", ".trace"} {
		if strings.HasSuffix(leaf, suffix) && len(leaf) >= len(suffix)+2 {
			return true
		}
	}
	return scoreShadowLikelyRareIdentifier(normalized)
}

func scoreShadowArtifactLeaf(value string) string {
	value = strings.Trim(strings.TrimSpace(strings.ReplaceAll(value, "\\", "/")), `/"'`)
	if index := strings.LastIndex(value, "/"); index >= 0 {
		value = value[index+1:]
	}
	return strings.TrimSpace(value)
}

func scoreShadowCommonArtifactLeaf(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "cmd.exe", "powershell.exe", "pwsh.exe", "conhost.exe", "svchost.exe", "rundll32.exe",
		"reg.exe", "net.exe", "whoami.exe", "ipconfig.exe", "explorer.exe", "services.exe",
		"lsass.exe", "winlogon.exe", "taskhostw.exe", "wmiprvse.exe", "security.evtx",
		"system.evtx", "application.evtx", "sysmon.evtx", "access.log":
		return true
	default:
		return false
	}
}

func scoreShadowLikelyRareIdentifier(value string) bool {
	compact := strings.NewReplacer("-", "", "{", "", "}", "").Replace(strings.ToLower(strings.TrimSpace(value)))
	if len(compact) < 16 || len(compact) > 64 {
		return false
	}
	for _, character := range compact {
		if !strings.ContainsRune("0123456789abcdef", character) {
			return false
		}
	}
	return true
}

func scoreShadowFamilyMatchIndex(event mcpclient.Event, family scenario.ScoreShadowCandidateFamily) int {
	text := scoreShadowEventSearchText(event)
	for index, term := range family.MatchTerms {
		if normalized := normalizeForensicSearchText(term); normalized != "" && strings.Contains(text, normalized) {
			return index
		}
	}
	return -1
}

// scoreShadowEventFeatures holds what a seed assignment derives from one
// event. A harvest compares every probed candidate with every seed, so it
// derives them once per event instead of once per pair.
type scoreShadowEventFeatures struct {
	searchText string
	proof      scoreShadowProofFeatures
}

func newScoreShadowEventFeatures(event *mcpclient.Event) scoreShadowEventFeatures {
	return scoreShadowEventFeatures{searchText: scoreShadowEventSearchText(*event), proof: newScoreShadowProofFeatures(event)}
}

// bestScoreShadowSeed takes seedFeatures[i] as the features of seeds[i].
func bestScoreShadowSeed(
	candidate mcpclient.Event,
	seeds []mcpclient.Event,
	seedFeatures []scoreShadowEventFeatures,
	family scenario.ScoreShadowCandidateFamily,
	matchTermIndex int,
) (scoreShadowHarvestCandidate, bool) {
	candidateFeatures := newScoreShadowEventFeatures(&candidate)
	assignments := make([]scoreShadowHarvestCandidate, 0, len(seeds))
	for index, seed := range seeds {
		assignment, ok := scoreShadowSeedAssignment(candidate, seed, candidateFeatures, seedFeatures[index], family, matchTermIndex)
		if !ok {
			continue
		}
		assignments = append(assignments, assignment)
	}
	if len(assignments) == 0 {
		return scoreShadowHarvestCandidate{}, false
	}
	sort.SliceStable(assignments, func(left, right int) bool {
		return scoreShadowHarvestLess(assignments[left], assignments[right])
	})
	best := assignments[0]
	best.seedAlternatives = assignments
	return best, true
}

func selectAvailableScoreShadowSeed(
	candidate scoreShadowHarvestCandidate,
	assignedBySeed map[string]int,
	seedCap int,
) (scoreShadowHarvestCandidate, bool) {
	choices := candidate.seedAlternatives
	if len(choices) == 0 {
		choices = []scoreShadowHarvestCandidate{candidate}
	}
	for _, choice := range choices {
		if choice.Seed.EventID == "" || assignedBySeed[choice.Seed.EventID] >= seedCap {
			continue
		}
		choice.queryIndex = candidate.queryIndex
		choice.pageIndex = candidate.pageIndex
		choice.searchRank = candidate.searchRank
		choice.seedAlternatives = candidate.seedAlternatives
		return choice, true
	}
	return scoreShadowHarvestCandidate{}, false
}

func scoreShadowSeedAssignment(
	candidate, seed mcpclient.Event,
	candidateFeatures, seedFeatures scoreShadowEventFeatures,
	family scenario.ScoreShadowCandidateFamily,
	matchTermIndex int,
) (scoreShadowHarvestCandidate, bool) {
	if candidate.EventID == "" || seed.EventID == "" || candidate.EventID == seed.EventID {
		return scoreShadowHarvestCandidate{}, false
	}
	proof := buildScoreShadowLineageProofWithFeatures(&seed, &seed, &candidate, family, seedFeatures.proof, candidateFeatures.proof)
	score := proof.Strength
	if proof.Verified {
		score += 10000
	}
	for _, term := range family.SeedTerms {
		if normalized := normalizeForensicSearchText(term); normalized != "" {
			if strings.Contains(seedFeatures.searchText, normalized) {
				score += 80
			}
			if strings.Contains(candidateFeatures.searchText, normalized) {
				score += 20
			}
		}
	}
	if candidate.Hostname != "" && strings.EqualFold(candidate.Hostname, seed.Hostname) {
		score += 20
	}
	distance := contextTimeDistance(&seed, &candidate)
	switch {
	case distance <= 2*time.Minute:
		score += 100
	case distance <= 10*time.Minute:
		score += 75
	case distance <= time.Hour:
		score += 40
	case distance <= 24*time.Hour:
		score += 10
	}

	return scoreShadowHarvestCandidate{
		Event:            candidate,
		Seed:             seed,
		Family:           family.ID,
		RelationType:     proof.RelationType,
		Relationship:     proof.Relationship,
		EvidenceEventIDs: proof.EvidenceEventIDs,
		Verified:         proof.Verified,
		matchTermIndex:   matchTermIndex,
		assignmentScore:  score,
		timeDistance:     distance,
	}, true
}

func scoreShadowHarvestLess(left, right scoreShadowHarvestCandidate) bool {
	if left.Verified != right.Verified {
		return left.Verified
	}
	if left.assignmentScore != right.assignmentScore {
		return left.assignmentScore > right.assignmentScore
	}
	if left.Event.Score != right.Event.Score {
		return left.Event.Score < right.Event.Score
	}
	if left.timeDistance != right.timeDistance {
		return left.timeDistance < right.timeDistance
	}
	if left.Seed.Score != right.Seed.Score {
		return left.Seed.Score > right.Seed.Score
	}
	if left.Seed.EventID != right.Seed.EventID {
		return left.Seed.EventID < right.Seed.EventID
	}
	return left.Event.EventID < right.Event.EventID
}

func scoreShadowEventSearchText(event mcpclient.Event) string {
	return normalizeForensicSearchText(strings.Join([]string{
		event.ObjectType,
		event.ObjectID,
		event.Title,
		event.Entity,
		event.RawObject,
		event.RawRecord,
		event.RawReasons,
		event.RawReferences,
	}, "\n"))
}

func normalizeForensicSearchText(value string) string {
	value = strings.TrimSpace(value)
	for range 2 {
		decoded, err := url.QueryUnescape(value)
		if err != nil || decoded == value {
			break
		}
		value = decoded
	}
	value = strings.ToLower(strings.ReplaceAll(value, "\\", "/"))
	return strings.Join(strings.Fields(value), " ")
}
