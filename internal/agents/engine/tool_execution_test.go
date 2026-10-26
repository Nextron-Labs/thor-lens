package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// toolArmClient implements only forensicClient, so every optional MCP
// capability is missing. It records each read call it receives and answers
// with copies of its configured results.
type toolArmClient struct {
	calls  []string
	events []mcpclient.Event
	event  *mcpclient.Event
	err    error
}

func (c *toolArmClient) record(format string, args ...interface{}) {
	c.calls = append(c.calls, fmt.Sprintf(format, args...))
}

func (c *toolArmClient) results() ([]mcpclient.Event, error) {
	return append([]mcpclient.Event(nil), c.events...), c.err
}

func (c *toolArmClient) SearchEvents(_ context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	maxScore := "none"
	if params.MaxScore != nil {
		maxScore = strconv.Itoa(*params.MaxScore)
	}
	c.record("SearchEvents(%s, min=%d, max=%s, untimed=%t, type=%s, from=%s, to=%s, sort=%s, desc=%t, limit=%d)",
		params.Query, params.MinScore, maxScore, params.IncludeUntimed, params.ObjectType,
		params.TimeFrom, params.TimeTo, params.SortBy, params.SortDescending, params.Limit)
	return c.results()
}
func (c *toolArmClient) GetHighScoreEvents(_ context.Context, minScore, limit int) ([]mcpclient.Event, error) {
	c.record("GetHighScoreEvents(%d, %d)", minScore, limit)
	return c.results()
}
func (c *toolArmClient) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	c.record("GetEvent(%s)", eventID)
	return c.event, c.err
}
func (c *toolArmClient) GetEventsAroundTime(_ context.Context, eventID string, window int) ([]mcpclient.Event, error) {
	c.record("GetEventsAroundTime(%s, %d)", eventID, window)
	return c.results()
}
func (c *toolArmClient) FindRelatedEvents(_ context.Context, eventID, relation string, limit int) ([]mcpclient.Event, error) {
	c.record("FindRelatedEvents(%s, %s, %d)", eventID, relation, limit)
	return c.results()
}
func (c *toolArmClient) AddTag(context.Context, string, string, string) error {
	return errors.New("read-only test client")
}
func (c *toolArmClient) AddComment(context.Context, string, string) error {
	return errors.New("read-only test client")
}
func (c *toolArmClient) SetBookmark(context.Context, string, bool) error {
	return errors.New("read-only test client")
}

// capableToolArmClient adds the optional MCP capabilities the tool arms use,
// like the production mcpclient.Client.
type capableToolArmClient struct {
	toolArmClient
	highScore    *mcpclient.HighScoreEventsResult
	neighborhood *mcpclient.LogLineNeighborhoodResult
}

func (c *capableToolArmClient) GetHighScoreEventsUpTo(_ context.Context, minScore, pageSize, limit int) (*mcpclient.HighScoreEventsResult, error) {
	c.record("GetHighScoreEventsUpTo(%d, %d, %d)", minScore, pageSize, limit)
	return c.highScore, c.err
}
func (c *capableToolArmClient) GetEventsAroundTimeWithLimit(_ context.Context, eventID string, window, limit int) ([]mcpclient.Event, error) {
	c.record("GetEventsAroundTimeWithLimit(%s, %d, %d)", eventID, window, limit)
	return c.results()
}
func (c *capableToolArmClient) FindRelatedEventsWithWindow(_ context.Context, eventID string, window, limit int) ([]mcpclient.Event, error) {
	c.record("FindRelatedEventsWithWindow(%s, %d, %d)", eventID, window, limit)
	return c.results()
}
func (c *capableToolArmClient) GetLogLineNeighborhood(_ context.Context, eventID string, radius, limit int) (*mcpclient.LogLineNeighborhoodResult, error) {
	c.record("GetLogLineNeighborhood(%s, %d, %d)", eventID, radius, limit)
	return c.neighborhood, c.err
}
func (c *capableToolArmClient) GetCaseInfo(context.Context) (*mcpclient.CaseInfo, error) {
	c.record("GetCaseInfo()")
	return &mcpclient.CaseInfo{CaseName: "case"}, c.err
}

// toolOutcome is everything executeToolRequest reports for one request.
type toolOutcome struct {
	events    []mcpclient.Event
	mcpCalls  int
	seedQuery bool
	err       error
}

func executeTool(engine *Engine, request llm.ToolRequest, todo *TodoItem) toolOutcome {
	result, err := engine.executeToolRequest(context.Background(), request, todo)
	return toolOutcome{events: result.Events, mcpCalls: result.MCPCalls, seedQuery: result.SeedQuery, err: err}
}

func eventIDs(events []mcpclient.Event) []string {
	var ids []string
	for _, event := range events {
		ids = append(ids, event.EventID)
	}
	return ids
}

type toolArgs = map[string]interface{}

// TestExecuteToolRequestArms pins every arm of executeToolRequest: the MCP
// call it makes, the clamping of its arguments, the score ceiling, the call
// count, whether the results are seeds, and what it returns on failure.
func TestExecuteToolRequestArms(t *testing.T) {
	scored := []mcpclient.Event{{EventID: "low", Score: 10}, {EventID: "mid", Score: 40}, {EventID: "high", Score: 80}}
	failure := errors.New("mcp unavailable")
	plainTodo := &TodoItem{ID: "todo", EventID: "e1"}
	seedTodo := &TodoItem{ID: "todo", EventID: "e1", Lineage: Lineage{SeedEventID: "seed"}}
	missionTodo := &TodoItem{ID: "todo", Source: "mission"}

	tests := []struct {
		name         string
		shadow       bool // the scenario runs in score-shadow mode
		capable      bool // the client has every optional capability
		events       []mcpclient.Event
		event        *mcpclient.Event
		highScore    *mcpclient.HighScoreEventsResult
		neighborhood *mcpclient.LogLineNeighborhoodResult
		err          error
		request      llm.ToolRequest
		todo         *TodoItem

		wantEvents []string
		wantCalls  int
		wantSeed   bool
		wantErr    string
		wantMCP    []string
		wantArgs   toolArgs // the request arguments after execution, when set
		wantTrace  string   // the expected seed-cap trace summary, when set
	}{
		// get_high_score_events
		{name: "seeds from a client without paging", events: scored,
			request: llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 50, "limit": 20}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantSeed: true, wantMCP: []string{"GetHighScoreEvents(50, 500)"}},
		{name: "seeds from a failing client without paging", err: failure,
			request: llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{}}, todo: plainTodo,
			wantCalls: 1, wantSeed: true, wantErr: failure.Error(), wantMCP: []string{"GetHighScoreEvents(70, 500)"}},
		{name: "seeds page with a clamped threshold and page size", capable: true,
			highScore: &mcpclient.HighScoreEventsResult{Events: scored[:2], Pages: 3},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 150, "limit": 500}}, todo: plainTodo,
			wantEvents: []string{"low", "mid"}, wantCalls: 3, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(100, 100, 500)"}},
		{name: "seeds page at the default size whatever the limit", capable: true,
			highScore: &mcpclient.HighScoreEventsResult{Events: scored, Pages: 1},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 70, "limit": 20}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(70, 100, 500)"}},
		{name: "capped seed retrieval is traced", capable: true,
			highScore: &mcpclient.HighScoreEventsResult{Events: scored, HasMore: true, Pages: 5},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 70}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 5, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(70, 100, 500)"},
			wantTrace: "Seed retrieval capped at 3 events"},
		{name: "score-shadow mission seeds use the configured threshold", shadow: true, capable: true,
			highScore: &mcpclient.HighScoreEventsResult{Events: scored},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 90}}, todo: missionTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(60, 100, 500)"}},
		{name: "score-shadow seeds without a todo use the configured threshold", shadow: true, capable: true,
			highScore: &mcpclient.HighScoreEventsResult{},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 90}},
			wantCalls: 1, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(60, 100, 500)"}},
		{name: "score-shadow follow-up seeds keep their threshold", shadow: true, capable: true,
			highScore: &mcpclient.HighScoreEventsResult{Pages: 1},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{"min_score": 90}}, todo: seedTodo,
			wantCalls: 1, wantSeed: true, wantMCP: []string{"GetHighScoreEventsUpTo(90, 100, 500)"}},
		{name: "seed failure with a partial result", capable: true, err: failure,
			highScore: &mcpclient.HighScoreEventsResult{Events: scored[:1], Pages: 2},
			request:   llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{}}, todo: plainTodo,
			wantEvents: []string{"low"}, wantCalls: 2, wantSeed: true, wantErr: failure.Error(), wantMCP: []string{"GetHighScoreEventsUpTo(70, 100, 500)"}},
		{name: "seed failure without a result", capable: true, err: failure,
			request: llm.ToolRequest{Tool: "get_high_score_events", Arguments: toolArgs{}}, todo: plainTodo,
			wantCalls: 1, wantSeed: true, wantErr: failure.Error(), wantMCP: []string{"GetHighScoreEventsUpTo(70, 100, 500)"}},

		// search_events
		{name: "search passes every argument", events: scored,
			request: llm.ToolRequest{Tool: "search_events", Arguments: toolArgs{
				"query": "cmd.exe", "min_score": 30, "include_untimed": true, "object_type": "file",
				"from": "2026-01-01", "to": "2026-01-02", "sort_by": "Score", "sort_descending": true, "limit": 500,
			}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1,
			wantMCP: []string{"SearchEvents(cmd.exe, min=30, max=none, untimed=true, type=file, from=2026-01-01, to=2026-01-02, sort=score, desc=true, limit=100)"}},
		{name: "search applies an explicit ceiling", events: scored,
			request: llm.ToolRequest{Tool: "search_events", Arguments: toolArgs{"query": "cmd.exe", "max_score": 40, "limit": 10}}, todo: plainTodo,
			wantEvents: []string{"low", "mid"}, wantCalls: 1,
			wantMCP:  []string{"SearchEvents(cmd.exe, min=0, max=40, untimed=false, type=, from=, to=, sort=timestamp, desc=false, limit=10)"},
			wantArgs: toolArgs{"query": "cmd.exe", "max_score": 40, "limit": 10}},
		{name: "score-shadow search defaults to the child ceiling and untimed evidence", shadow: true, events: scored,
			request: llm.ToolRequest{Tool: "search_events", Arguments: toolArgs{"query": "cmd.exe"}}, todo: seedTodo,
			wantEvents: []string{"low"}, wantCalls: 1,
			wantMCP:  []string{"SearchEvents(cmd.exe, min=0, max=20, untimed=true, type=, from=, to=, sort=timestamp, desc=false, limit=50)"},
			wantArgs: toolArgs{"query": "cmd.exe"}},
		{name: "invalid search makes no call",
			request: llm.ToolRequest{Tool: "search_events", Arguments: toolArgs{"query": "  "}}, todo: plainTodo,
			wantErr: "search_events requires a non-empty query"},
		{name: "search failure keeps the filtered partial result", events: scored, err: failure,
			request: llm.ToolRequest{Tool: "search_events", Arguments: toolArgs{"query": "x", "max_score": 40}}, todo: plainTodo,
			wantEvents: []string{"low", "mid"}, wantCalls: 1, wantErr: failure.Error(),
			wantMCP: []string{"SearchEvents(x, min=0, max=40, untimed=false, type=, from=, to=, sort=timestamp, desc=false, limit=50)"}},

		// get_event
		{name: "event found", event: &mcpclient.Event{EventID: "e1", Score: 90},
			request: llm.ToolRequest{Tool: "get_event", Arguments: toolArgs{"event_id": "e1"}}, todo: seedTodo,
			wantEvents: []string{"e1"}, wantCalls: 1, wantMCP: []string{"GetEvent(e1)"}},
		{name: "event missing",
			request: llm.ToolRequest{Tool: "get_event", Arguments: toolArgs{"event_id": "e1"}}, todo: plainTodo,
			wantCalls: 1, wantMCP: []string{"GetEvent(e1)"}},
		{name: "event lookup failure", err: failure,
			request: llm.ToolRequest{Tool: "get_event", Arguments: toolArgs{"event_id": "e1"}}, todo: plainTodo,
			wantCalls: 1, wantErr: failure.Error(), wantMCP: []string{"GetEvent(e1)"}},

		// get_events_around_time
		{name: "around time clamps the window and limit", capable: true, events: scored,
			request: llm.ToolRequest{Tool: "get_events_around_time", Arguments: toolArgs{"event_id": "e1", "window_minutes": 500, "limit": 500}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"GetEventsAroundTimeWithLimit(e1, 60, 100)"},
			wantArgs: toolArgs{"event_id": "e1", "window_minutes": 500, "limit": 500}},
		{name: "around time on a client without limits", events: scored,
			request: llm.ToolRequest{Tool: "get_events_around_time", Arguments: toolArgs{"event_id": "e1", "window_minutes": 0}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"GetEventsAroundTime(e1, 1)"}},
		{name: "around time clamps an explicit ceiling", capable: true, events: scored,
			request: llm.ToolRequest{Tool: "get_events_around_time", Arguments: toolArgs{"event_id": "e1", "max_score": 150}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"GetEventsAroundTimeWithLimit(e1, 5, 50)"},
			wantArgs: toolArgs{"event_id": "e1", "max_score": 100}},
		{name: "score-shadow around time writes the child ceiling into the request", shadow: true, capable: true, events: scored,
			request: llm.ToolRequest{Tool: "get_events_around_time", Arguments: toolArgs{"event_id": "e1"}}, todo: seedTodo,
			wantEvents: []string{"low"}, wantCalls: 1, wantMCP: []string{"GetEventsAroundTimeWithLimit(e1, 5, 50)"},
			wantArgs: toolArgs{"event_id": "e1", "max_score": 20}},
		{name: "score-shadow around time without arguments", shadow: true, capable: true, events: scored,
			request: llm.ToolRequest{Tool: "get_events_around_time"}, todo: seedTodo,
			wantEvents: []string{"low"}, wantCalls: 1, wantMCP: []string{"GetEventsAroundTimeWithLimit(, 5, 50)"}},
		{name: "around time failure keeps the filtered partial result", capable: true, events: scored, err: failure,
			request: llm.ToolRequest{Tool: "get_events_around_time", Arguments: toolArgs{"event_id": "e1", "max_score": 40}}, todo: plainTodo,
			wantEvents: []string{"low", "mid"}, wantCalls: 1, wantErr: failure.Error(), wantMCP: []string{"GetEventsAroundTimeWithLimit(e1, 5, 50)"}},

		// find_related_events
		{name: "related keeps the requested window", capable: true, events: scored,
			request: llm.ToolRequest{Tool: "find_related_events", Arguments: toolArgs{"event_id": "e1", "time_window_minutes": 15, "limit": 30}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"FindRelatedEventsWithWindow(e1, 15, 30)"}},
		{name: "related clamps the window", capable: true, events: scored,
			request: llm.ToolRequest{Tool: "find_related_events", Arguments: toolArgs{"event_id": "e1", "time_window_minutes": 0}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"FindRelatedEventsWithWindow(e1, 1, 50)"}},
		{name: "related on a client without windows uses the time relation", events: scored,
			request: llm.ToolRequest{Tool: "find_related_events", Arguments: toolArgs{"event_id": "e1", "time_window_minutes": 15, "limit": 30, "max_score": 40}}, todo: plainTodo,
			wantEvents: []string{"low", "mid"}, wantCalls: 1, wantMCP: []string{"FindRelatedEvents(e1, time, 30)"},
			wantArgs: toolArgs{"event_id": "e1", "time_window_minutes": 15, "limit": 30, "max_score": 40}},
		{name: "score-shadow related writes the child ceiling into the request", shadow: true, capable: true, events: scored,
			request: llm.ToolRequest{Tool: "find_related_events", Arguments: toolArgs{"event_id": "e1"}}, todo: seedTodo,
			wantEvents: []string{"low"}, wantCalls: 1, wantMCP: []string{"FindRelatedEventsWithWindow(e1, 60, 50)"},
			wantArgs: toolArgs{"event_id": "e1", "max_score": 20}},
		{name: "related failure", capable: true, events: scored, err: failure,
			request: llm.ToolRequest{Tool: "find_related_events", Arguments: toolArgs{"event_id": "e1"}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantErr: failure.Error(), wantMCP: []string{"FindRelatedEventsWithWindow(e1, 60, 50)"}},

		// get_log_line_neighborhood
		{name: "neighborhood needs the capability",
			request: llm.ToolRequest{Tool: "get_log_line_neighborhood", Arguments: toolArgs{"event_id": "e1"}}, todo: plainTodo,
			wantErr: "get_log_line_neighborhood is unavailable from this MCP client"},
		{name: "neighborhood clamps the radius", capable: true,
			neighborhood: &mcpclient.LogLineNeighborhoodResult{Events: scored},
			request:      llm.ToolRequest{Tool: "get_log_line_neighborhood", Arguments: toolArgs{"event_id": "e1", "radius": 500, "limit": 5}}, todo: plainTodo,
			wantEvents: []string{"low", "mid", "high"}, wantCalls: 1, wantMCP: []string{"GetLogLineNeighborhood(e1, 100, 5)"}},
		{name: "neighborhood applies an explicit ceiling", capable: true,
			neighborhood: &mcpclient.LogLineNeighborhoodResult{Events: scored},
			request:      llm.ToolRequest{Tool: "get_log_line_neighborhood", Arguments: toolArgs{"event_id": "e1", "radius": 0, "max_score": 10}}, todo: plainTodo,
			wantEvents: []string{"low"}, wantCalls: 1, wantMCP: []string{"GetLogLineNeighborhood(e1, 1, 50)"},
			wantArgs: toolArgs{"event_id": "e1", "radius": 0, "max_score": 10}},
		{name: "neighborhood failure without a result", capable: true, err: failure,
			request: llm.ToolRequest{Tool: "get_log_line_neighborhood", Arguments: toolArgs{"event_id": "e1"}}, todo: plainTodo,
			wantCalls: 1, wantErr: failure.Error(), wantMCP: []string{"GetLogLineNeighborhood(e1, 10, 50)"}},

		// get_case_info
		{name: "case info needs the capability",
			request: llm.ToolRequest{Tool: "get_case_info", Arguments: toolArgs{}}, todo: plainTodo,
			wantErr: "get_case_info is unavailable from this MCP client"},
		{name: "case info returns no events", capable: true,
			request: llm.ToolRequest{Tool: "get_case_info", Arguments: toolArgs{}}, todo: plainTodo,
			wantCalls: 1, wantMCP: []string{"GetCaseInfo()"}},
		{name: "case info failure", capable: true, err: failure,
			request: llm.ToolRequest{Tool: "get_case_info", Arguments: toolArgs{}}, todo: plainTodo,
			wantCalls: 1, wantErr: failure.Error(), wantMCP: []string{"GetCaseInfo()"}},

		// anything else
		{name: "tool outside the allow-list makes no call",
			request: llm.ToolRequest{Tool: "add_tag", Arguments: toolArgs{"event_id": "e1", "tag": "malicious"}}, todo: plainTodo,
			wantErr: `tool "add_tag" is not allow-listed`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := toolArmClient{events: tt.events, event: tt.event, err: tt.err}
			var client forensicClient = &base
			recorded := &base
			if tt.capable {
				capable := &capableToolArmClient{toolArmClient: base, highScore: tt.highScore, neighborhood: tt.neighborhood}
				client, recorded = capable, &capable.toolArmClient
			}
			engine := &Engine{mcpClient: client, thinkingLog: NewThinkingLog(false)}
			if tt.shadow {
				engine.scenario = &scenario.Scenario{ScoreShadow: &scenario.ScoreShadowConfig{
					SeedMinScore: 60, ChildMaxScore: 20, MaxChildrenPerSeed: 5,
				}}
			}

			got := executeTool(engine, tt.request, tt.todo)

			if gotErr := fmt.Sprint(got.err); (got.err == nil) != (tt.wantErr == "") || got.err != nil && gotErr != tt.wantErr {
				t.Fatalf("error = %v, want %q", got.err, tt.wantErr)
			}
			if ids := eventIDs(got.events); !slices.Equal(ids, tt.wantEvents) {
				t.Errorf("events = %v, want %v", ids, tt.wantEvents)
			}
			if got.mcpCalls != tt.wantCalls {
				t.Errorf("MCP calls = %d, want %d", got.mcpCalls, tt.wantCalls)
			}
			if got.seedQuery != tt.wantSeed {
				t.Errorf("seed query = %t, want %t", got.seedQuery, tt.wantSeed)
			}
			if !slices.Equal(recorded.calls, tt.wantMCP) {
				t.Errorf("MCP requests = %q, want %q", recorded.calls, tt.wantMCP)
			}
			if tt.wantArgs != nil && !reflect.DeepEqual(tt.request.Arguments, tt.wantArgs) {
				t.Errorf("request arguments after execution = %#v, want %#v", tt.request.Arguments, tt.wantArgs)
			}
			wantTrace := tt.wantTrace
			if wantTrace == "" {
				wantTrace = "Seed retrieval capped"
			}
			if hasThinkingEntry(engine, PhaseQuerying, wantTrace) != (tt.wantTrace != "") {
				t.Errorf("trace = %+v, want seed-cap entry %q", engine.thinkingLog.GetAll(), tt.wantTrace)
			}
		})
	}
}
