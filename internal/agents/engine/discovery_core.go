package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// Score-shadow candidate harvest and deterministic discovery run the same
// bounded pipeline before any model call: page search_events for each
// configured literal query, hydrate the compact list rows, classify them,
// de-duplicate equivalent rows and interleave the family pools under their
// quotas. The steps they share live here; classification, ranking and
// queuing stay with each feature.

const (
	defaultDiscoveryPageSize = 100
	defaultDiscoveryMaxPages = 5
)

// discoveryPaging applies the engine defaults to a policy's page_size and
// max_pages_per_query.
func discoveryPaging(pageSize, maxPages int) (int, int) {
	if pageSize <= 0 {
		pageSize = defaultDiscoveryPageSize
	}
	if maxPages <= 0 {
		maxPages = defaultDiscoveryMaxPages
	}
	return pageSize, maxPages
}

// searchHit is one row of a page walk with its zero-based page and its rank
// in the whole walk.
type searchHit struct {
	event mcpclient.Event
	page  int
	rank  int
}

// searchWalk is the bounded result of walking one query's pages. On failure,
// err is set and hits holds the rows read before it. truncated means the last
// allowed page still reported more matches.
type searchWalk struct {
	hits      []searchHit
	calls     int
	truncated bool
	err       error
}

// walkSearchPages walks up to maxPages pages of pageSize rows for params,
// which carries the query and its filters. The first page's data and
// exclusion versions are pinned, so a later page cannot come from another
// case snapshot. Rows without an event ID or already seen on an earlier page
// are skipped, and every kept row is cached.
func (e *Engine) walkSearchPages(ctx context.Context, params mcpclient.SearchParams, pageSize, maxPages int) searchWalk {
	walk := searchWalk{hits: make([]searchHit, 0, pageSize)}
	seen := make(map[string]struct{})
	params.Limit = pageSize
	for page := 0; page < maxPages; page++ {
		if err := ctx.Err(); err != nil {
			walk.err = err
			return walk
		}
		events, hasMore, nextOffset, err := e.searchPage(ctx, &params)
		walk.calls++
		if err != nil {
			walk.err = err
			return walk
		}
		for withinPage, event := range events {
			eventKey := strings.ToLower(strings.TrimSpace(event.EventID))
			if eventKey == "" {
				continue
			}
			if _, duplicate := seen[eventKey]; duplicate {
				continue
			}
			seen[eventKey] = struct{}{}
			walk.hits = append(walk.hits, searchHit{event: event, page: page, rank: params.Offset + withinPage})
			e.cacheEvent(event)
		}
		if !hasMore {
			return walk
		}
		if nextOffset <= params.Offset {
			walk.err = fmt.Errorf("search_events returned a non-advancing pagination offset")
			return walk
		}
		params.Offset = nextOffset
	}
	// The last allowed page still reported more matches.
	walk.truncated = true
	return walk
}

// searchPage requests the page params points at and pins params to the
// first page's versions.
func (e *Engine) searchPage(
	ctx context.Context,
	params *mcpclient.SearchParams,
) (events []mcpclient.Event, hasMore bool, nextOffset int, err error) {
	page, err := e.mcpClient.SearchEventsPage(ctx, *params)
	if err == nil {
		err = pinSearchVersions(params, page)
	}
	if err != nil {
		return nil, false, 0, err
	}
	return page.Events, page.HasMore, page.NextOffset, nil
}

// pinSearchVersions pins params to the data and exclusion versions of the
// first page and rejects a later page from another snapshot.
func pinSearchVersions(params *mcpclient.SearchParams, page *mcpclient.SearchEventsPage) error {
	if page == nil || page.DataVersion == 0 || strings.TrimSpace(page.ExclusionVersion) == "" {
		return fmt.Errorf("search_events did not return complete evidence and exclusion versions for stable pagination")
	}
	if params.DataVersion == 0 {
		params.DataVersion = page.DataVersion
	} else if page.DataVersion != params.DataVersion {
		return fmt.Errorf("case data changed during search_events pagination")
	}
	if params.ExclusionVersion == "" {
		params.ExclusionVersion = page.ExclusionVersion
	} else if page.ExclusionVersion != params.ExclusionVersion {
		return fmt.Errorf("exclusion filters changed during search_events pagination")
	}
	return nil
}

// discoveryReads keeps what score-shadow candidate harvest and deterministic
// discovery read during one run: each feature's page walks by query, and the
// event details by lower-cased event ID. Within a pass, a query that several
// families send is walked once and a row that several queries return is read
// once. A retried pass reuses them too, so it repeats only the searches and
// detail reads that failed. Every run starts with empty ones.
type discoveryReads struct {
	harvestWalks   map[string]searchWalk
	discoveryWalks map[deterministicDiscoverySearchKey]searchWalk
	details        map[string]mcpclient.Event
}

func newDiscoveryReads() discoveryReads {
	return discoveryReads{
		harvestWalks:   make(map[string]searchWalk),
		discoveryWalks: make(map[deterministicDiscoverySearchKey]searchWalk),
		details:        make(map[string]mcpclient.Event),
	}
}

// forgetFailedWalks drops the walks that failed, so that the pass about to
// start searches their queries again. Within a pass, a failed walk is reused
// like any other.
func forgetFailedWalks[K comparable](walks map[K]searchWalk) {
	maps.DeleteFunc(walks, func(_ K, walk searchWalk) bool { return walk.err != nil })
}

// hydration is the detail row of one event, or the error that kept it from
// being read.
type hydration struct {
	event mcpclient.Event
	err   error
}

// eventDetailBatchSize is the most event details one get_events_by_ids call
// asks for. The server accepts 50 IDs but fails a result larger than
// 256 KiB, and with complete raw fields one THOR event detail is mostly 2 to
// 10 KiB.
const eventDetailBatchSize = 25

// hydrateAll returns the detail row of each of events, in order, and the
// MCP calls it took. A detail this run already read is reused without a
// call. The other compact rows are read eventDetailBatchSize at a time;
// whatever a batch does not return, because the batch failed or did not find
// the event, is read as hydrateIfCompact reads it. A detail
// read is kept for the rest of the run, a failed read is not, so a later
// pass tries it again. An event the case does not have is traced and its
// result carries mcpclient.ErrEventNotFound, which the callers do not count
// as a failure. Once the run is cancelled, the rows not yet read fail with its
// error.
func (e *Engine) hydrateAll(ctx context.Context, events []mcpclient.Event) ([]hydration, int) {
	results := make([]hydration, len(events))
	details := e.discoveryReads.details
	unread := make([]int, 0, len(events))
	for index, event := range events {
		if detailed, ok := details[detailKey(event)]; ok {
			e.cacheEvent(detailed)
			results[index] = hydration{event: detailed}
			continue
		}
		unread = append(unread, index)
	}
	unread, calls := e.readDetailBatches(ctx, events, unread, results)
	for position, index := range unread {
		event := events[index]
		detailed, eventCalls, err := e.hydrateIfCompact(ctx, event)
		calls += eventCalls
		results[index] = hydration{event: detailed, err: err}
		if err == nil {
			details[detailKey(event)] = detailed
			continue
		}
		if errors.Is(err, mcpclient.ErrEventNotFound) {
			e.thinkingLog.AddWithContext(PhaseSkipping, "Event not found", err.Error(), event.EventID, "")
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			for _, rest := range unread[position+1:] {
				results[rest] = hydration{event: events[rest], err: ctxErr}
			}
			break
		}
	}
	return results, calls
}

// readDetailBatches reads the compact rows among the unread rows of events in
// batches, when there are at least two, and fills in their results. It
// returns the rows still unread, in order, and the calls it took.
func (e *Engine) readDetailBatches(ctx context.Context, events []mcpclient.Event, unread []int, results []hydration) ([]int, int) {
	compact := make([]int, 0, len(unread))
	for _, index := range unread {
		if !carriesRawFields(events[index]) {
			compact = append(compact, index)
		}
	}
	if len(compact) < 2 {
		return unread, 0
	}
	read := make(map[int]bool, len(compact))
	calls := 0
	for start := 0; start < len(compact); start += eventDetailBatchSize {
		batch := compact[start:min(start+eventDetailBatchSize, len(compact))]
		ids := make([]string, len(batch))
		for position, index := range batch {
			ids[position] = events[index].EventID
		}
		batchDetails, err := e.mcpClient.GetEventsByIDs(ctx, ids)
		calls++
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				for _, index := range unread {
					if !read[index] {
						results[index] = hydration{event: events[index], err: ctxErr}
					}
				}
				return nil, calls
			}
			e.debugLog("Reading %d event details in one call failed; reading them one at a time: %v", len(ids), err)
			continue
		}
		byID := make(map[string]mcpclient.Event, len(batchDetails))
		for _, detailed := range batchDetails {
			byID[detailed.EventID] = detailed
		}
		for _, index := range batch {
			detailed, found := byID[events[index].EventID]
			if !found {
				continue
			}
			e.cacheEvent(detailed)
			e.discoveryReads.details[detailKey(events[index])] = detailed
			results[index] = hydration{event: detailed}
			read[index] = true
		}
	}
	remaining := make([]int, 0, len(unread)-len(read))
	for _, index := range unread {
		if !read[index] {
			remaining = append(remaining, index)
		}
	}
	return remaining, calls
}

// detailKey is the key of event's detail in discoveryReads.
func detailKey(event mcpclient.Event) string {
	return strings.ToLower(strings.TrimSpace(event.EventID))
}

// carriesRawFields reports whether event came from a detail response: search
// list rows omit every raw field.
func carriesRawFields(event mcpclient.Event) bool {
	return strings.TrimSpace(event.RawObject) != "" ||
		strings.TrimSpace(event.RawReasons) != "" ||
		strings.TrimSpace(event.RawReferences) != "" ||
		strings.TrimSpace(event.RawRecord) != ""
}

// hydrateIfCompact returns event's detail row and the MCP calls it took.
// Search list rows omit the raw fields that classification and lineage
// proofs read. A row that already carries one came from a detail response,
// so it is returned as it is instead of being fetched again.
func (e *Engine) hydrateIfCompact(ctx context.Context, event mcpclient.Event) (mcpclient.Event, int, error) {
	if carriesRawFields(event) {
		e.cacheEvent(event)
		return event, 0, nil
	}
	detailed, err := e.mcpClient.GetEvent(ctx, event.EventID)
	if err != nil {
		return event, 1, err
	}
	if detailed == nil {
		return event, 1, fmt.Errorf("event %s: %w", event.EventID, mcpclient.ErrEventNotFound)
	}
	e.cacheEvent(*detailed)
	return *detailed, 1, nil
}

// scopedEvidenceKey identifies one artifact within one host and source scan.
// Equivalent timestamp rows for one artifact within one source scan should
// not consume a family's quota. When a legacy record has no scan ID, retain
// its source file as the source scope instead, so separate imports from the
// same host cannot silently collapse into one occurrence.
func scopedEvidenceKey(event mcpclient.Event) string {
	sourceScope := strings.TrimSpace(event.ScanID)
	if sourceScope != "" {
		sourceScope = "scan:" + sourceScope
	} else if sourceFile := event.SourceFile; sourceFile != "" {
		sourceScope = "source:" + sourceFile
	} else {
		sourceScope = "legacy-case"
	}
	return evidenceKeyPart(strings.ToLower(strings.TrimSpace(event.Hostname))) +
		evidenceKeyPart(sourceScope) +
		evidenceKeyPart(evidenceArtifactKey(event))
}

// Discovery de-duplication is deliberately case-sensitive for artifact and
// scan identities. Windows duplicates normally retain the exact generated
// ObjectID, while lower-casing here would silently merge distinct Linux/macOS
// paths and mixed-case THOR scan IDs. Length prefixes avoid delimiter-driven
// collisions without changing the evidence values.
func evidenceArtifactKey(event mcpclient.Event) string {
	if event.ObjectID != "" {
		return "object:" + evidenceKeyPart(event.ObjectID)
	}
	return "fallback:" +
		evidenceKeyPart(event.ObjectType) +
		evidenceKeyPart(event.Title) +
		evidenceKeyPart(event.Entity)
}

func evidenceKeyPart(value string) string {
	return fmt.Sprintf("%d:%s", len(value), value)
}

// interleaveFamilies takes one candidate per family per round, in family
// order, until each family has filled its quota or next has nothing left for
// it, so a noisy family cannot use up the run before another one is seen.
// next(family) returns that family's next admissible candidate.
func interleaveFamilies[T any](quotas []int, next func(family int) (T, bool)) []T {
	selected := make([]T, 0)
	taken := make([]int, len(quotas))
	for {
		progress := false
		for family, quota := range quotas {
			if taken[family] >= quota {
				continue
			}
			candidate, ok := next(family)
			if !ok {
				continue
			}
			selected = append(selected, candidate)
			taken[family]++
			progress = true
		}
		if !progress {
			return selected
		}
	}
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

// hydration records one attempt to load a search hit's detail row. A hit whose
// event the case does not have counts as neither hydrated nor failed: nothing
// failed, and there is nothing to classify.
func (s *discoveryStats) hydration(err error) {
	if errors.Is(err, mcpclient.ErrEventNotFound) {
		return
	}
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
