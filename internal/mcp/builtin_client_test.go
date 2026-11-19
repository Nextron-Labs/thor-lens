package mcp

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

type argumentFixture struct {
	handler  *Handler
	evil     string // file, score 80
	backdoor string // file under System32, score 90
	line     string // untimed log line with an origin reference
}

// newArgumentFixture imports three files and three untimed log lines from one
// origin, tags evil.exe "a" and backdoor.dll "a" and "b", and saves the
// exclusion filter "System32".
func newArgumentFixture(t *testing.T) argumentFixture {
	t.Helper()
	origin := `[{"target_id":"File:C:\\logs\\app.log","relation_name":"origin"}]`
	lines := []string{
		`{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`,
		`{"id":"file:C:\\Windows\\System32\\backdoor.dll","object":{"type":"file","path":"C:\\Windows\\System32\\backdoor.dll"},"timestamps":{"MODIFIED":"2026-01-08T14:06:07Z"},"reasons":[{"signature":{"score":90}}],"references":null}`,
		`{"id":"file:C:\\Windows\\System32\\calc.exe","object":{"type":"file","path":"C:\\Windows\\System32\\calc.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:07:07Z"},"reasons":null,"references":null}`,
		`{"id":"line-1","object":{"type":"log line","line_index":1,"line":"first"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-2","object":{"type":"log line","line_index":2,"line":"second"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-30","object":{"type":"log line","line_index":30,"line":"far"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	fixture := argumentFixture{
		handler:  handler,
		evil:     eventIDForObject(t, handler, `file:C:\Temp\evil.exe`),
		backdoor: eventIDForObject(t, handler, `file:C:\Windows\System32\backdoor.dll`),
		line:     eventIDForObject(t, handler, "line-1"),
	}
	for _, tag := range []struct{ eventID, name string }{
		{fixture.evil, "a"}, {fixture.backdoor, "a"}, {fixture.backdoor, "b"},
	} {
		if err := handler.annotations.AddTag(tag.eventID, tag.name, storage.AnnotationCategoryAgent); err != nil {
			t.Fatal(err)
		}
	}
	if added := dispatchTool(t, handler, "add_exclusion_filter", map[string]any{"pattern": "System32", "filter_type": "entity", "confirm": true}); added.IsError || added.RPCError != "" || added.Err != nil {
		t.Fatalf("add_exclusion_filter = %+v", added)
	}
	return fixture
}

// The agent worker and the agents CLI reach the server only through
// mcpclient. Every call it can make must pass the server's argument checks.
func TestBuiltInMCPClientCallsAreAccepted(t *testing.T) {
	fixture := newArgumentFixture(t)
	endpoint := httptest.NewServer(fixture.handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)
	ctx := t.Context()

	check := func(call string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", call, err)
		}
	}
	_, err := client.GetCaseInfo(ctx)
	check("GetCaseInfo", err)
	maxScore := 95
	page, err := client.SearchEventsPage(ctx, mcpclient.SearchParams{
		Query: "exe", MinScore: 1, MaxScore: &maxScore, IncludeUntimed: true, ObjectType: "file",
		TimeFrom: "2026-01-08T00:00:00Z", TimeTo: "2026-01-09T00:00:00Z", SortBy: "discovery", SortDescending: true,
		Limit: 1, Offset: 0,
	})
	check("SearchEventsPage", err)
	if page != nil {
		_, err = client.SearchEvents(ctx, mcpclient.SearchParams{
			Query: "exe", DataVersion: page.DataVersion, ExclusionVersion: page.ExclusionVersion, Limit: 1, Offset: 1,
		})
		check("SearchEvents next page", err)
	}
	_, err = client.GetHighScoreEvents(ctx, 50, 0)
	check("GetHighScoreEvents default limit", err)
	_, err = client.GetHighScoreEventsUpTo(ctx, 50, 1, 2)
	check("GetHighScoreEventsUpTo", err)
	_, err = client.GetEvent(ctx, fixture.evil)
	check("GetEvent", err)
	_, err = client.GetEventsAroundTime(ctx, fixture.evil, 30)
	check("GetEventsAroundTime", err)
	_, err = client.GetEventsAroundTimeWithLimit(ctx, fixture.evil, 5, 10)
	check("GetEventsAroundTimeWithLimit", err)
	_, err = client.FindRelatedEvents(ctx, fixture.evil, "time", 10)
	check("FindRelatedEvents time", err)
	_, err = client.FindRelatedEvents(ctx, fixture.evil, "entity", 0)
	check("FindRelatedEvents entity default limit", err)
	_, err = client.FindRelatedEventsWithWindow(ctx, fixture.evil, 5, 10)
	check("FindRelatedEventsWithWindow", err)
	_, err = client.GetLogLineNeighborhood(ctx, fixture.line, 20, 0)
	check("GetLogLineNeighborhood default limit", err)

	client.SetAnnotationProvenance(mcpclient.AnnotationProvenance{
		RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: fixture.backdoor, ParentEventID: fixture.backdoor,
		Relationship: "same directory", RelationType: "same_entity", EvidenceEventIDs: []string{fixture.evil, fixture.backdoor},
		CandidateFamily: "payload", Severity: "high", Disposition: "suspicious", Reason: "verified",
	})
	check("AddTag", client.AddTag(ctx, fixture.evil, "client-tag", storage.AnnotationCategoryAgent))
	check("AddComment", client.AddComment(ctx, fixture.evil, "client comment"))
	check("SetBookmark true", client.SetBookmark(ctx, fixture.evil, true))
	check("SetBookmark false", client.SetBookmark(ctx, fixture.evil, false))
	if annotations, err := fixture.handler.annotations.GetEventAnnotations(fixture.evil); err != nil || len(annotations.Bookmarks) != 0 {
		t.Errorf("after SetBookmark(false) annotations = %#v, err = %v; want the agent bookmark removed", annotations, err)
	}
	check("ApplyAgentAnnotationBundle", client.ApplyAgentAnnotationBundle(ctx, fixture.evil, []string{"bundle-tag"},
		"same directory as the seed", true, "score shadow", mcpclient.AnnotationProvenance{
			RunID: "run-2", ScenarioID: "score-shadow-correlation", SeedEventID: fixture.backdoor, ParentEventID: fixture.backdoor,
			Relationship: "same source log", RelationType: "same_source_log", EvidenceEventIDs: []string{fixture.evil, fixture.backdoor},
			CandidateFamily: "apache-webshell", Severity: "high", Disposition: "suspicious",
			GateVersion: storage.AnnotationGateScoreShadowV1, Reason: "verified",
		}))
}

// The client keeps what the server reports about a neighborhood that the
// limit cut, so a caller can tell it from a complete one.
func TestBuiltInMCPClientReportsTruncatedNeighborhoods(t *testing.T) {
	handler := newContractHandlerFromContent(t, strings.Join(largeRowAuditTrailLines(5, 8), "\n")+"\n", "")
	pivot := eventIDForObject(t, handler, "file:"+largeRowPath(2, 8))
	endpoint := httptest.NewServer(handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)

	around, err := client.GetEventsAroundTimeResult(t.Context(), pivot, 5, 2)
	if err != nil {
		t.Fatalf("GetEventsAroundTimeResult() error = %v", err)
	}
	if len(around.Events) != 2 || around.Total != 5 || !around.HasMore {
		t.Errorf("around time, limit 2 of 5 events: %d events, total %d, has_more %t", len(around.Events), around.Total, around.HasMore)
	}

	related, err := client.FindRelatedEventsResult(t.Context(), pivot, 5, 1, 0)
	if err != nil {
		t.Fatalf("FindRelatedEventsResult() error = %v", err)
	}
	if len(related.Events) != 1 || len(related.TemporalMatches.Events) != 1 || !related.TemporalMatches.HasMore {
		t.Errorf("related events, limit 1 of 4 temporal matches: %d events, temporal %+v", len(related.Events), related.TemporalMatches)
	}
	if related.Scope.Mode == "" || related.Scope.EntityMatches == "" || related.Scope.TemporalMatches == "" {
		t.Errorf("related events scope = %+v, want the server's scope", related.Scope)
	}
}

// A population_triage scenario counts its findings across hosts with
// count_conditions. The worker's client sends what the tool takes and reads
// what it answers: one count per condition, in order, and the hosts they are
// read against.
func TestBuiltInMCPClientCountsConditionsAcrossHosts(t *testing.T) {
	handler := newRemoteToolHandler(t)
	endpoint := httptest.NewServer(handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)

	counts, err := client.CountConditions(t.Context(), []mcpclient.PopulationCondition{
		{Exact: map[string]string{"object_type": "file", "entity": `C:\Program Files\TeamViewer\TeamViewer_Service.exe`}},
		{Exact: map[string]string{"object_type": "File", "entity": `c:\windows\temp\teamviewer_service.exe`}},
		{Exact: map[string]string{"object_type": "file", "entity": `C:\no\such\file.exe`}},
	})
	if err != nil {
		t.Fatalf("CountConditions() error = %v", err)
	}
	if len(counts.Conditions) != 3 || counts.PopulationContext.ObservedHosts != 10 {
		t.Fatalf("counts = %+v, want three counts over ten observed hosts", counts)
	}
	for index, want := range [][2]int64{{9, 9}, {1, 1}, {0, 0}} {
		matches := counts.Conditions[index].Matches
		if counts.Conditions[index].Index != index || matches.SourceRecords != want[0] || matches.AffectedHosts != want[1] {
			t.Errorf("conditions[%d] = %+v, want %d source records on %d hosts", index, counts.Conditions[index], want[0], want[1])
		}
	}
	if max := counts.Conditions[1].Matches.MaxScore; max != 65 {
		t.Errorf("max score of the outlier = %v, want 65", max)
	}

	if _, err := client.CountConditions(t.Context(), nil); err == nil {
		t.Error("CountConditions accepted no condition")
	}
	if _, err := client.CountConditions(t.Context(), make([]mcpclient.PopulationCondition, mcpclient.MaxCountedConditions+1)); err == nil {
		t.Error("CountConditions accepted more conditions than the tool takes")
	}
	if mcpclient.MaxCountedConditions != maxCountedConditions {
		t.Errorf("the client batches %d conditions, the tool takes %d", mcpclient.MaxCountedConditions, maxCountedConditions)
	}
}
