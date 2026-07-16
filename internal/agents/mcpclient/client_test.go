package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestSearchEventsUsesCurrentToolParameterNames(t *testing.T) {
	var receivedArgs map[string]interface{}

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "search_events" {
			t.Fatalf("tool name = %q, want search_events", req.Params.Name)
		}
		receivedArgs = req.Params.Arguments
		return `{"events":[]}`
	})
	defer server.Close()

	client := NewClient(server.URL + "/sse")
	_, err := client.SearchEvents(context.Background(), SearchParams{
		Query:      "evil.exe",
		MinScore:   70,
		ObjectType: "file",
		TimeFrom:   "2026-01-08T14:00:00Z",
		TimeTo:     "2026-01-08T15:00:00Z",
		Limit:      25,
	})
	if err != nil {
		t.Fatalf("SearchEvents() error = %v", err)
	}

	if receivedArgs["from"] != "2026-01-08T14:00:00Z" {
		t.Fatalf("from arg = %#v, want current from parameter", receivedArgs["from"])
	}
	if receivedArgs["to"] != "2026-01-08T15:00:00Z" {
		t.Fatalf("to arg = %#v, want current to parameter", receivedArgs["to"])
	}
	if _, ok := receivedArgs["time_from"]; ok {
		t.Fatal("SearchEvents() sent deprecated time_from argument")
	}
	if _, ok := receivedArgs["time_to"]; ok {
		t.Fatal("SearchEvents() sent deprecated time_to argument")
	}
}

func TestFindRelatedEventsParsesNestedMatches(t *testing.T) {
	var receivedArgs map[string]interface{}

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "find_related_events" {
			t.Fatalf("tool name = %q, want find_related_events", req.Params.Name)
		}
		receivedArgs = req.Params.Arguments
		return `{
			"entity_matches": {
				"events": [
					{"event_id":"event-a","title":"A","score":80},
					{"event_id":"event-b","title":"B","score":70}
				]
			},
			"temporal_matches": {
				"events": [
					{"event_id":"event-b","title":"B duplicate","score":70},
					{"event_id":"event-c","title":"C","score":60}
				]
			},
			"total_related": 3
		}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	events, err := client.FindRelatedEvents(context.Background(), "source-event", "time", 10)
	if err != nil {
		t.Fatalf("FindRelatedEvents() error = %v", err)
	}

	if receivedArgs["event_id"] != "source-event" {
		t.Fatalf("event_id arg = %#v, want source-event", receivedArgs["event_id"])
	}
	if _, ok := receivedArgs["method"]; ok {
		t.Fatal("FindRelatedEvents() sent unsupported method argument")
	}
	if receivedArgs["time_window_minutes"] != float64(60) {
		t.Fatalf("time_window_minutes arg = %#v, want 60", receivedArgs["time_window_minutes"])
	}
	if len(events) != 3 {
		t.Fatalf("FindRelatedEvents() returned %d events, want 3", len(events))
	}
	for i, want := range []string{"event-a", "event-b", "event-c"} {
		if events[i].EventID != want {
			t.Fatalf("event %d ID = %q, want %q", i, events[i].EventID, want)
		}
	}
}

func TestCallToolReturnsProtocolToolError(t *testing.T) {
	server := newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: `{"error":"event not found"}`}},
			IsError: true,
		}
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.CallTool(context.Background(), "get_event", nil); err == nil {
		t.Fatal("CallTool() accepted an MCP error result")
	}
}

func TestCallToolRejectsLegacyErrorPayload(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"error":"event not found"}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.CallTool(context.Background(), "get_event", nil); err == nil {
		t.Fatal("CallTool() accepted a legacy error payload")
	}
}

func TestGetEventRejectsEmptySuccessPayload(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.GetEvent(context.Background(), "missing"); err == nil {
		t.Fatal("GetEvent() accepted an empty success payload")
	}
}

func TestGetEventPreservesFractionalScore(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"event_id":"event-1","score":80.5}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	event, err := client.GetEvent(context.Background(), "event-1")
	if err != nil {
		t.Fatalf("GetEvent() error = %v", err)
	}
	if event.Score != 80.5 {
		t.Fatalf("score = %v, want 80.5", event.Score)
	}
}

func TestConcurrentCallToolUsesUniqueRequestIDs(t *testing.T) {
	const callCount = 32
	var mu sync.Mutex
	ids := make(map[uint64]struct{}, callCount)

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		mu.Lock()
		ids[req.ID] = struct{}{}
		mu.Unlock()
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	var wg sync.WaitGroup
	errs := make(chan error, callCount)
	for range callCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.CallTool(context.Background(), "get_case_info", nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("CallTool() error = %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(ids) != callCount {
		t.Fatalf("unique request IDs = %d, want %d", len(ids), callCount)
	}
}

type toolCallRequest struct {
	ID     uint64 `json:"id"`
	Method string `json:"method"`
	Params struct {
		Name      string                 `json:"name"`
		Arguments map[string]interface{} `json:"arguments"`
	} `json:"params"`
}

func newMCPTestServer(t *testing.T, handle func(req toolCallRequest) string) *httptest.Server {
	t.Helper()
	return newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: handle(req)}},
		}
	})
}

func newMCPResultTestServer(t *testing.T, handle func(req toolCallRequest) ToolCallResult) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req toolCallRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req.Method != "tools/call" {
			t.Fatalf("method = %q, want tools/call", req.Method)
		}

		result, err := json.Marshal(handle(req))
		if err != nil {
			t.Fatalf("marshal tool result: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  result,
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
}
