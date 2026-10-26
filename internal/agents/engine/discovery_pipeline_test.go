package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests drive score-shadow candidate harvest and deterministic discovery
// through their entry points, so they hold whichever helpers the two features
// use to page, hydrate, de-duplicate and interleave.

// offsetOnlyClient hides SearchEventsPage, so the engine pages search_events
// by offset alone, as it does for any client without versioned pages.
type offsetOnlyClient struct{ forensicClient }

// seedingClient answers get_high_score_events with fixed seeds.
type seedingClient struct {
	forensicClient
	seeds []mcpclient.Event
}

func (c seedingClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return append([]mcpclient.Event(nil), c.seeds...), nil
}

// scriptedPagesClient returns pages[i] for the i-th SearchEventsPage call
// (the last one repeats), including pages a well-behaved server never sends.
type scriptedPagesClient struct {
	*deterministicDiscoveryForensicClient
	pages []mcpclient.SearchEventsPage
	calls int
}

func (c *scriptedPagesClient) SearchEventsPage(_ context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	c.searchParams = append(c.searchParams, params)
	page := c.pages[min(c.calls, len(c.pages)-1)]
	c.calls++
	return &page, nil
}

// cancellingClient cancels the run at one point of a page walk: "search"
// fails the first search with the cancellation, "page" returns the first page
// and then cancels, "detail" fails the first detail call.
type cancellingClient struct {
	*deterministicDiscoveryForensicClient
	cancel context.CancelFunc
	at     string
}

func (c *cancellingClient) SearchEvents(ctx context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	switch c.at {
	case "search":
		c.cancel()
		return nil, ctx.Err()
	case "page":
		defer c.cancel()
	}
	return c.deterministicDiscoveryForensicClient.SearchEvents(ctx, params)
}

func (c *cancellingClient) SearchEventsPage(ctx context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	switch c.at {
	case "search":
		c.cancel()
		return nil, ctx.Err()
	case "page":
		defer c.cancel()
	}
	return c.deterministicDiscoveryForensicClient.SearchEventsPage(ctx, params)
}

func (c *cancellingClient) GetEvent(ctx context.Context, eventID string) (*mcpclient.Event, error) {
	if c.at == "detail" {
		c.cancel()
		return nil, ctx.Err()
	}
	return c.deterministicDiscoveryForensicClient.GetEvent(ctx, eventID)
}

func registryHit(id string) mcpclient.Event {
	return mcpclient.Event{
		EventID: id, ObjectID: "registry:" + id, ObjectType: "registry value", Hostname: "HOST", ScanID: "scan",
		Title: `CurrentVersion\Run ` + id,
	}
}

func withRawObject(event mcpclient.Event) mcpclient.Event {
	event.RawObject = `{"key":"CurrentVersion\\Run"}`
	return event
}

func registryDiscoveryPolicy(pageSize, maxPages int, queries ...string) *scenario.DeterministicDiscoveryConfig {
	family := scenario.DeterministicDiscoveryFamily{ID: "registry", Quota: 50, MatchTerms: []string{`CurrentVersion\Run`}}
	for _, query := range queries {
		family.Queries = append(family.Queries, scenario.DeterministicDiscoveryQuery{Text: query})
	}
	return &scenario.DeterministicDiscoveryConfig{
		PageSize: pageSize, MaxPagesPerQuery: maxPages, Families: []scenario.DeterministicDiscoveryFamily{family},
	}
}

func queuedEventIDs(engine *Engine) []string {
	var ids []string
	for todo := engine.state.PopTodo(); todo != nil; todo = engine.state.PopTodo() {
		ids = append(ids, todo.EventID)
	}
	return ids
}

func totalGetEventCalls(calls map[string]int) int {
	total := 0
	for _, count := range calls {
		total += count
	}
	return total
}

func TestDeterministicDiscoveryPagingDefaults(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 600)
	for index := range 600 {
		hits = append(hits, withRawObject(registryHit(fmt.Sprintf("ev%03d", index))))
	}
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"run": hits}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(0, 0, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if len(client.searchParams) != 5 {
		t.Fatalf("search calls = %d, want the default 5 pages", len(client.searchParams))
	}
	for index, params := range client.searchParams {
		wantVersion := uint64(0)
		wantExclusion := ""
		if index > 0 {
			wantVersion, wantExclusion = 1, "filters-1"
		}
		if params.Limit != 100 || params.Offset != index*100 || params.SortBy != "discovery" || !params.SortDescending ||
			!params.IncludeUntimed || params.MaxScore != nil || params.DataVersion != wantVersion || params.ExclusionVersion != wantExclusion {
			t.Fatalf("page %d params = %#v, want default size 100, discovery order and pinned versions after page 1", index, params)
		}
	}
	if calls := totalGetEventCalls(client.getEventCalls); calls != 0 {
		t.Fatalf("GetEvent calls = %d, want none for rows that carry raw fields", calls)
	}
	if got := engine.state.GetStats().MCPCalls; got != 5 {
		t.Fatalf("MCP calls = %d, want 5", got)
	}
}

func TestDeterministicDiscoveryReportsUnusablePagination(t *testing.T) {
	page := func(version uint64, exclusion string, hasMore bool, nextOffset int, ids ...string) mcpclient.SearchEventsPage {
		events := make([]mcpclient.Event, 0, len(ids))
		for _, id := range ids {
			events = append(events, withRawObject(registryHit(id)))
		}
		return mcpclient.SearchEventsPage{
			Events: events, HasMore: hasMore, NextOffset: nextOffset, DataVersion: version, ExclusionVersion: exclusion,
		}
	}
	tests := []struct {
		name      string
		client    forensicClient
		wantErr   string
		wantCalls int
	}{
		{
			name:    "client without versioned pages",
			client:  offsetOnlyClient{&deterministicDiscoveryForensicClient{}},
			wantErr: "deterministic discovery requires versioned search pagination",
		},
		{
			name:      "page without versions",
			client:    &scriptedPagesClient{pages: []mcpclient.SearchEventsPage{page(0, "", false, 0, "a")}},
			wantErr:   "did not return complete evidence and exclusion versions",
			wantCalls: 1,
		},
		{
			name: "data version changes between pages",
			client: &scriptedPagesClient{pages: []mcpclient.SearchEventsPage{
				page(1, "filters-1", true, 1, "a"), page(2, "filters-1", false, 0, "b"),
			}},
			wantErr:   "case data changed during",
			wantCalls: 2,
		},
		{
			name: "exclusion filters change between pages",
			client: &scriptedPagesClient{pages: []mcpclient.SearchEventsPage{
				page(1, "filters-1", true, 1, "a"), page(1, "filters-2", false, 0, "b"),
			}},
			wantErr:   "exclusion filters changed during",
			wantCalls: 2,
		},
		{
			name:      "offset does not advance",
			client:    &scriptedPagesClient{pages: []mcpclient.SearchEventsPage{page(1, "filters-1", true, 0, "a")}},
			wantErr:   "search_events returned a non-advancing pagination offset",
			wantCalls: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if scripted, ok := test.client.(*scriptedPagesClient); ok {
				scripted.deterministicDiscoveryForensicClient = &deterministicDiscoveryForensicClient{}
			}
			engine := newDeterministicDiscoveryTestEngine(test.client, &lineageRecordingLLM{}, registryDiscoveryPolicy(1, 5, "run"))
			err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
			if err == nil || !strings.Contains(err.Error(), "all deterministic discovery searches failed") || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("executeDeterministicDiscovery() error = %v, want total search failure with %q", err, test.wantErr)
			}
			if got := engine.state.GetStats().MCPCalls; got != test.wantCalls {
				t.Fatalf("MCP calls = %d, want %d", got, test.wantCalls)
			}
			if ids := queuedEventIDs(engine); len(ids) != 0 {
				t.Fatalf("queued %v from an unusable page walk", ids)
			}
		})
	}
}

func TestDeterministicDiscoverySkipsBlankAndRepeatedEventIDs(t *testing.T) {
	compact := registryHit("a")
	repeated := registryHit("A")
	blank := registryHit(" ")
	empty := registryHit("")
	other := registryHit("b")
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"run": {compact, blank, repeated, empty, other}},
		events:        map[string]mcpclient.Event{"a": withRawObject(compact), "b": withRawObject(other)},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(2, 5, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if client.getEventCalls["a"] != 1 || client.getEventCalls["b"] != 1 || totalGetEventCalls(client.getEventCalls) != 2 {
		t.Fatalf("GetEvent calls = %v, want one per distinct event ID", client.getEventCalls)
	}
	if ids := queuedEventIDs(engine); strings.Join(ids, ",") != "a,b" {
		t.Fatalf("queued = %v, want a,b", ids)
	}
}

func TestDeterministicDiscoveryHydratesOnlyCompactRows(t *testing.T) {
	rawRecordOnly := registryHit("raw-record-only")
	rawRecordOnly.RawRecord = `{"key":"CurrentVersion\\Run"}`
	compact := registryHit("compact")
	missing := registryHit("missing")
	unclassified := mcpclient.Event{EventID: "unclassified", ObjectID: "file:x", ObjectType: "file", Title: "x"}
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"run": {rawRecordOnly, compact, missing, unclassified}},
		events: map[string]mcpclient.Event{
			"compact":      withRawObject(compact),
			"unclassified": {EventID: "unclassified", ObjectID: "file:x", ObjectType: "file", Title: "x", RawObject: `{"path":"x"}`},
		},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))

	err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
	if err == nil || !strings.Contains(err.Error(), "0 search failure(s), 1 hydration failure(s); 2 surviving candidate(s) were queued") {
		t.Fatalf("executeDeterministicDiscovery() error = %v, want the missing detail reported", err)
	}
	if client.getEventCalls["raw-record-only"] != 0 || totalGetEventCalls(client.getEventCalls) != 3 {
		t.Fatalf("GetEvent calls = %v, want every compact row hydrated and the raw-record row not", client.getEventCalls)
	}
	if ids := queuedEventIDs(engine); strings.Join(ids, ",") != "raw-record-only,compact" &&
		strings.Join(ids, ",") != "compact,raw-record-only" {
		t.Fatalf("queued = %v, want the two classified rows", ids)
	}
	if got := engine.state.GetStats().MCPCalls; got != 4 {
		t.Fatalf("MCP calls = %d, want one search and three details", got)
	}
}

// cancellationPoints maps where cancellingClient cancels to the MCP calls
// made by then over two matching rows: the cancelled search, the first of two
// one-row pages, or one ten-row page and one detail.
var cancellationPoints = []struct {
	at        string
	pageSize  int
	wantCalls int
}{{"search", 1, 1}, {"page", 1, 1}, {"detail", 10, 2}}

func TestDeterministicDiscoveryStopsWhenTheRunIsCancelled(t *testing.T) {
	for _, point := range cancellationPoints {
		t.Run(point.at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := &cancellingClient{
				deterministicDiscoveryForensicClient: &deterministicDiscoveryForensicClient{
					searchResults: map[string][]mcpclient.Event{"run": {registryHit("a"), registryHit("b")}},
				},
				cancel: cancel, at: point.at,
			}
			engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(point.pageSize, 5, "run"))
			if err := engine.executeDeterministicDiscovery(ctx, &TodoItem{ID: "discovery"}); !errors.Is(err, context.Canceled) {
				t.Fatalf("executeDeterministicDiscovery() error = %v, want context.Canceled", err)
			}
			if got := engine.state.GetStats().MCPCalls; got != point.wantCalls {
				t.Fatalf("MCP calls = %d, want %d counted before the cancellation", got, point.wantCalls)
			}
			if ids := queuedEventIDs(engine); len(ids) != 0 {
				t.Fatalf("queued %v from a cancelled discovery", ids)
			}
		})
	}
}

func TestDeterministicDiscoveryKeysRowsWithoutObjectIDByTypeTitleAndEntity(t *testing.T) {
	row := func(id, title string) mcpclient.Event {
		event := withRawObject(registryHit(id))
		event.ObjectID, event.Title = "", title
		return event
	}
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"run": {
		row("first", `CurrentVersion\Run a`), row("repeat", `CurrentVersion\Run a`), row("other", `CurrentVersion\Run b`),
	}}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(10, 1, "run"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v", err)
	}
	if ids := queuedEventIDs(engine); strings.Join(ids, ",") != "first,other" {
		t.Fatalf("queued = %v, want the repeated title collapsed into first", ids)
	}
}

func harvestFile(id, path string, score float64) mcpclient.Event {
	return mcpclient.Event{
		EventID: id, ObjectID: "File:" + path, ObjectType: "file", Title: path, Entity: path,
		Hostname: "HOST", ScanID: "scan", Score: score,
		RawObject: `{"type":"file","path":"` + path + `"}`,
	}
}

func compactRow(event mcpclient.Event) mcpclient.Event {
	event.RawObject = ""
	return event
}

func harvestSeed() mcpclient.Event {
	return harvestFile("seed", "/mnt/wp2shell/seed.exe", 80)
}

func payloadHarvest(pageSize, maxPages, quota int, queries ...string) *scenario.ScoreShadowCandidateHarvestConfig {
	return &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: pageSize, MaxPagesPerQuery: maxPages,
		Families: []scenario.ScoreShadowCandidateFamily{{
			ID: "payload", Quota: quota, Queries: queries, MatchTerms: []string{"anydesk"}, SeedTerms: []string{"wp2shell"},
		}},
	}
}

func selectedEventIDs(selected []scoreShadowHarvestCandidate) string {
	ids := make([]string, 0, len(selected))
	for _, candidate := range selected {
		ids = append(ids, candidate.Event.EventID)
	}
	return strings.Join(ids, ",")
}

func TestScoreShadowHarvestPagingDefaults(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 600)
	for index := range 600 {
		hits = append(hits, harvestFile(fmt.Sprintf("child%03d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%03d.exe", index), 0))
	}
	inner := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"anydesk": hits}}
	engine := newScoreShadowTestEngine(offsetOnlyClient{inner})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(0, 0, 3, "anydesk")

	selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(inner.searchParams) != 5 || calls != 5 {
		t.Fatalf("search calls = %d (reported %d), want the default 5 pages", len(inner.searchParams), calls)
	}
	for index, params := range inner.searchParams {
		if params.Limit != 100 || params.Offset != index*100 || params.MaxScore == nil || *params.MaxScore != 20 ||
			!params.IncludeUntimed || params.SortBy != "" || params.DataVersion != 0 || params.ExclusionVersion != "" {
			t.Fatalf("page %d params = %#v, want default size 100 bounded by child_max_score", index, params)
		}
	}
	if got := totalGetEventCalls(inner.getEventCalls); got != 0 {
		t.Fatalf("GetEvent calls = %d, want none for rows that carry a raw object", got)
	}
	if len(selected) != 3 {
		t.Fatalf("selected %d candidates, want the family quota of 3", len(selected))
	}
}

func TestScoreShadowHarvestStopsAtShortPageAndSkipsRepeatedRows(t *testing.T) {
	a := harvestFile("a", "/mnt/wp2shell/anydesk-a.exe", 0)
	b := harvestFile("b", "/mnt/wp2shell/anydesk-b.exe", 0)
	c := harvestFile("c", "/mnt/wp2shell/anydesk-c.exe", 0)
	empty := harvestFile("", "/mnt/wp2shell/anydesk-empty.exe", 0)
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": {compactRow(a), compactRow(b), compactRow(a), empty, compactRow(c)}},
		events:        map[string]mcpclient.Event{"a": a, "b": b, "c": c},
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{inner})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(2, 5, 5, "anydesk")

	selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(inner.searchParams) != 3 || calls != 6 {
		t.Fatalf("search calls = %d, total calls = %d; want 3 pages (stop after the short one) and 3 details", len(inner.searchParams), calls)
	}
	if inner.getEventCalls["a"] != 1 || totalGetEventCalls(inner.getEventCalls) != 3 {
		t.Fatalf("GetEvent calls = %v, want one per distinct event", inner.getEventCalls)
	}
	// Selection round-robins page buckets: page 1 gives a, page 3 gives c.
	if got := selectedEventIDs(selected); got != "a,c,b" {
		t.Fatalf("selected = %s, want a,c,b (one per page bucket per round)", got)
	}
}

func TestScoreShadowHarvestProbesTheEarliestRowOfAnObject(t *testing.T) {
	// One object appears on page 2 of the first query and on page 1 of the
	// second. The earlier page wins the probe; only that row is hydrated.
	filler := harvestFile("filler", "/mnt/wp2shell/anydesk-filler.exe", 0)
	late := harvestFile("late", "/mnt/wp2shell/anydesk-shared.exe", 0)
	early := harvestFile("early", "/mnt/wp2shell/anydesk-shared.exe", 0)
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"anydesk":      {compactRow(filler), compactRow(late)},
			"anydesk.exe":  {compactRow(early)},
			"unused-query": nil,
		},
		events: map[string]mcpclient.Event{"filler": filler, "late": late, "early": early},
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{inner})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(1, 3, 5, "anydesk", "anydesk.exe")

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if inner.getEventCalls["late"] != 0 || inner.getEventCalls["early"] != 1 {
		t.Fatalf("GetEvent calls = %v, want only the earlier-page row of the shared object probed", inner.getEventCalls)
	}
	if got := selectedEventIDs(selected); got != "filler,early" && got != "early,filler" {
		t.Fatalf("selected = %s, want filler and the earlier row of the shared object", got)
	}
}

func TestScoreShadowHarvestSeedCapDefaultsToFiveChildren(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 7)
	for index := range 7 {
		hits = append(hits, harvestFile(fmt.Sprintf("child%d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%d.exe", index), 0))
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{&deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": hits},
	}})
	engine.scenario.ScoreShadow.MaxChildrenPerSeed = 0
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 10, "anydesk")

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(selected) != defaultScoreShadowChildren {
		t.Fatalf("selected %d candidates for one seed, want the default per-seed cap %d", len(selected), defaultScoreShadowChildren)
	}
}

func TestScoreShadowHarvestSkipsCandidatesNoSeedCanTake(t *testing.T) {
	first := harvestFile("first", "/mnt/wp2shell/anydesk-1.exe", 0)
	second := harvestFile("second", "/mnt/wp2shell/anydesk-2.exe", 0)
	engine := newScoreShadowTestEngine(offsetOnlyClient{&deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": {first, second}},
	}})
	engine.scenario.ScoreShadow.MaxChildrenPerSeed = 1
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 2, "anydesk")

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if got := selectedEventIDs(selected); got != "first" {
		t.Fatalf("selected = %s, want only the candidate that fits the one-child seed", got)
	}
}

func TestScoreShadowHarvestClassifiesHydratedRows(t *testing.T) {
	seed := harvestSeed()
	tooHigh := harvestFile("too-high", "/mnt/wp2shell/anydesk-high.exe", 50)
	// The list row lacks the match term; the hydrated detail has it.
	lateMatch := harvestFile("late-match", "/mnt/wp2shell/payload.exe", 0)
	lateMatch.RawObject = `{"type":"file","path":"/mnt/wp2shell/payload.exe","product":"AnyDesk"}`
	lateMatchRow := compactRow(lateMatch)
	lateMatchRow.Title, lateMatchRow.Entity, lateMatchRow.ObjectID = "payload", "", "File:/mnt/wp2shell/payload.exe"
	// Neither the list row nor the detail has the match term.
	noMatch := harvestFile("no-match", "/mnt/wp2shell/other.exe", 0)
	// The seed itself cannot be its own child.
	self := compactRow(seed)
	self.Score = 0
	self.Title = "anydesk"
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": {compactRow(tooHigh), lateMatchRow, compactRow(noMatch), self}},
		events: map[string]mcpclient.Event{
			"too-high": tooHigh, "late-match": lateMatch, "no-match": noMatch,
			"seed": {EventID: "seed", ObjectID: seed.ObjectID, ObjectType: "file", Title: "anydesk", Hostname: "HOST", ScanID: "scan", RawObject: seed.RawObject},
		},
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{inner})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 5, "anydesk")

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{seed})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if got := selectedEventIDs(selected); got != "late-match" {
		t.Fatalf("selected = %s, want only the row whose hydrated detail matches", got)
	}
	if inner.getEventCalls["too-high"] != 0 || inner.getEventCalls["late-match"] != 1 || inner.getEventCalls["no-match"] != 1 {
		t.Fatalf("GetEvent calls = %v, want rows above child_max_score dropped before hydration", inner.getEventCalls)
	}
}

func TestScoreShadowHarvestStopsWhenTheRunIsCancelled(t *testing.T) {
	for _, point := range cancellationPoints {
		t.Run(point.at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			first := harvestFile("first", "/mnt/wp2shell/anydesk-1.exe", 0)
			second := harvestFile("second", "/mnt/wp2shell/anydesk-2.exe", 0)
			client := &cancellingClient{
				deterministicDiscoveryForensicClient: &deterministicDiscoveryForensicClient{
					searchResults: map[string][]mcpclient.Event{"anydesk": {compactRow(first), compactRow(second)}},
				},
				cancel: cancel, at: point.at,
			}
			engine := newScoreShadowTestEngine(client)
			engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(point.pageSize, 5, 3, "anydesk")

			selected, calls, err := engine.harvestScoreShadowCandidates(ctx, []mcpclient.Event{harvestSeed()})
			if !errors.Is(err, context.Canceled) || len(selected) != 0 {
				t.Fatalf("harvestScoreShadowCandidates() = %d candidates, error %v; want context.Canceled", len(selected), err)
			}
			if calls != point.wantCalls {
				t.Fatalf("calls = %d, want %d counted before the cancellation", calls, point.wantCalls)
			}
		})
	}
}

func TestScoreShadowHarvestNeedsAPolicyAndSeeds(t *testing.T) {
	engine := newScoreShadowTestEngine(&deterministicDiscoveryForensicClient{})
	if selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()}); selected != nil || calls != 0 || err != nil {
		t.Fatalf("harvest without candidate_harvest = %v, %d, %v; want nothing", selected, calls, err)
	}
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")
	if selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), nil); selected != nil || calls != 0 || err != nil {
		t.Fatalf("harvest without seeds = %v, %d, %v; want nothing", selected, calls, err)
	}
}

func TestScoreShadowSeedsAreHydratedBeforeTheHarvest(t *testing.T) {
	good := harvestFile("seed-good", "/mnt/wp2shell/seed.exe", 80)
	broken := harvestFile("seed-broken", "/mnt/wp2shell/seed2.exe", 90)
	inner := &deterministicDiscoveryForensicClient{
		events:         map[string]mcpclient.Event{"seed-good": good},
		getEventErrors: map[string]error{"seed-broken": errors.New("detail unavailable")},
	}
	engine := newScoreShadowTestEngine(seedingClient{forensicClient: inner, seeds: []mcpclient.Event{compactRow(good), compactRow(broken)}})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")

	if err := engine.executeQuery(context.Background(), &TodoItem{
		ID: "seeds", Type: "query", Source: "mission",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}); err != nil {
		t.Fatalf("executeQuery() error = %v", err)
	}
	if inner.getEventCalls["seed-good"] != 1 || inner.getEventCalls["seed-broken"] != 1 {
		t.Fatalf("GetEvent calls = %v, want every compact seed hydrated once", inner.getEventCalls)
	}
	if cached := engine.eventCache["seed-good"]; cached.RawObject == "" {
		t.Fatal("hydrated seed was not cached with its raw object")
	}
	hydrationErrors := 0
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Kind == "candidate_hydration_error" && strings.Contains(entry.Summary, "seed-broken") {
			hydrationErrors++
		}
	}
	if hydrationErrors != 1 {
		t.Fatalf("hydration error entries for the broken seed = %d, want 1", hydrationErrors)
	}
	if ids := queuedEventIDs(engine); len(ids) != 2 {
		t.Fatalf("queued = %v, want both seeds, the unhydrated one in its compact form", ids)
	}
	// One seed query, two seed details and one harvest search.
	if got := engine.state.GetStats().MCPCalls; got != 4 {
		t.Fatalf("MCP calls = %d, want 4", got)
	}
}

func traceEntries(engine *Engine, kind string) []ThinkingEntry {
	var entries []ThinkingEntry
	for _, entry := range engine.thinkingLog.GetAll() {
		if entry.Kind == kind {
			entries = append(entries, entry)
		}
	}
	return entries
}

func TestScoreShadowHarvestReportsSearchAndHydrationFailures(t *testing.T) {
	good := harvestFile("good", "/mnt/wp2shell/anydesk-good.exe", 0)
	broken := harvestFile("broken-detail", "/mnt/wp2shell/anydesk-broken.exe", 0)
	missing := harvestFile("missing-detail", "/mnt/wp2shell/anydesk-missing.exe", 0)
	client := &deterministicDiscoveryForensicClient{
		searchResults:  map[string][]mcpclient.Event{"anydesk": {compactRow(good), compactRow(broken), compactRow(missing)}},
		searchErrors:   map[string]error{"anydesk-broken": errors.New("receiver snapshot unavailable")},
		events:         map[string]mcpclient.Event{"good": good},
		getEventErrors: map[string]error{"broken-detail": errors.New("detail unavailable")},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk", "anydesk-broken")

	selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err == nil || !strings.Contains(err.Error(), "1 search failure(s), 2 hydration failure(s)") {
		t.Fatalf("harvestScoreShadowCandidates() error = %v, want the failed search and both failed details reported", err)
	}
	if got := selectedEventIDs(selected); got != "good" {
		t.Fatalf("selected = %s, want the surviving candidate kept", got)
	}
	if calls != 5 {
		t.Fatalf("calls = %d, want two searches and three details", calls)
	}
	entries := traceEntries(engine, "candidate_harvest")
	if len(entries) != 1 || entries[0].Metadata["search_failures"] != 1 || entries[0].Metadata["hydration_failures"] != 2 {
		t.Fatalf("candidate_harvest entries = %#v, want the family's failures in its metadata", entries)
	}
}

func TestScoreShadowHarvestReportsEverySearchFailing(t *testing.T) {
	client := &deterministicDiscoveryForensicClient{
		searchErrors: map[string]error{"anydesk": errors.New("receiver snapshot unavailable")},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk")

	selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	if err == nil || !strings.Contains(err.Error(), "all score-shadow candidate harvest searches failed") || len(selected) != 0 || calls != 1 {
		t.Fatalf("harvestScoreShadowCandidates() = %d candidates, %d calls, error %v; want the total search failure reported",
			len(selected), calls, err)
	}
}

func TestScoreShadowHarvestFailureLeavesTheRunPartial(t *testing.T) {
	seed := harvestSeed()
	child := harvestFile("child", "/mnt/wp2shell/anydesk.exe", 0)
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": {compactRow(child)}},
		searchErrors:  map[string]error{"anydesk-broken": errors.New("receiver snapshot unavailable")},
		events:        map[string]mcpclient.Event{"seed": seed, "child": child},
	}
	engine := newScoreShadowTestEngine(seedingClient{forensicClient: inner, seeds: []mcpclient.Event{compactRow(seed)}})
	engine.llmClient = &lineageRecordingLLM{}
	engine.limits.maxSteps = 100
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(10, 1, 3, "anydesk", "anydesk-broken")
	if !engine.addTodo(TodoItem{
		ID: "seeds", Type: "query", Source: "mission", Description: "seed query",
		Metadata: map[string]interface{}{"query": "get_high_score_events(min_score=60, limit=100)"},
	}) {
		t.Fatal("could not queue the seed query")
	}

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatalf("investigationLoop() error = %v", err)
	}
	if !engine.HasIncompleteWork() || engine.state.GetStats().TodosFailed != 1 {
		t.Fatalf("partial harvest status = incomplete %v, stats %#v; want the seed query failed after retries",
			engine.HasIncompleteWork(), engine.state.GetStats())
	}
	if !engine.state.IsEventProcessed(seed.EventID) || !engine.state.IsEventProcessed(child.EventID) {
		t.Fatal("the seed and the surviving candidate were not analyzed before the partial run completed")
	}
}

func TestDeterministicDiscoveryReportsQueriesCutAtThePageCap(t *testing.T) {
	many := make([]mcpclient.Event, 0, 20)
	for index := range 20 {
		many = append(many, withRawObject(registryHit(fmt.Sprintf("many%02d", index))))
	}
	exact := make([]mcpclient.Event, 0, 10)
	for index := range 10 {
		exact = append(exact, withRawObject(registryHit(fmt.Sprintf("exact%02d", index))))
	}
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"many": many, "exact": exact}}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, registryDiscoveryPolicy(5, 2, "many", "exact"))

	if err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"}); err != nil {
		t.Fatalf("executeDeterministicDiscovery() error = %v, want a page cap reported, not failed", err)
	}
	entries := traceEntries(engine, "deterministic_discovery")
	if len(entries) != 1 || entries[0].Metadata["truncated_queries"] != 1 {
		t.Fatalf("deterministic_discovery entries = %#v, want truncated_queries 1", entries)
	}
	caps := traceEntries(engine, "search_page_cap")
	if len(caps) != 1 || !strings.Contains(caps[0].Details, `"many"`) || strings.Contains(caps[0].Details, `"exact"`) {
		t.Fatalf("search_page_cap entries = %#v, want one naming only the query with more matches", caps)
	}
}

func TestScoreShadowHarvestReportsQueriesCutAtThePageCap(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 20)
	for index := range 20 {
		hits = append(hits, harvestFile(fmt.Sprintf("child%02d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%02d.exe", index), 0))
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{&deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": hits},
	}})
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(5, 2, 3, "anydesk")

	if _, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()}); err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v, want a page cap reported, not failed", err)
	}
	entries := traceEntries(engine, "candidate_harvest")
	if len(entries) != 1 || entries[0].Metadata["truncated_queries"] != 1 {
		t.Fatalf("candidate_harvest entries = %#v, want truncated_queries 1", entries)
	}
	caps := traceEntries(engine, "search_page_cap")
	if len(caps) != 1 || !strings.Contains(caps[0].Details, `"anydesk"`) {
		t.Fatalf("search_page_cap entries = %#v, want one naming the capped query", caps)
	}
}

// pipelineRun is what one pipeline did with a client: its search requests
// per query, its detail calls, its MCP call count, its error and the event
// IDs it kept.
type pipelineRun struct {
	searches  map[string][]mcpclient.SearchParams
	details   map[string]int
	calls     int
	err       error
	selected  []string
	truncated int
}

func recordPipelineRun(client *deterministicDiscoveryForensicClient, calls int, err error, selected []string, truncated int) pipelineRun {
	run := pipelineRun{
		searches: make(map[string][]mcpclient.SearchParams), details: client.getEventCalls,
		calls: calls, err: err, selected: selected, truncated: truncated,
	}
	for _, params := range client.searchParams {
		run.searches[params.Query] = append(run.searches[params.Query], params)
	}
	client.searchParams, client.getEventCalls = nil, nil
	return run
}

// runBothPipelines runs deterministic discovery and score-shadow candidate
// harvest over the same queries, match term and client, one after the other.
func runBothPipelines(t *testing.T, client *deterministicDiscoveryForensicClient, pageSize, maxPages int, queries ...string) (discovery, harvest pipelineRun) {
	t.Helper()
	policy := registryDiscoveryPolicy(pageSize, maxPages, queries...)
	policy.Families[0].MatchTerms = []string{"anydesk"}
	discoveryEngine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)
	err := discoveryEngine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})
	truncated := 0
	if entries := traceEntries(discoveryEngine, "deterministic_discovery"); len(entries) == 1 {
		truncated, _ = entries[0].Metadata["truncated_queries"].(int)
	}
	ids := queuedEventIDs(discoveryEngine)
	slices.Sort(ids)
	discovery = recordPipelineRun(client, discoveryEngine.state.GetStats().MCPCalls, err, ids, truncated)

	harvestEngine := newScoreShadowTestEngine(client)
	harvestEngine.scenario.ScoreShadow.MaxChildrenPerSeed = 50
	harvestEngine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(pageSize, maxPages, 50, queries...)
	selected, calls, err := harvestEngine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()})
	truncated = 0
	if entries := traceEntries(harvestEngine, "candidate_harvest"); len(entries) == 1 {
		truncated, _ = entries[0].Metadata["truncated_queries"].(int)
	}
	ids = strings.Split(selectedEventIDs(selected), ",")
	slices.Sort(ids)
	harvest = recordPipelineRun(client, calls, err, ids, truncated)
	return discovery, harvest
}

func pagingOf(params []mcpclient.SearchParams) string {
	var pages []string
	for _, page := range params {
		pages = append(pages, fmt.Sprintf("limit=%d offset=%d data=%d filters=%q", page.Limit, page.Offset, page.DataVersion, page.ExclusionVersion))
	}
	return strings.Join(pages, "; ")
}

func TestHarvestAndDiscoveryWalkAndReportOneQueryAlike(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 10)
	details := make(map[string]mcpclient.Event, 10)
	for index := range 10 {
		hit := harvestFile(fmt.Sprintf("child%d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%d.exe", index), 0)
		hits = append(hits, compactRow(hit))
		details[hit.EventID] = hit
	}
	client := &deterministicDiscoveryForensicClient{
		searchResults:  map[string][]mcpclient.Event{"anydesk": hits},
		searchErrors:   map[string]error{"anydesk-broken": errors.New("receiver snapshot unavailable")},
		events:         details,
		getEventErrors: map[string]error{"child3": errors.New("detail unavailable")},
	}

	// Exactly two full pages: a versioned walk knows nothing is left.
	discovery, harvest := runBothPipelines(t, client, 5, 2, "anydesk", "anydesk-broken")

	if got, want := pagingOf(harvest.searches["anydesk"]), pagingOf(discovery.searches["anydesk"]); got != want {
		t.Errorf("harvest paging = %s\nwant discovery's %s", got, want)
	}
	if harvest.truncated != 0 || discovery.truncated != 0 {
		t.Errorf("truncated queries: harvest %d, discovery %d; want 0 for a walk that read every match", harvest.truncated, discovery.truncated)
	}
	if totalGetEventCalls(harvest.details) != totalGetEventCalls(discovery.details) || harvest.calls != discovery.calls {
		t.Errorf("calls: harvest %d (%d details), discovery %d (%d details); want the same",
			harvest.calls, totalGetEventCalls(harvest.details), discovery.calls, totalGetEventCalls(discovery.details))
	}
	const wantFailures = "1 search failure(s), 1 hydration failure(s)"
	if harvest.err == nil || discovery.err == nil ||
		!strings.Contains(harvest.err.Error(), wantFailures) || !strings.Contains(discovery.err.Error(), wantFailures) {
		t.Errorf("errors: harvest %v, discovery %v; want both to report %q", harvest.err, discovery.err, wantFailures)
	}
}

func TestScoreShadowHarvestHonorsPageSizeUpTo500(t *testing.T) {
	hits := make([]mcpclient.Event, 0, 600)
	for index := range 600 {
		hits = append(hits, harvestFile(fmt.Sprintf("child%03d", index), fmt.Sprintf("/mnt/wp2shell/anydesk-%03d.exe", index), 0))
	}
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"anydesk": hits}}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = payloadHarvest(500, 1, 3, "anydesk")

	if _, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{harvestSeed()}); err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(client.searchParams) != 1 || client.searchParams[0].Limit != 500 {
		t.Fatalf("search requests = %#v, want one page of the configured 500 rows", client.searchParams)
	}
}

func TestHarvestAndDiscoveryHydrateTheSameRows(t *testing.T) {
	rawRecordOnly := harvestFile("raw-record-only", "/mnt/wp2shell/anydesk-record.exe", 0)
	rawRecordOnly.RawRecord, rawRecordOnly.RawObject = `{"path":"/mnt/wp2shell/anydesk-record.exe"}`, ""
	compact := harvestFile("compact", "/mnt/wp2shell/anydesk-compact.exe", 0)
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{"anydesk": {rawRecordOnly, compactRow(compact)}},
		events:        map[string]mcpclient.Event{"raw-record-only": rawRecordOnly, "compact": compact},
	}

	discovery, harvest := runBothPipelines(t, client, 10, 1, "anydesk")

	if discovery.details["raw-record-only"] != 0 || harvest.details["raw-record-only"] != 0 {
		t.Errorf("detail calls for a row that carries a raw field: discovery %d, harvest %d; want none",
			discovery.details["raw-record-only"], harvest.details["raw-record-only"])
	}
	if discovery.details["compact"] != 1 || harvest.details["compact"] != 1 {
		t.Errorf("detail calls for a compact row: discovery %d, harvest %d; want one each",
			discovery.details["compact"], harvest.details["compact"])
	}
}

func TestHarvestAndDiscoveryKeepTheSameOccurrencesApart(t *testing.T) {
	// Paths that differ only in case are two files on Linux, and an import
	// without a scan ID is scoped by its source file.
	upper := harvestFile("upper", "/opt/tools/AnyDesk", 0)
	lower := harvestFile("lower", "/opt/tools/anydesk", 0)
	firstImport := harvestFile("first-import", "/opt/tools/anydesk.bin", 0)
	firstImport.ScanID, firstImport.SourceFile = "", "host-a-monday.jsonl"
	secondImport := firstImport
	secondImport.EventID, secondImport.SourceFile = "second-import", "host-a-tuesday.jsonl"
	rows := []mcpclient.Event{upper, lower, firstImport, secondImport}
	details := make(map[string]mcpclient.Event, len(rows))
	for _, row := range rows {
		details[row.EventID] = row
	}
	client := &deterministicDiscoveryForensicClient{searchResults: map[string][]mcpclient.Event{"anydesk": rows}, events: details}

	discovery, harvest := runBothPipelines(t, client, 10, 1, "anydesk")

	if want := []string{"first-import", "lower", "second-import", "upper"}; !slices.Equal(discovery.selected, want) {
		t.Fatalf("discovery kept %v, want %v", discovery.selected, want)
	}
	if !slices.Equal(harvest.selected, discovery.selected) {
		t.Fatalf("harvest kept %v, want discovery's %v", harvest.selected, discovery.selected)
	}
}

// traceMetadata renders the metadata of the trace entries of kind, one line
// per entry with its keys in order.
func traceMetadata(engine *Engine, kind string, keys ...string) []string {
	var lines []string
	for _, entry := range traceEntries(engine, kind) {
		fields := make([]string, 0, len(keys))
		for _, key := range keys {
			fields = append(fields, fmt.Sprintf("%s=%v", key, entry.Metadata[key]))
		}
		lines = append(lines, strings.Join(fields, " "))
	}
	return lines
}

func TestScoreShadowHarvestOfTwoFamiliesSharingAQuery(t *testing.T) {
	seed := harvestSeed()
	other := harvestFile("other-seed", "/srv/teamviewer/seed.exe", 70)
	tooHigh := harvestFile("too-high", "/mnt/wp2shell/anydesk-high.exe", 50)
	anydesk1 := harvestFile("anydesk-1", "/mnt/wp2shell/anydesk-1.exe", 0)
	anydesk2 := harvestFile("anydesk-2", "/mnt/wp2shell/anydesk-2.exe", 5)
	teamviewer := harvestFile("teamviewer-1", "/srv/teamviewer/teamviewer-1.exe", 0)
	teamviewer.RawObject = `{"type":"file","path":"/srv/teamviewer/teamviewer-1.exe","dropped_by":"/srv/teamviewer/seed.exe"}`
	payload := harvestFile("payload-1", "/mnt/wp2shell/payload-1.exe", 0)
	inner := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			// A full page of the only allowed page: the walk is capped.
			"anydesk":    {compactRow(tooHigh), compactRow(anydesk1), compactRow(anydesk2)},
			"teamviewer": {compactRow(teamviewer)},
			"payload":    {compactRow(payload), compactRow(anydesk1)},
		},
		searchErrors: map[string]error{"broken": errors.New("receiver snapshot unavailable")},
		events:       map[string]mcpclient.Event{"anydesk-1": anydesk1, "anydesk-2": anydesk2, "teamviewer-1": teamviewer, "payload-1": payload},
	}
	engine := newScoreShadowTestEngine(offsetOnlyClient{inner})
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 3, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{
			{ID: "remote", Quota: 2, Queries: []string{"anydesk", "teamviewer", "broken"}, MatchTerms: []string{"anydesk", "teamviewer"}, SeedTerms: []string{"wp2shell", "teamviewer"}},
			{ID: "payload", Quota: 2, Queries: []string{"anydesk", "payload"}, MatchTerms: []string{"payload", "anydesk"}, SeedTerms: []string{"wp2shell"}},
		},
	}

	selected, calls, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{seed, other})

	var got []string
	for _, candidate := range selected {
		got = append(got, fmt.Sprintf("%s/%s<-%s %s verified=%v", candidate.Event.EventID, candidate.CandidateFamily, candidate.Seed.EventID, candidate.RelationType, candidate.Verified))
	}
	// Families alternate; the object both families found goes to the first.
	if want := []string{
		"anydesk-1/remote<-seed family_match verified=false",
		"payload-1/payload<-seed family_match verified=false",
		"teamviewer-1/remote<-other-seed shared_artifact_path verified=true",
		"anydesk-2/payload<-seed family_match verified=false",
	}; !slices.Equal(got, want) {
		t.Errorf("selected = %q\nwant %q", got, want)
	}
	if want := "score-shadow candidate harvest incomplete: 1 search failure(s), 0 hydration failure(s); 4 surviving candidate(s) were queued"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	// The repeated query is searched once; each family probes its own rows.
	wantDetails := map[string]int{"anydesk-1": 2, "anydesk-2": 2, "payload-1": 1, "teamviewer-1": 1}
	if calls != 10 || len(inner.searchParams) != 4 || !maps.Equal(inner.getEventCalls, wantDetails) {
		t.Errorf("calls = %d with %d searches and details %v; want 10 with 4 searches and details %v",
			calls, len(inner.searchParams), inner.getEventCalls, wantDetails)
	}
	metadata := traceMetadata(engine, "candidate_harvest", "family", "quota", "search_candidates", "eligible_candidates",
		"verified_candidates", "search_failures", "hydration_failures", "truncated_queries")
	if want := []string{
		"family=remote quota=2 search_candidates=3 eligible_candidates=3 verified_candidates=1 search_failures=1 hydration_failures=0 truncated_queries=1",
		"family=payload quota=2 search_candidates=3 eligible_candidates=3 verified_candidates=0 search_failures=0 hydration_failures=0 truncated_queries=1",
	}; !slices.Equal(metadata, want) {
		t.Errorf("candidate_harvest metadata = %q\nwant %q", metadata, want)
	}
	if caps, want := traceMetadata(engine, "search_page_cap", "capped_queries"), []string{"capped_queries=[anydesk]"}; !slices.Equal(caps, want) {
		t.Errorf("search_page_cap metadata = %q, want %q", caps, want)
	}
	if errs, want := traceMetadata(engine, "candidate_harvest_query_error", "family", "query"), []string{"family=remote query=broken"}; !slices.Equal(errs, want) {
		t.Errorf("candidate_harvest_query_error metadata = %q, want %q", errs, want)
	}
}

func TestDeterministicDiscoveryOfTwoFamiliesSharingAQuery(t *testing.T) {
	// hit is a compact search row; its detail carries the title as raw object.
	details := make(map[string]mcpclient.Event)
	hit := func(id, host, title string, score float64) mcpclient.Event {
		event := registryHit(id)
		event.Hostname, event.Title, event.Score = host, title, score
		detail := event
		detail.RawObject = `{"key":"` + title + `"}`
		details[id] = detail
		return event
	}
	runA := hit("run-a", "HOST-A", "autorun updater", 60)
	runA2 := hit("run-a2", "HOST-A", "autorun helper", 50)
	runB := hit("run-b", "HOST-B", "autorun updater", 40)
	once := hit("once-a", "HOST-A", "autorun setup once", 30)
	unmatched := hit("unmatched", "HOST-B", "runonce elsewhere", 90)
	evil := hit("evil-a", "HOST-A", "service evil autorun", 70)
	spooler := hit("spooler-b", "HOST-B", "service spooler", 20)
	client := &deterministicDiscoveryForensicClient{
		searchResults: map[string][]mcpclient.Event{
			"autorun": {runB, runA2, runA, evil},
			"runonce": {unmatched, once},
			"service": {evil, spooler},
		},
		searchErrors: map[string]error{"broken": errors.New("receiver snapshot unavailable")},
		events:       details,
	}
	policy := &scenario.DeterministicDiscoveryConfig{
		PageSize: 10, MaxPagesPerQuery: 1,
		Families: []scenario.DeterministicDiscoveryFamily{
			{ID: "run-keys", Quota: 3, MatchTerms: []string{"autorun"}, Queries: []scenario.DeterministicDiscoveryQuery{
				{Text: "autorun"}, {Text: "runonce"},
			}},
			{ID: "services", Quota: 2, MatchTerms: []string{"service"}, Queries: []scenario.DeterministicDiscoveryQuery{
				{Text: "service"}, {Text: "autorun"}, {Text: "broken"},
			}},
		},
	}
	engine := newDeterministicDiscoveryTestEngine(client, &lineageRecordingLLM{}, policy)

	err := engine.executeDeterministicDiscovery(context.Background(), &TodoItem{ID: "discovery"})

	var got []string
	for todo := engine.state.PopTodo(); todo != nil; todo = engine.state.PopTodo() {
		got = append(got, fmt.Sprintf("%s %d %s %s", todo.EventID, todo.Priority, todo.DiscoveryFamily, todo.Relationship))
	}
	// Families alternate, a family prefers a host it has not shown yet, and
	// an event already admitted by another family is not admitted again.
	if want := []string{
		`evil-a -20000 run-keys matched deterministic discovery family run-keys via literal query "autorun"`,
		`spooler-b -19999 services matched deterministic discovery family services via literal query "service"`,
		`run-b -19998 run-keys matched deterministic discovery family run-keys via literal query "autorun"`,
		`once-a -19997 run-keys matched deterministic discovery family run-keys via literal query "runonce"`,
	}; !slices.Equal(got, want) {
		t.Errorf("queued = %q\nwant %q", got, want)
	}
	if want := "deterministic discovery incomplete: 1 search failure(s), 0 hydration failure(s); 4 surviving candidate(s) were queued"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	// The repeated query is searched once and every event is hydrated once.
	wantDetails := map[string]int{"evil-a": 1, "once-a": 1, "run-a": 1, "run-a2": 1, "run-b": 1, "spooler-b": 1, "unmatched": 1}
	if calls := engine.state.GetStats().MCPCalls; calls != 11 || len(client.searchParams) != 4 || !maps.Equal(client.getEventCalls, wantDetails) {
		t.Errorf("MCP calls = %d with %d searches and details %v; want 11 with 4 searches and details %v",
			calls, len(client.searchParams), client.getEventCalls, wantDetails)
	}
	metadata := traceMetadata(engine, "deterministic_discovery", "families", "search_hits", "classified_candidates",
		"selected_candidates", "mcp_calls", "search_failures", "hydration_failures", "truncated_queries")
	if want := []string{
		"families=2 search_hits=12 classified_candidates=8 selected_candidates=4 mcp_calls=11 search_failures=1 hydration_failures=0 truncated_queries=0",
	}; !slices.Equal(metadata, want) {
		t.Errorf("deterministic_discovery metadata = %q\nwant %q", metadata, want)
	}
}
