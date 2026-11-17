package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

type outcomesAnswer struct {
	Outcomes []outcomeAnswer `json:"outcomes"`
	NotFound []string        `json:"not_found"`
}

// One request answers the outcomes of several runs, in the order asked for
// and each as the run's own outcome route answers it. A run named twice is
// answered once; a run without a record is listed in not_found.
func TestAgentRunOutcomesAnswersSeveralRuns(t *testing.T) {
	f := newAgentRunFixture(t, "run-a", "run-b", "run-tags", "run-empty")
	high, mid, low := f.events[0], f.events[1], f.events[2]
	f.assess(t, "run-a", high, storage.AIAssessmentVerdictMalicious, 0.9)
	f.assess(t, "run-a", mid, storage.AIAssessmentVerdictSuspicious, 0.8)
	f.assess(t, "run-a", low, storage.AIAssessmentVerdictBenign, 0.95)
	f.tag(t, "run-a", mid, "cobalt-strike")
	f.assess(t, "run-b", low, storage.AIAssessmentVerdictMalicious, 0.9)
	f.tag(t, "run-tags", low, "persistence")
	f.tag(t, "run-tags", mid, "persistence")
	setCaseVerdict(t, f.handler, mid, `{"disposition":"dismissed","reason":"false_positive"}`)

	response := f.get("/api/agents/run-outcomes?run_id=run-tags&run_id=run-a&run_id=run-unknown&run_id=run-b&run_id=run-empty&run_id=run-a")
	if response.Code != http.StatusOK {
		t.Fatalf("outcomes: status = %d body = %s", response.Code, response.Body.String())
	}
	var answer outcomesAnswer
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	if want := []string{"run-unknown"}; !reflect.DeepEqual(answer.NotFound, want) {
		t.Errorf("not_found = %v, want %v", answer.NotFound, want)
	}
	var order []string
	for _, outcome := range answer.Outcomes {
		order = append(order, outcome.RunID)
	}
	if want := []string{"run-tags", "run-a", "run-b", "run-empty"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("outcomes for %v, want %v", order, want)
	}
	for _, outcome := range answer.Outcomes {
		if single := f.outcome(t, outcome.RunID); !reflect.DeepEqual(outcome, single) {
			t.Errorf("outcome of %s in the batch = %+v, alone = %+v", outcome.RunID, outcome, single)
		}
	}
}

// The batch needs at least one run and takes at most 100.
func TestAgentRunOutcomesRefusesTooManyRuns(t *testing.T) {
	f := newAgentRunFixture(t, "run-a")
	query := url.Values{}
	for i := 0; i < 101; i++ {
		query.Add("run_id", fmt.Sprintf("run-%03d", i))
	}
	for name, target := range map[string]string{
		"101 runs": "/api/agents/run-outcomes?" + query.Encode(),
		"no run":   "/api/agents/run-outcomes",
		"blank":    "/api/agents/run-outcomes?run_id=+",
	} {
		response := f.get(target)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"error"`) {
			t.Errorf("%s: status = %d body = %s, want 400 with an error", name, response.Code, response.Body.String())
		}
	}
	query.Del("run_id")
	for i := 0; i < 100; i++ {
		query.Add("run_id", "run-a")
	}
	if response := f.get("/api/agents/run-outcomes?" + query.Encode()); response.Code != http.StatusOK {
		t.Errorf("100 runs: status = %d body = %s, want 200", response.Code, response.Body.String())
	}
}
