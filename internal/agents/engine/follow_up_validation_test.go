package engine

import (
	"context"
	"encoding/json"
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
