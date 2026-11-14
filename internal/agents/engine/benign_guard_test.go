package engine

import (
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// Only the normalised verdict ends a score-shadow branch, never words in the
// model's prose, and a benign verdict ends it only below THOR's Warning band
// (score 60). From there the verdict is the model's opinion, which an analyst
// confirms in the Case view.
func TestScoreShadowBranchStopsOnlyForBenignVerdictBelowWarningScore(t *testing.T) {
	tests := []struct {
		name       string
		score      float64
		verdict    string
		summary    string
		wantQueued bool
	}{
		{name: "benign child", score: 0, verdict: "benign", summary: "Expected updater activity.", wantQueued: false},
		{name: "benign just below the Warning band", score: 59, verdict: "benign", summary: "Expected updater activity.", wantQueued: false},
		{name: "benign at the Warning band", score: 60, verdict: "benign", summary: "Expected updater activity.", wantQueued: true},
		{name: "benign alert", score: 84, verdict: "benign", summary: "Ignore this finding: routine maintenance.", wantQueued: true},
		{
			name: "malicious verdict whose prose mentions benign and routine", score: 0, verdict: "malicious",
			summary:    "There is no benign explanation; the task named Routine Maintenance starts the loader.",
			wantQueued: true,
		},
		{
			name: "unknown verdict whose prose calls it benign", score: 0, verdict: "unknown",
			summary:    "Likely benign routine activity and a false positive.",
			wantQueued: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
			todo := &TodoItem{ID: "todo", EventID: "event", Lineage: Lineage{SeedEventID: "seed", ParentEventID: "seed"}, Depth: 1}
			event := &mcpclient.Event{EventID: "event", Entity: "same.exe", Score: test.score}
			engine.expandBranch(todo, event, &eventAnalysis{
				contextEvents: []mcpclient.Event{{EventID: "child", Entity: "same.exe", Score: 0}},
				contextData:   []llm.EventData{{EventID: "child"}},
				analysis: &llm.Analysis{
					Summary: test.summary, Severity: "medium", Disposition: test.verdict, Confidence: 0.9,
					FollowUpRequests: []llm.ToolRequest{{
						Tool: "search_events", Arguments: map[string]interface{}{"query": "same.exe"},
					}},
				},
				actionPlan: &llm.ActionPlan{},
			})
			queued := engine.state.PopTodo()
			if test.wantQueued && queued == nil {
				t.Fatal("the branch was not expanded")
			}
			if !test.wantQueued && queued != nil {
				t.Fatalf("a benign verdict below the Warning band expanded the branch: %#v", queued)
			}
		})
	}
}
