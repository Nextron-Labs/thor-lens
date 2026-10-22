package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// newAnnotationReplyServer is an MCP endpoint that answers every tool call
// with one result, so the engine sees the reply through the real client.
func newAnnotationReplyServer(t *testing.T, isError bool, text string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID int64 `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"result": map[string]any{
				"isError": isError,
				"content": []map[string]any{{"type": "text", "text": text}},
			},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

// The server tells the agent when it added no comment: the run already
// applied the same call, or already commented on the event with something
// else. Neither is an annotation of this attempt, and neither is a failure.
func TestEngineCountsOnlyCommentsTheServerAdded(t *testing.T) {
	const (
		applied        = `{"success":true,"comment_added":true,"status":"applied"}`
		alreadyApplied = `{"success":true,"comment_added":false,"status":"already_applied","message":"nothing changed"}`
		conflict       = `{"error":"This run already commented on the event; nothing was written","status":"conflict","comment_added":false}`
	)
	bundle := scoreShadowAnnotationBundle{
		tags:     []string{"correlated", "needs-review"},
		comment:  "[AI agent] Same source log.",
		bookmark: true,
		provenance: mcpclient.AnnotationProvenance{
			RunID: "run", ScenarioID: "score-shadow", SeedEventID: "seed", ParentEventID: "seed",
		},
	}
	tests := []struct {
		name         string
		isError      bool
		reply        string
		bundle       bool
		wantComments int
		wantTags     int
		wantBookmark int
	}{
		{name: "comment applied", reply: applied, wantComments: 1},
		{name: "comment already applied", reply: alreadyApplied},
		{name: "comment conflict", isError: true, reply: conflict},
		{name: "bundle applied", reply: applied, bundle: true, wantComments: 1, wantTags: 2, wantBookmark: 1},
		{name: "bundle already applied", reply: alreadyApplied, bundle: true},
		{name: "bundle conflict", isError: true, reply: conflict, bundle: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newAnnotationReplyServer(t, test.isError, test.reply)
			engine := &Engine{
				mcpClient:   mcpclient.NewClient(server.URL),
				state:       NewInvestigationState("run", "score-shadow", "Correlate low-score evidence", nil),
				thinkingLog: NewThinkingLog(false),
			}
			engine.limits.maxActions = 10

			var err error
			if test.bundle {
				err = engine.applyScoreShadowAnnotationBundle(context.Background(), "child", bundle)
			} else {
				err = engine.executeAction(context.Background(), llm.Action{Type: "comment", Value: "Same source log."}, "child")
			}
			if err != nil {
				t.Fatalf("annotation error = %v, want nil", err)
			}
			stats := engine.state.GetStats()
			if stats.CommentsAdded != test.wantComments || stats.TagsApplied != test.wantTags || stats.BookmarksSet != test.wantBookmark {
				t.Fatalf("stats = comments %d, tags %d, bookmarks %d; want %d, %d, %d",
					stats.CommentsAdded, stats.TagsApplied, stats.BookmarksSet,
					test.wantComments, test.wantTags, test.wantBookmark)
			}
			if stats.MCPCalls != 1 {
				t.Fatalf("mcp_calls = %d, want 1", stats.MCPCalls)
			}
		})
	}
}

// Any other failed reply stays a failure, so the todo is retried.
func TestEngineAnnotationFailureIsNotTakenForNotApplied(t *testing.T) {
	server := newAnnotationReplyServer(t, true, `{"error":"Failed to add comment","details":"database is locked"}`)
	engine := &Engine{
		mcpClient:   mcpclient.NewClient(server.URL),
		state:       NewInvestigationState("run", "score-shadow", "Correlate low-score evidence", nil),
		thinkingLog: NewThinkingLog(false),
	}
	engine.limits.maxActions = 10

	commentErr := engine.executeAction(context.Background(), llm.Action{Type: "comment", Value: "Same source log."}, "child")
	bundleErr := engine.applyScoreShadowAnnotationBundle(context.Background(), "child", scoreShadowAnnotationBundle{
		tags: []string{"correlated"}, comment: "[AI agent] Same source log.",
	})
	for name, err := range map[string]error{"comment": commentErr, "bundle": bundleErr} {
		if err == nil || errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
			t.Errorf("%s error = %v, want a failure other than ErrAnnotationNotApplied", name, err)
		}
	}
	if stats := engine.state.GetStats(); stats.CommentsAdded != 0 || stats.TagsApplied != 0 || stats.MCPCalls != 0 {
		t.Fatalf("stats = %+v, want nothing counted", stats)
	}
}
