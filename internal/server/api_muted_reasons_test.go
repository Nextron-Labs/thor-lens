package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func mutedAuditReason(kind, rule string, score int) string {
	return fmt.Sprintf(`{"type":"reason","summary":"%s matched","signature":{"kind":%q,"rule_name":%q,"score":%d,"origin":"internal"},"matched":null}`, kind, kind, rule, score)
}

// mutedAudit is two files that one Sigma rule matched, a process that the
// rule and a YARA rule matched, and a file without a finding.
var mutedAudit = strings.Join([]string{
	`{"id":"f-noisy-1","object":{"type":"file","path":"C:\\Windows\\WinSxS\\a.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":[` + mutedAuditReason("Sigma Rule", "WinSxS Executable File Creation", 50) + `],"references":null}`,
	`{"id":"f-noisy-2","object":{"type":"file","path":"C:\\Windows\\WinSxS\\b.exe"},"timestamps":{"CREATED":"2026-08-03T18:01:00Z"},"reasons":[` + mutedAuditReason("Sigma Rule", "WinSxS Executable File Creation", 50) + `],"references":null}`,
	`{"id":"p-shell","object":{"type":"process","pid":40,"name":"shell.exe","command":"shell.exe","image":{"type":"file","path":"C:\\x\\shell.exe"},"parent_info":{"pid":0,"exe":"","command":""},"tree":["C:\\x\\shell.exe"],"created":"2026-08-03T18:04:00Z"},"timestamps":{"CREATED":"2026-08-03T18:04:00Z"},"reasons":[` + mutedAuditReason("YARA Rule", "SUSP_Shell", 70) + `,` + mutedAuditReason("Sigma Rule", "WinSxS Executable File Creation", 50) + `],"references":null}`,
	`{"id":"f-plain","object":{"type":"file","path":"C:\\pagefile.sys"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}`,
}, "\n") + "\n"

// mutedCase serves the API of a case on mutedAudit as a service does: with
// the request-wide query lease and the routes outside it.
type mutedCase struct {
	t       *testing.T
	handler http.Handler
	api     *APIHandler
}

func newMutedCase(t *testing.T) *mutedCase {
	t.Helper()
	api := newReferenceTargetTestHandler(t, mutedAudit)
	if err := applyMutedReasons(t.Context(), api.query, api.annotations); err != nil {
		t.Fatalf("applyMutedReasons() error = %v", err)
	}
	return &mutedCase{t: t, handler: newCaseAPIHandler(api, false), api: api}
}

func (c *mutedCase) request(method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, request)
	return response
}

func (c *mutedCase) decode(method, path, body string, into any) *httptest.ResponseRecorder {
	c.t.Helper()
	response := c.request(method, path, body)
	if response.Code != http.StatusOK {
		c.t.Fatalf("%s %s: status = %d body=%s", method, path, response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
		c.t.Fatalf("%s %s: %v in %s", method, path, err, response.Body.String())
	}
	return response
}

// scores lists the events of the Timeline as "object ID score", by object.
func (c *mutedCase) scores() []string {
	c.t.Helper()
	var listed struct {
		Events []storage.EventRow `json:"events"`
	}
	c.decode(http.MethodGet, "/api/events?limit=100", "", &listed)
	var lines []string
	for _, event := range listed.Events {
		lines = append(lines, fmt.Sprintf("%s %g", event.ObjectID, event.Score))
	}
	sort.Strings(lines)
	return lines
}

func TestMutedReasonsChangeTheScoresOfEveryView(t *testing.T) {
	c := newMutedCase(t)
	thorScores := []string{"f-noisy-1 50", "f-noisy-2 50", "f-plain 0", "p-shell 77"}
	if got := c.scores(); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("THOR's scores = %q", got)
	}

	var listed mutedReasonsResponse
	c.decode(http.MethodGet, "/api/muted-reasons", "", &listed)
	if len(listed.Reasons) != 0 || listed.Paused {
		t.Fatalf("a new case has muted reasons: %+v", listed)
	}
	generation := c.api.query.CurrentQueryGeneration()

	response := c.decode(http.MethodPost, "/api/muted-reasons", `{"kind":"Sigma Rule","name":"WinSxS Executable File Creation"}`, &listed)
	if len(listed.Reasons) != 1 || listed.Reasons[0].Kind != "Sigma Rule" || listed.Reasons[0].Name != "WinSxS Executable File Creation" || listed.Paused {
		t.Fatalf("after muting: %+v", listed)
	}
	// The change is a publication: the answer names the new data version.
	if got := response.Header().Get(dataVersionHeader); got != strconv.FormatUint(generation+1, 10) {
		t.Fatalf("data version after muting = %q, want %d", got, generation+1)
	}
	// The files keep their rows and lose their score; the process keeps the
	// score of its other reason.
	muted := []string{"f-noisy-1 0", "f-noisy-2 0", "f-plain 0", "p-shell 70"}
	if got := c.scores(); !reflect.DeepEqual(got, muted) {
		t.Fatalf("scores with the rule muted = %q, want %q", got, muted)
	}

	// A minimum score follows the scores that are left, in the Timeline and
	// in the trees of the System view.
	var counted struct {
		Total int `json:"total"`
	}
	c.decode(http.MethodGet, "/api/events?limit=100&min_score=40", "", &counted)
	if counted.Total != 1 {
		t.Fatalf("events from the score 40 = %d, want the process alone", counted.Total)
	}
	var systems systemsResponse
	c.decode(http.MethodGet, "/api/systems", "", &systems)
	if len(systems.Systems) != 1 || systems.Systems[0].MaxScore != 70 {
		t.Fatalf("systems = %+v, want one with the highest score 70", systems.Systems)
	}
	var tree systemTreeResponse
	c.decode(http.MethodGet, "/api/system-tree?kind=files&min_score=1&path="+url.QueryEscape("c:/windows")+"&system="+url.QueryEscape(systems.Systems[0].Key), "", &tree)
	if len(tree.Nodes) != 0 {
		t.Fatalf("scored entries below C:\\Windows = %+v, want none", tree.Nodes)
	}

	// The details of an event name the score THOR gave it.
	var process storage.EventRow
	c.decode(http.MethodGet, "/api/event/"+processTreeEventID(t, c.api, "p-shell"), "", &process)
	if process.Score != 70 || process.ThorScore == nil || *process.ThorScore != 77 || !strings.Contains(process.RawReasons, "WinSxS Executable File Creation") {
		t.Fatalf("detail of the process: score %g, THOR %v", process.Score, process.ThorScore)
	}

	// The export follows too.
	export := c.request(http.MethodGet, "/api/case-events/export?format=csv&lane=actionable", "")
	if export.Code != http.StatusOK || strings.Contains(export.Body.String(), "a.exe") {
		t.Fatalf("export: status = %d body=%s", export.Code, export.Body.String())
	}

	// The list of rules counts on THOR's scores and marks what is muted.
	var rules reasonRulesResponse
	c.decode(http.MethodGet, "/api/reason-rules", "", &rules)
	wantRules := []reasonRuleDTO{
		{ReasonRule: storage.ReasonRule{Kind: "Sigma Rule", Name: "WinSxS Executable File Creation", Events: 3, Objects: 3, Hosts: 1, MaxScore: 50}, MutedID: listed.Reasons[0].ID},
		{ReasonRule: storage.ReasonRule{Kind: "YARA Rule", Name: "SUSP_Shell", Events: 1, Objects: 1, Hosts: 1, MaxScore: 70}},
	}
	if !reflect.DeepEqual(rules.Rules, wantRules) || rules.Total != 2 || rules.Truncated ||
		rules.ThorScoredObjects != 3 || rules.ScoredObjects != 1 || rules.MutedMaxScore != 50 {
		t.Fatalf("rules = %+v", rules)
	}

	// Paused, the case shows THOR's scores and keeps the list.
	c.decode(http.MethodPut, "/api/muted-reasons/paused", `{"paused":true}`, &listed)
	if !listed.Paused || len(listed.Reasons) != 1 {
		t.Fatalf("after pausing: %+v", listed)
	}
	if got := c.scores(); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("scores while paused = %q, want THOR's %q", got, thorScores)
	}
	c.decode(http.MethodPut, "/api/muted-reasons/paused", `{"paused":false}`, &listed)
	if got := c.scores(); !reflect.DeepEqual(got, muted) {
		t.Fatalf("scores after the pause = %q, want %q", got, muted)
	}

	c.decode(http.MethodDelete, "/api/muted-reasons/"+strconv.FormatInt(listed.Reasons[0].ID, 10), "", &listed)
	if len(listed.Reasons) != 0 {
		t.Fatalf("after unmuting: %+v", listed)
	}
	if got := c.scores(); !reflect.DeepEqual(got, thorScores) {
		t.Fatalf("scores after unmuting = %q, want THOR's %q", got, thorScores)
	}
}

func TestMutedReasonsRefuseWhatNamesNoReason(t *testing.T) {
	c := newMutedCase(t)
	generation := c.api.query.CurrentQueryGeneration()
	for name, test := range map[string]struct {
		method, path, body string
		wantStatus         int
		wantText           string
	}{
		"no name":              {http.MethodPost, "/api/muted-reasons", `{"kind":"Sigma Rule","name":" "}`, http.StatusBadRequest, "name is required"},
		"a control character":  {http.MethodPost, "/api/muted-reasons", `{"kind":"Sigma Rule","name":"a\u001fb"}`, http.StatusBadRequest, "control characters"},
		"an unknown field":     {http.MethodPost, "/api/muted-reasons", `{"rule":"x"}`, http.StatusBadRequest, "Invalid request body"},
		"no ID":                {http.MethodDelete, "/api/muted-reasons/x", "", http.StatusBadRequest, "Invalid ID"},
		"a reason not muted":   {http.MethodDelete, "/api/muted-reasons/99", "", http.StatusNotFound, "not muted"},
		"paused without value": {http.MethodPut, "/api/muted-reasons/paused", `{}`, http.StatusBadRequest, "paused is required"},
		"another method":       {http.MethodPatch, "/api/muted-reasons", `{}`, http.StatusMethodNotAllowed, "method not allowed"},
	} {
		response := c.request(test.method, test.path, test.body)
		if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantText) {
			t.Errorf("%s: status = %d body=%s, want %d with %q", name, response.Code, response.Body.String(), test.wantStatus, test.wantText)
		}
	}
	// A refused request changes neither the list nor the scores.
	if got := c.api.query.CurrentQueryGeneration(); got != generation {
		t.Errorf("query generation after refused requests = %d, want %d", got, generation)
	}

	// Muting a reason twice keeps one entry.
	var listed mutedReasonsResponse
	for range 2 {
		c.decode(http.MethodPost, "/api/muted-reasons", `{"kind":" YARA Rule ","name":" SUSP_Shell "}`, &listed)
	}
	if len(listed.Reasons) != 1 || listed.Reasons[0].Kind != "YARA Rule" || listed.Reasons[0].Name != "SUSP_Shell" {
		t.Fatalf("after muting a rule twice: %+v", listed)
	}
}

// A case that is opened again applies the list it kept.
func TestApplyMutedReasonsReadsTheListOfTheCase(t *testing.T) {
	c := newMutedCase(t)
	if _, _, err := c.api.annotations.AddMutedReason("Sigma Rule", "WinSxS Executable File Creation", ""); err != nil {
		t.Fatal(err)
	}
	if got := c.scores(); got[0] != "f-noisy-1 50" {
		t.Fatalf("scores before the list is applied = %q", got)
	}
	if err := applyMutedReasons(t.Context(), c.api.query, c.api.annotations); err != nil {
		t.Fatal(err)
	}
	if got := c.scores(); got[0] != "f-noisy-1 0" {
		t.Fatalf("scores with the list applied = %q", got)
	}
	// A paused list applies nothing.
	if err := c.api.annotations.SetMutedReasonsPaused(true); err != nil {
		t.Fatal(err)
	}
	if err := applyMutedReasons(t.Context(), c.api.query, c.api.annotations); err != nil {
		t.Fatal(err)
	}
	if got := c.scores(); got[0] != "f-noisy-1 50" {
		t.Fatalf("scores with a paused list = %q", got)
	}
}
