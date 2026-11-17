package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// defaultActiveRunCap is the number of agent runs a service lets be active
// at once unless --max-agent-runs says otherwise.
const defaultActiveRunCap = 4

// newAdmissionTestHandler returns a handler whose runs, once started, stay
// active: their first MCP call never returns. Each named scenario is the
// lifecycle scenario under its own id.
func newAdmissionTestHandler(t *testing.T, names ...string) (*APIHandler, *AgentService) {
	t.Helper()
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	lens, _ := newStalledAgentLens(t)
	scenarios := make(map[string]string, len(names))
	for _, name := range names {
		scenarios[name+".yaml"] = strings.Replace(lifecycleScenario, "id: lifecycle", "id: "+name, 1)
	}
	handler, service := newAgentStartTestHandler(t, scenarios)
	service.SetMCPServerURL(lens.URL + "/mcp")
	return handler, service
}

func startRun(handler *APIHandler, scenario string) (int, string) {
	response := serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "", lifecycleStartBody(scenario))
	return response.Code, response.Body.String()
}

func startBatch(handler *APIHandler, scenarios ...string) (int, string) {
	paths, _ := json.Marshal(scenarios)
	body := fmt.Sprintf(`{"scenario_paths":%s,"dry_run":true}`, paths)
	response := serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "", body)
	return response.Code, response.Body.String()
}

func storedRunCount(t *testing.T, service *AgentService) int {
	t.Helper()
	runs, err := service.ListRuns("", 1000)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	return len(runs)
}

// A start over the cap of active runs is refused with 429 and a message that
// says why, and creates no run.
func TestAgentRunStartOverTheCapIsRefused(t *testing.T) {
	handler, service := newAdmissionTestHandler(t, "lifecycle")
	for i := range defaultActiveRunCap {
		if code, body := startRun(handler, "lifecycle.yaml"); code != http.StatusOK {
			t.Fatalf("start %d: status = %d, body = %s; want 200", i+1, code, body)
		}
	}

	code, body := startRun(handler, "lifecycle.yaml")

	if code != http.StatusTooManyRequests || !strings.Contains(body, "4 agent runs are active") {
		t.Fatalf("start over the cap: status = %d, body = %s; want 429 naming the cap", code, body)
	}
	if active, stored := service.ActiveRunCount(), storedRunCount(t, service); active != defaultActiveRunCap || stored != defaultActiveRunCap {
		t.Fatalf("active runs = %d, stored runs = %d; want %d of each", active, stored, defaultActiveRunCap)
	}
}

// Starts that arrive together cannot pass the cap between them.
func TestConcurrentAgentRunStartsKeepTheCap(t *testing.T) {
	handler, service := newAdmissionTestHandler(t, "lifecycle")
	const starts = 2 * defaultActiveRunCap
	codes := make(chan int, starts)
	var wg sync.WaitGroup
	for range starts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := startRun(handler, "lifecycle.yaml")
			codes <- code
		}()
	}
	wg.Wait()
	close(codes)

	started := 0
	for code := range codes {
		switch code {
		case http.StatusOK:
			started++
		case http.StatusTooManyRequests:
		default:
			t.Errorf("start status = %d, want 200 or 429", code)
		}
	}
	if started != defaultActiveRunCap || service.ActiveRunCount() != defaultActiveRunCap {
		t.Fatalf("started = %d, active = %d; want %d", started, service.ActiveRunCount(), defaultActiveRunCap)
	}
}

// A batch starts one run per scenario file, however often and however the
// request names it.
func TestBatchStartRunsEachScenarioOnce(t *testing.T) {
	handler, service := newAdmissionTestHandler(t, "lifecycle")

	code, body := startBatch(handler, "lifecycle.yaml", "lifecycle.yaml", "./lifecycle.yaml")

	var result struct {
		RunIDs []string          `json:"run_ids"`
		Failed []BatchRunFailure `json:"failed"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil || code != http.StatusOK {
		t.Fatalf("batch: status = %d, body = %s, decode error %v", code, body, err)
	}
	if len(result.RunIDs) != 1 || len(result.Failed) != 0 || service.ActiveRunCount() != 1 {
		t.Fatalf("batch = %+v, active = %d; want one run", result, service.ActiveRunCount())
	}
}

// A batch is admitted whole or refused whole: one that does not fit the free
// places starts none of its runs.
func TestBatchIsAdmittedWholeOrRefusedWhole(t *testing.T) {
	handler, service := newAdmissionTestHandler(t, "a", "b", "c")
	for range 2 {
		if code, body := startRun(handler, "a.yaml"); code != http.StatusOK {
			t.Fatalf("start: status = %d, body = %s", code, body)
		}
	}

	code, body := startBatch(handler, "a.yaml", "b.yaml", "c.yaml")
	if code != http.StatusTooManyRequests || !strings.Contains(body, "2 of 4 agent runs are active") {
		t.Fatalf("batch of 3 with 2 places free: status = %d, body = %s; want 429", code, body)
	}
	if active, stored := service.ActiveRunCount(), storedRunCount(t, service); active != 2 || stored != 2 {
		t.Fatalf("after the refused batch: active = %d, stored = %d; want 2 of each", active, stored)
	}

	if code, body := startBatch(handler, "b.yaml", "c.yaml"); code != http.StatusOK {
		t.Fatalf("batch of 2 with 2 places free: status = %d, body = %s; want 200", code, body)
	}
	if active := service.ActiveRunCount(); active != defaultActiveRunCap {
		t.Fatalf("active runs = %d, want %d", active, defaultActiveRunCap)
	}
}

// A batch with more scenarios than may ever be active at once is not a
// request that could succeed later: 400.
func TestBatchLargerThanTheCapIsRefused(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e"}
	handler, service := newAdmissionTestHandler(t, names...)
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = name + ".yaml"
	}

	code, body := startBatch(handler, paths...)

	if code != http.StatusBadRequest || !strings.Contains(body, "at most 4") {
		t.Fatalf("batch of 5: status = %d, body = %s; want 400 naming the cap", code, body)
	}
	if stored := storedRunCount(t, service); stored != 0 {
		t.Fatalf("stored runs = %d, want none", stored)
	}
}

// --max-agent-runs reaches the service as its cap.
func TestAgentRunCapFollowsTheSetting(t *testing.T) {
	handler, service := newAdmissionTestHandler(t, "lifecycle", "other")
	service.SetMaxActiveRuns(1)

	if code, body := startRun(handler, "lifecycle.yaml"); code != http.StatusOK {
		t.Fatalf("first start: status = %d, body = %s", code, body)
	}
	if code, body := startRun(handler, "lifecycle.yaml"); code != http.StatusTooManyRequests || !strings.Contains(body, "1 of 1 agent runs are active") {
		t.Fatalf("second start: status = %d, body = %s; want 429", code, body)
	}
	if code, body := startBatch(handler, "lifecycle.yaml", "other.yaml"); code != http.StatusBadRequest || !strings.Contains(body, "at most 1 runs") {
		t.Fatalf("batch of 2: status = %d, body = %s; want 400", code, body)
	}
}

// The scenario list names the cap of active runs, the most scenarios Start
// Agent lets a batch name.
func TestScenarioListNamesTheCapOfActiveRuns(t *testing.T) {
	service := &AgentService{scenarioDir: t.TempDir()}
	service.SetMaxActiveRuns(2)
	handler := &APIHandler{agentService: service}
	response := serveAgentRequest(handler.HandleListScenarios, http.MethodGet, "/api/agents/scenarios", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		MaxActiveRuns int `json:"max_active_runs"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.MaxActiveRuns != 2 {
		t.Errorf("max_active_runs = %d, want 2", body.MaxActiveRuns)
	}
}
