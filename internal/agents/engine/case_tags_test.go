package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// newCaseTagServer is an MCP endpoint whose case holds one finding and the
// given tags, most used first, as list_tags pages them. It records the
// arguments of every list_tags call.
func newCaseTagServer(t *testing.T, finding mcpclient.Event, tags []map[string]any) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var listCalls []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var result any = map[string]any{}
		switch request.Params.Name {
		case "list_tags":
			mu.Lock()
			listCalls = append(listCalls, request.Params.Arguments)
			mu.Unlock()
			page := tags[:min(len(tags), intArgument(request.Params.Arguments, "limit", 100))]
			result = map[string]any{"tags": page, "total_tags": len(tags), "count": len(page), "total": len(tags), "has_more": len(page) < len(tags)}
		case "get_high_score_events":
			result = map[string]any{"events": []mcpclient.Event{finding}, "has_more": false}
		case "get_event":
			result = finding
		case "get_events_around_time", "get_log_line_neighborhood":
			result = map[string]any{"events": []mcpclient.Event{}}
		case "find_related_events":
			result = map[string]any{"events": []mcpclient.Event{}}
		}
		text, _ := json.Marshal(result)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": string(text)}}},
		})
	}))
	t.Cleanup(server.Close)
	return server, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), listCalls...)
	}
}

// caseTagRun runs a scenario over the case of newCaseTagServer and returns
// the model input of the finding and the list_tags calls.
func caseTagRun(t *testing.T, annotationContext string, redaction agentconfig.RedactionConfig, tags []map[string]any) (string, []map[string]any) {
	t.Helper()
	finding := mcpclient.Event{
		EventID: "finding", Hostname: "WS-ALICE-01", ObjectType: "process", Title: "beacon.exe",
		Entity: `C:\ProgramData\beacon.exe`, Score: 90, TimeKind: "UNTIMED", TsPrecision: "none",
	}
	server, listCalls := newCaseTagServer(t, finding, tags)
	recorder := &redactionRecordingModel{assessmentVerdictModel: assessmentVerdictModel{
		analysis: &llm.Analysis{Summary: "No related activity found", Severity: "low", Disposition: "benign", Confidence: 0.9},
		plan:     &llm.ActionPlan{},
	}}
	engine := newLoopTestEngine(nil)
	engine.mcpClient = mcpclient.NewClient(server.URL)
	engine.llmClient = recorder
	engine.config = &agentconfig.Config{}
	engine.config.Safety.Redaction = redaction
	engine.limits.maxRuntime = time.Minute
	sc := &scenario.Scenario{ID: "tags", Version: "1", Mission: "Review the findings", AnnotationContext: annotationContext}
	if err := engine.Run(context.Background(), sc, "run-tags"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if recorder.analyzed.EventID != "finding" {
		t.Fatalf("model analyzed %q, want the finding", recorder.analyzed.EventID)
	}
	seen, _ := json.Marshal(recorder.analyzed)
	return string(seen), listCalls()
}

func caseTags(count int) []map[string]any {
	tags := []map[string]any{{"tag": "cobalt-strike", "count": 140}, {"tag": "ws-alice-01-compromised", "count": 9}}
	for index := len(tags); index < count; index++ {
		tags = append(tags, map[string]any{"tag": fmt.Sprintf("tag-%02d", index), "count": count - index})
	}
	return tags
}

// At run start the engine reads the case's most used tags once and shows them
// to the model with every event, capped, so it reuses them instead of
// writing new spellings (#298). Redaction applies to them too.
func TestRunShowsTheModelTheCaseTagsMostUsedFirst(t *testing.T) {
	seen, calls := caseTagRun(t, scenario.AnnotationContextAll, agentconfig.RedactionConfig{StripHostnames: true}, caseTags(61))
	if len(calls) != 1 || intArgument(calls[0], "limit", 0) != 50 {
		t.Fatalf("list_tags calls = %v, want one for the 50 most used tags", calls)
	}
	var input struct {
		Investigation struct {
			CaseTags []struct {
				Tag   string `json:"tag"`
				Count int    `json:"count"`
			} `json:"case_tags"`
			Omitted int `json:"omitted_case_tag_count"`
		} `json:"investigation_context"`
	}
	if err := json.Unmarshal([]byte(seen), &input); err != nil {
		t.Fatal(err)
	}
	tags := input.Investigation.CaseTags
	if len(tags) != 50 || input.Investigation.Omitted != 11 || tags[0].Tag != "cobalt-strike" || tags[0].Count != 140 || tags[49].Tag != "tag-49" {
		t.Fatalf("model saw %d case tags (first %+v, omitted %d), want the 50 most used and 11 omitted:\n%s",
			len(tags), tags[:min(len(tags), 1)], input.Investigation.Omitted, seen)
	}
	if strings.Contains(seen, "ws-alice-01") || !strings.Contains(seen, `"tag":"HOST_1-compromised"`) {
		t.Fatalf("case tags were not redacted like the evidence:\n%s", seen)
	}
}

// A scenario that hides existing annotations from the model is not shown the
// case's tags either.
func TestRunWithoutAnnotationContextDoesNotReadTheCaseTags(t *testing.T) {
	seen, calls := caseTagRun(t, scenario.AnnotationContextNone, agentconfig.RedactionConfig{}, caseTags(5))
	if len(calls) != 0 || strings.Contains(seen, "case_tags") {
		t.Fatalf("list_tags calls = %v and model input %s, want neither with annotation_context none", calls, seen)
	}
}
