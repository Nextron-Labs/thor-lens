package engine

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func TestScoreShadowFamilyQueriesDeriveRareSeedPivots(t *testing.T) {
	seed := mcpclient.Event{
		EventID: "payload-seed", ObjectType: "file", Score: 84,
		ObjectID:  "File:/mnt/case/plugins/webshell_abcd/payload-42.exe",
		Entity:    "/mnt/case/plugins/webshell_abcd/payload-42.exe",
		RawObject: `{"path":"/mnt/case/plugins/webshell_abcd/payload-42.exe","producer":"meterpreter"}`,
	}
	family := scenario.ScoreShadowCandidateFamily{
		ID: "payload", Queries: []string{"meterpreter"}, MatchTerms: []string{".exe"},
		SeedTerms: []string{"meterpreter"}, DeriveSeedQueries: true, MaxDerivedSeedQueries: 8,
	}

	queries := scoreShadowFamilyQueries([]mcpclient.Event{seed}, family)
	joined := strings.ToLower(strings.Join(queries, "\n"))
	if !strings.Contains(joined, "payload-42.exe") || !strings.Contains(joined, "/mnt/case/plugins/webshell_abcd/payload-42.exe") {
		t.Fatalf("derived queries = %#v, want seed basename and exact artifact path", queries)
	}
	if scoreShadowDerivedPivotSafe(`C:\Windows\System32\cmd.exe`) {
		t.Fatal("common system binary was accepted as a derived rare pivot")
	}
}

func TestScoreShadowDerivedSeedQueriesDoNotInventDriveLetters(t *testing.T) {
	// Object ID schemes such as "File:" and "Registry:" end in a letter and a
	// colon. The path extractor must not read that as the drive of the path that
	// follows, or the sweep searches for text that no event contains.
	driveLetterPivot := regexp.MustCompile(`(?i)^[a-z]:/`)
	tests := []struct {
		name      string
		seed      mcpclient.Event
		want      string
		realDrive string // the only derived query allowed to start with a drive letter
	}{
		{
			name: "mounted file",
			seed: mcpclient.Event{
				EventID: "seed", ObjectType: "file", ObjectID: "File:/mnt/case/plugins/webshell_abcd/payload-42.exe",
				Entity: "/mnt/case/plugins/webshell_abcd/payload-42.exe",
			},
			want: "/mnt/case/plugins/webshell_abcd/payload-42.exe",
		},
		{
			name: "registry value",
			seed: mcpclient.Event{
				EventID: "seed", ObjectType: "registry value",
				ObjectID: "Registry:/HKEY_LOCAL_MACHINE/SOFTWARE/Microsoft/Windows/CurrentVersion/Run/evilkit-updater",
			},
			want: "Registry:/HKEY_LOCAL_MACHINE/SOFTWARE/Microsoft/Windows/CurrentVersion/Run/evilkit-updater",
		},
		{
			name: "windows file keeps its drive letter",
			seed: mcpclient.Event{
				EventID: "seed", ObjectType: "file", ObjectID: `File:C:\Windows\Temp\evilkit-7f3a\payload.exe`,
				Entity: `C:\Windows\Temp\evilkit-7f3a\payload.exe`,
			},
			want:      "c:/windows/temp/evilkit-7f3a/payload.exe",
			realDrive: "c:/windows/temp/evilkit-7f3a/payload.exe",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			queries := scoreShadowDerivedSeedQueries(test.seed)
			if !slices.Contains(queries, test.want) {
				t.Errorf("derived queries = %q, want %q among them", queries, test.want)
			}
			for _, query := range queries {
				if driveLetterPivot.MatchString(query) && query != test.realDrive {
					t.Errorf("derived query %q starts with a drive letter that is not in the seed", query)
				}
			}
		})
	}
}

func TestScoreShadowHarvestUsesAlternativeSeedsToFillQuota(t *testing.T) {
	seeds := []mcpclient.Event{
		{EventID: "seed-a", ObjectID: "seed-a", ObjectType: "process", Score: 80, RawObject: `{"marker":"family"}`},
		{EventID: "seed-b", ObjectID: "seed-b", ObjectType: "process", Score: 70, RawObject: `{"marker":"family"}`},
	}
	details := map[string]mcpclient.Event{
		"child-a": {EventID: "child-a", ObjectID: "object-a", ObjectType: "file", Title: "family artifact a", Score: 0, RawObject: `{"marker":"family","path":"/case/a/artifact-a.bin"}`},
		"child-b": {EventID: "child-b", ObjectID: "object-b", ObjectType: "registry value", Title: "family artifact b", Score: 0, RawObject: `{"marker":"family","path":"/case/b/artifact-b.bin"}`},
	}
	client := &scoreShadowForensicClient{
		events: details,
		searchResultsByQuery: map[string][]mcpclient.Event{
			"family": {
				{EventID: "child-a", ObjectID: "object-a", ObjectType: "file", Title: "family artifact a", Score: 0},
				{EventID: "child-b", ObjectID: "object-b", ObjectType: "registry value", Title: "family artifact b", Score: 0},
			},
		},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.MaxChildrenPerSeed = 1
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 100, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{{
			ID: "family", Quota: 2, Queries: []string{"family"}, MatchTerms: []string{"family"}, SeedTerms: []string{"family"},
		}},
	}

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), seeds)
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(selected) != 2 {
		t.Fatalf("selected = %#v, want two candidates after seed-cap refill", selected)
	}
	if selected[0].Seed.EventID == selected[1].Seed.EventID {
		t.Fatalf("both candidates consumed the same one-child seed: %#v", selected)
	}
}

func TestScoreShadowHarvestDeduplicatesObjectsAcrossFamiliesAndRefills(t *testing.T) {
	seed := mcpclient.Event{EventID: "seed", ObjectID: "seed", ObjectType: "process", Score: 80, RawObject: `{"marker":"seed"}`}
	details := map[string]mcpclient.Event{
		"first-row":  {EventID: "first-row", ObjectID: "shared-object", ObjectType: "file", Title: "alpha", Score: 0, RawObject: `{"marker":"alpha beta"}`},
		"second-row": {EventID: "second-row", ObjectID: "shared-object", ObjectType: "file", Title: "beta", Score: 0, RawObject: `{"marker":"alpha beta"}`},
		"refill":     {EventID: "refill", ObjectID: "unique-object", ObjectType: "registry value", Title: "beta", Score: 0, RawObject: `{"marker":"beta"}`},
	}
	client := &scoreShadowForensicClient{
		events: details,
		searchResultsByQuery: map[string][]mcpclient.Event{
			"alpha": {{EventID: "first-row", ObjectID: "shared-object", ObjectType: "file", Title: "alpha", Score: 0}},
			"beta": {
				{EventID: "second-row", ObjectID: "shared-object", ObjectType: "file", Title: "beta", Score: 0},
				{EventID: "refill", ObjectID: "unique-object", ObjectType: "registry value", Title: "beta", Score: 0},
			},
		},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 100, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{
			{ID: "alpha", Quota: 1, Queries: []string{"alpha"}, MatchTerms: []string{"alpha"}},
			{ID: "beta", Quota: 1, Queries: []string{"beta"}, MatchTerms: []string{"beta"}},
		},
	}

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{seed})
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	if len(selected) != 2 || selected[0].Event.EventID != "first-row" || selected[1].Event.EventID != "refill" {
		t.Fatalf("selected = %#v, want shared object once and beta refill", selected)
	}
}

func TestScoreShadowHarvestKeepsSamePathOnDifferentHosts(t *testing.T) {
	// Audit-trail ObjectIDs are host-less paths: the same dropped file on two
	// hosts shares one ObjectID but is a separate candidate for each host's seed.
	file := func(eventID, hostname, scanID, path string, score float64) mcpclient.Event {
		return mcpclient.Event{
			EventID: eventID, ObjectID: "File:" + path, ObjectType: "file", Title: path, Entity: path,
			Hostname: hostname, ScanID: scanID, Score: score,
			RawObject: `{"type":"file","path":"` + path + `"}`,
		}
	}
	compact := func(event mcpclient.Event) mcpclient.Event {
		event.RawObject = ""
		return event
	}
	seeds := []mcpclient.Event{
		file("seed-a", "HOST-A", "scan-a", "/mnt/wp2shell/seed.exe", 80),
		file("seed-b", "HOST-B", "scan-b", "/mnt/wp2shell/seed2.exe", 80),
	}
	childA := file("child-a", "HOST-A", "scan-a", "/mnt/wp2shell/anydesk-payload.exe", 0)
	childB := file("child-b", "HOST-B", "scan-b", "/mnt/wp2shell/anydesk-payload.exe", 0)
	client := &scoreShadowForensicClient{
		events: map[string]mcpclient.Event{"child-a": childA, "child-b": childB},
		searchResultsByQuery: map[string][]mcpclient.Event{
			"anydesk": {compact(childA), compact(childB)},
		},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 10, MaxPagesPerQuery: 2,
		Families: []scenario.ScoreShadowCandidateFamily{{
			ID: "payload", Quota: 4, Queries: []string{"anydesk"}, MatchTerms: []string{"anydesk"}, SeedTerms: []string{"wp2shell"},
		}},
	}

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), seeds)
	if err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	seedByChild := make(map[string]string, len(selected))
	for _, candidate := range selected {
		seedByChild[candidate.Event.EventID] = candidate.Seed.EventID
	}
	want := map[string]string{"child-a": "seed-a", "child-b": "seed-b"}
	if len(selected) != len(want) || seedByChild["child-a"] != want["child-a"] || seedByChild["child-b"] != want["child-b"] {
		t.Fatalf("selected child -> seed = %v, want %v (same path on each host kept with that host's seed)", seedByChild, want)
	}
}

func TestScoreShadowSearchCacheKeepsLiteralQueriesDistinct(t *testing.T) {
	seed := mcpclient.Event{EventID: "seed", ObjectID: "seed", ObjectType: "process", Score: 80, RawObject: `{"marker":"net user"}`}
	details := map[string]mcpclient.Event{
		"encoded": {EventID: "encoded", ObjectID: "encoded", ObjectType: "log line", Title: "net user", Score: 0, RawObject: `{"line":"net user"}`},
		"literal": {EventID: "literal", ObjectID: "literal", ObjectType: "file", Title: "net user artifact", Score: 0, RawObject: `{"line":"net user"}`},
	}
	client := &scoreShadowForensicClient{
		events: details,
		searchResultsByQuery: map[string][]mcpclient.Event{
			"c=net%20user": {{EventID: "encoded", ObjectID: "encoded", ObjectType: "log line", Title: "net user", Score: 0}},
			"c=net user":   {{EventID: "literal", ObjectID: "literal", ObjectType: "file", Title: "net user artifact", Score: 0}},
		},
	}
	engine := newScoreShadowTestEngine(client)
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 100, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{{
			ID: "discovery", Quota: 2, Queries: []string{"c=net%20user", "c=net user"}, MatchTerms: []string{"net user"}, SeedTerms: []string{"net user"},
		}},
	}

	if _, _, err := engine.harvestScoreShadowCandidates(context.Background(), []mcpclient.Event{seed}); err != nil {
		t.Fatalf("harvestScoreShadowCandidates() error = %v", err)
	}
	seen := map[string]bool{}
	for _, params := range client.searchParams {
		seen[params.Query] = true
	}
	if !seen["c=net%20user"] || !seen["c=net user"] {
		t.Fatalf("search queries = %#v, want both literal backend requests", seen)
	}
}
