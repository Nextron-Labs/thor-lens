package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestInvalidFollowUpIsRejectedAtQueueTime(t *testing.T) {
	valid := llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "valid pivot"}}
	tests := []struct {
		name    string
		request llm.ToolRequest
	}{
		{name: "empty query", request: llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "  "}}},
		{name: "unknown sort order", request: llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{
			"query": "pivot", "sort_by": "relevance",
		}}},
		{name: "max_score below min_score", request: llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{
			"query": "pivot", "min_score": 50, "max_score": 10,
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newPlanValidationClient()
			engine := newPlanValidationEngine(client, &llm.ActionPlan{}, []llm.ToolRequest{tt.request, valid})
			engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "event", Description: "Review event"})

			if err := engine.investigationLoop(context.Background()); err != nil {
				t.Fatal(err)
			}

			progress := engine.state.GetProgress()
			if progress.TotalDiscovered != 2 || progress.Processed != 2 || progress.Failed != 0 || engine.HasIncompleteWork() {
				t.Fatalf("progress = %+v, want the event and the one valid follow-up processed, nothing failed", progress)
			}
			if len(client.searches) != 1 || client.searches[0].Query != "valid pivot" {
				t.Fatalf("searches sent = %+v, want only the valid follow-up", client.searches)
			}
			if !hasThinkingEntry(engine, PhaseSkipping, "Invalid follow-up requests rejected") {
				t.Fatalf("no trace entry for the rejected follow-up: %+v", engine.thinkingLog.GetAll())
			}
		})
	}
}

func TestInvalidQueuedToolRequestIsSkippedWithoutRetry(t *testing.T) {
	client := newPlanValidationClient()
	engine := newPlanValidationEngine(client, &llm.ActionPlan{}, nil)
	engine.state.AddTodo(TodoItem{Type: "query", Description: "Search nothing", Metadata: map[string]interface{}{
		"tool_request": llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": ""}},
	}})

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatal(err)
	}

	progress := engine.state.GetProgress()
	if progress.Skipped != 1 || progress.Failed != 0 || engine.HasIncompleteWork() {
		t.Fatalf("progress = %+v, want the invalid request skipped once, not retried and failed", progress)
	}
	if len(client.searches) != 0 {
		t.Fatalf("searches sent = %+v, want none", client.searches)
	}
}

// newToolReplyServer is an MCP endpoint that answers every tool call with one
// tool error and records the name of each tool called, so the engine sees the
// reply through the real client.
func newToolReplyServer(t *testing.T, text string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var tools []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if request.Method == "tools/call" { // not the client's initialize handshake
			mu.Lock()
			tools = append(tools, request.Params.Name)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"result": map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": text}},
			},
		})
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), tools...)
	}
}

// A follow-up for an event the case does not have cannot succeed on a retry,
// so it is skipped like an invalid request. Any other failed read says
// nothing about the event and is retried, then fails.
func TestFollowUpForUnknownEventIsSkippedWithoutRetry(t *testing.T) {
	const (
		missing   = "ffffffffffffffff"
		notFound  = `{"error":"Event not found","event_id":"ffffffffffffffff"}`
		readError = `{"error":"Failed to load event","event_id":"ffffffffffffffff","details":"database is closed"}`
	)
	tests := []struct {
		name        string
		tool        string
		reply       string
		wantCalls   int
		wantSkipped int
		wantFailed  int
	}{
		{name: "get_event of an unknown event", tool: "get_event", reply: notFound, wantCalls: 1, wantSkipped: 1},
		{name: "get_events_around_time of an unknown event", tool: "get_events_around_time", reply: notFound, wantCalls: 1, wantSkipped: 1},
		{name: "find_related_events of an unknown event", tool: "find_related_events", reply: notFound, wantCalls: 1, wantSkipped: 1},
		{name: "get_log_line_neighborhood of an unknown event", tool: "get_log_line_neighborhood", reply: notFound, wantCalls: 1, wantSkipped: 1},
		{name: "get_event that failed to load", tool: "get_event", reply: readError, wantCalls: maxTodoAttempts, wantFailed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, calledTools := newToolReplyServer(t, tt.reply)
			engine := newPlanValidationEngine(newPlanValidationClient(), &llm.ActionPlan{}, nil)
			engine.mcpClient = mcpclient.NewClient(server.URL)
			engine.state.AddTodo(TodoItem{
				ID: "follow-up", Type: "query", Description: "Follow up on a model-named event", Depth: 1,
				Source: "follow-up:parent", Lineage: Lineage{SeedEventID: "parent", ParentEventID: "parent"},
				Metadata: map[string]interface{}{
					"tool_request": llm.ToolRequest{Tool: tt.tool, Arguments: map[string]interface{}{"event_id": missing}},
				},
			})

			if err := engine.investigationLoop(context.Background()); err != nil {
				t.Fatal(err)
			}

			progress := engine.state.GetProgress()
			if progress.Skipped != tt.wantSkipped || progress.Failed != tt.wantFailed {
				t.Fatalf("progress = %+v, want skipped %d and failed %d", progress, tt.wantSkipped, tt.wantFailed)
			}
			if got := calledTools(); len(got) != tt.wantCalls || got[0] != tt.tool {
				t.Fatalf("tools called = %v, want %s called %d time(s)", got, tt.tool, tt.wantCalls)
			}
			if got := hasThinkingEntry(engine, PhaseSkipping, "Follow-up event not found"); got != (tt.wantSkipped == 1) {
				t.Fatalf("trace entry for the unknown event = %t, want %t: %+v", got, tt.wantSkipped == 1, engine.thinkingLog.GetAll())
			}
		})
	}
}

// The model's numbers reach the engine as encoding/json decodes them, so an
// integer argument may be a float64 or a string, and a structured request
// and a legacy request string may both carry them. The MCP search must get
// the integers and booleans they stand for.
func TestModelNumbersSentAsStringsOrFloatsReachTheSearchAsIntegers(t *testing.T) {
	var analysis llm.Analysis
	if err := json.Unmarshal([]byte(`{"summary":"Suspicious artifact","severity":"high","verdict":"suspicious","confidence":0.9,
		"follow_up_requests":[{"tool":"search_events","arguments":{
			"query":"agent.exe","min_score":"5","max_score":20.0,"limit":"30","sort_by":"score","sort_descending":"true"}}]}`), &analysis); err != nil {
		t.Fatal(err)
	}
	var plan llm.ActionPlan
	if err := json.Unmarshal([]byte(`{"actions":[],"next_steps":["search_events(query='svc.exe', min_score=10, limit=40.0)",
		"search_events(query='loader.dll', limit=40, include_untimed=true)"]}`), &plan); err != nil {
		t.Fatal(err)
	}
	client := newPlanValidationClient()
	engine := newPlanValidationEngine(client, &plan, nil)
	engine.llmClient.(*assessmentVerdictModel).analysis = &analysis
	engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "event", Description: "Review event"})

	if err := engine.investigationLoop(context.Background()); err != nil {
		t.Fatal(err)
	}

	maxScore := 20
	want := []mcpclient.SearchParams{
		{Query: "agent.exe", MinScore: 5, MaxScore: &maxScore, SortBy: "score", SortDescending: true, Limit: 30},
		{Query: "loader.dll", IncludeUntimed: true, SortBy: "timestamp", Limit: 40},
	}
	if len(client.searches) != len(want) {
		t.Fatalf("searches sent = %+v, want %d", client.searches, len(want))
	}
	for index, got := range client.searches {
		// DeepEqual compares the max_score values, not the pointers.
		if !reflect.DeepEqual(got, want[index]) {
			t.Errorf("search %d = %+v, want %+v", index, got, want[index])
		}
	}
	// A fractional number is not an integer: the request is rejected, not
	// rounded.
	if !hasThinkingEntry(engine, PhaseSkipping, "Invalid follow-up requests rejected") {
		t.Fatalf("no trace entry for the request with limit=40.0: %+v", engine.thinkingLog.GetAll())
	}
	if progress := engine.state.GetProgress(); progress.Processed != 3 || progress.Failed != 0 {
		t.Fatalf("progress = %+v, want the event and both searches processed", progress)
	}
}

func TestUnquotedNumericEventIDIsPreserved(t *testing.T) {
	decode := func(t *testing.T, raw string) llm.ToolRequest {
		t.Helper()
		var request llm.ToolRequest
		if err := json.Unmarshal([]byte(raw), &request); err != nil {
			t.Fatal(err)
		}
		return request
	}
	tests := []struct {
		name      string
		plan      llm.ActionPlan
		requests  func(t *testing.T) []llm.ToolRequest
		wantEvent string // empty: the request must not be queued at all
	}{
		{
			name:      "legacy request string with a leading zero",
			plan:      llm.ActionPlan{NextSteps: []string{"get_event(event_id=0123456789012345)"}},
			wantEvent: "0123456789012345",
		},
		{
			name:      "legacy request string without a leading zero",
			plan:      llm.ActionPlan{NextSteps: []string{"get_events_around_time(event_id=1234567890123456, window_minutes=5)"}},
			wantEvent: "1234567890123456",
		},
		{
			name: "structured request with a JSON number",
			requests: func(t *testing.T) []llm.ToolRequest {
				return []llm.ToolRequest{decode(t, `{"tool":"get_event","arguments":{"event_id":1234567890123456}}`)}
			},
			wantEvent: "1234567890123456",
		},
		{
			name: "structured request with a JSON number beyond exact float precision",
			requests: func(t *testing.T) []llm.ToolRequest {
				return []llm.ToolRequest{decode(t, `{"tool":"get_event","arguments":{"event_id":9876543210987654}}`)}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newPlanValidationClient()
			engine := newPlanValidationEngine(client, &llm.ActionPlan{}, nil)
			analysis := &llm.Analysis{Severity: "high"}
			if tt.requests != nil {
				analysis.FollowUpRequests = tt.requests(t)
			}
			parent := &mcpclient.Event{EventID: "PARENT0000000000"}
			engine.queueModelFollowUps(&TodoItem{ID: "parent-todo", EventID: parent.EventID}, parent, analysis, &tt.plan)

			queued := engine.state.PopTodo()
			if tt.wantEvent == "" {
				if queued != nil {
					t.Fatalf("queued %+v, want the inexact event ID rejected", queued.Metadata)
				}
				return
			}
			if queued == nil {
				t.Fatal("follow-up was not queued")
			}
			request, _ := queued.Metadata["tool_request"].(llm.ToolRequest)
			if got := request.Arguments["event_id"]; got != tt.wantEvent {
				t.Fatalf("queued event_id = %#v (%T), want %q", got, got, tt.wantEvent)
			}
			if err := engine.executeQuery(context.Background(), queued); err != nil {
				t.Fatal(err)
			}
			if len(client.requestedEvents) != 1 || client.requestedEvents[0] != tt.wantEvent {
				t.Fatalf("events requested = %q, want only %q", client.requestedEvents, tt.wantEvent)
			}
		})
	}
}
