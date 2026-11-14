package server

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// caseVerdictRequest sends one request through the case API routes, so these
// tests do not depend on the name of the handler behind a route.
func caseVerdictRequest(t *testing.T, handler *APIHandler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, request)
	return res
}

func setCaseVerdict(t *testing.T, handler *APIHandler, eventID, body string) storage.CaseDisposition {
	t.Helper()
	res := caseVerdictRequest(t, handler, http.MethodPut, "/api/event/"+eventID+"/case-disposition", body)
	if res.Code != http.StatusOK {
		t.Fatalf("PUT case-disposition %s: status = %d, body = %s", body, res.Code, res.Body.String())
	}
	var disposition storage.CaseDisposition
	if err := json.Unmarshal(res.Body.Bytes(), &disposition); err != nil {
		t.Fatalf("decode disposition %s: %v", res.Body.String(), err)
	}
	return disposition
}

func withdrawCaseVerdict(t *testing.T, handler *APIHandler, eventID string) {
	t.Helper()
	res := caseVerdictRequest(t, handler, http.MethodDelete, "/api/event/"+eventID+"/case-disposition", "")
	if res.Code != http.StatusOK {
		t.Fatalf("DELETE case-disposition: status = %d, body = %s", res.Code, res.Body.String())
	}
}

// caseLaneTotals returns the lane totals of the default Case view selection,
// every annotation type from both origins.
func caseLaneTotals(t *testing.T, handler *APIHandler) map[string]int {
	t.Helper()
	return requestCaseLane(t, handler, "/api/case-events?lane=actionable&limit=10").LaneTotals
}

func requireCaseLaneTotals(t *testing.T, handler *APIHandler, what string, want map[string]int) {
	t.Helper()
	got := caseLaneTotals(t, handler)
	for _, lane := range []string{caseLaneActionable, caseLaneNeedsReview, caseLaneAICleared, caseLaneDismissed} {
		if got[lane] != want[lane] {
			t.Fatalf("%s: lane_totals = %v, want %v", what, got, want)
		}
	}
}

func needsReviewFixtureEvent(t *testing.T, handler *APIHandler) string {
	t.Helper()
	eventID := firstCaseLaneFixtureEventID(t, handler)
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: eventID, RunID: "run-uncertain", ScenarioID: "scenario-uncertain",
		Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.6,
		Summary: "Unusual, but could be administration.",
	})
	return eventID
}

// M1: an analyst confirms a Needs review item as malicious. It moves to
// Actionable with the verdict, and withdrawing the verdict (Undo) returns it
// to Needs review.
func TestCaseVerdictConfirmMovesNeedsReviewEventToActionable(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := needsReviewFixtureEvent(t, handler)
	requireCaseLaneTotals(t, handler, "before", map[string]int{caseLaneNeedsReview: 1})

	confirmed := setCaseVerdict(t, handler, eventID,
		`{"disposition":"confirmed","reason":"malicious","note":"Beacon to known C2"}`)
	if confirmed.Status != "confirmed" || confirmed.Reason != "malicious" || confirmed.Note != "Beacon to known C2" {
		t.Fatalf("confirm response = %#v", confirmed)
	}
	requireCaseLaneTotals(t, handler, "after confirming", map[string]int{caseLaneActionable: 1})
	actionable := requestCaseLane(t, handler, "/api/case-events?lane=actionable&limit=10")
	if len(actionable.Events) != 1 || actionable.Events[0].CaseLane != caseLaneActionable {
		t.Fatalf("actionable events = %#v", actionable.Events)
	}
	if got := actionable.Events[0].CaseDisposition; got == nil || got.Status != "confirmed" || got.Reason != "malicious" {
		t.Fatalf("case_disposition on the card = %#v, want the confirmation", got)
	}

	res := caseVerdictRequest(t, handler, http.MethodGet, "/api/event/"+eventID, "")
	var detail storage.EventRow
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &detail) != nil {
		t.Fatalf("event detail: status = %d, body = %s", res.Code, res.Body.String())
	}
	if detail.CaseDisposition == nil || detail.CaseDisposition.Status != "confirmed" {
		t.Fatalf("event detail case_disposition = %#v, want the confirmation for the inspector", detail.CaseDisposition)
	}

	withdrawCaseVerdict(t, handler, eventID)
	requireCaseLaneTotals(t, handler, "after withdrawing", map[string]int{caseLaneNeedsReview: 1})
	needsReview := requestCaseLane(t, handler, "/api/case-events?lane=needs_review&limit=10")
	// The row says that the decision was withdrawn, so the Case view can tell
	// the comments that record it from an analyst's notes.
	if len(needsReview.Events) != 1 || needsReview.Events[0].CaseDisposition == nil ||
		needsReview.Events[0].CaseDisposition.Status != storage.CaseDispositionActive {
		t.Fatalf("needs-review events = %#v, want the event with its withdrawn (active) disposition", needsReview.Events)
	}
}

// A human verdict outranks every AI result, as a dismissal does.
func TestCaseVerdictConfirmOutranksBenignAssessment(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 40)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
		Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.95,
		Summary: "Known-good software.",
	})
	requireCaseLaneTotals(t, handler, "before", map[string]int{caseLaneAICleared: 1})

	setCaseVerdict(t, handler, eventID, `{"disposition":"confirmed","reason":"suspicious"}`)
	requireCaseLaneTotals(t, handler, "after confirming", map[string]int{caseLaneActionable: 1})

	lane, _ := classifyCaseLane(
		&storage.CaseDisposition{EventID: eventID, Status: "confirmed", Reason: "suspicious"},
		false,
		[]storage.AIAssessment{{Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.99}},
		40,
	)
	if lane != caseLaneActionable {
		t.Fatalf("classifyCaseLane(confirmed, benign 0.99) = %q, want %q", lane, caseLaneActionable)
	}
}

// Undoing a dismissal restores the event: it returns to the lane it came
// from. The comments that record the two decisions are not analyst
// annotations that would move it to Actionable.
func TestCaseDismissalUndoReturnsEventToItsLane(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := needsReviewFixtureEvent(t, handler)

	setCaseVerdict(t, handler, eventID, `{"disposition":"dismissed","reason":"false_positive"}`)
	requireCaseLaneTotals(t, handler, "after dismissing", map[string]int{caseLaneDismissed: 1})
	withdrawCaseVerdict(t, handler, eventID)
	requireCaseLaneTotals(t, handler, "after restoring", map[string]int{caseLaneNeedsReview: 1})

	// An analyst's own comment still makes the event actionable.
	if err := handler.annotations.AddComment(eventID, "Check the parent process."); err != nil {
		t.Fatal(err)
	}
	requireCaseLaneTotals(t, handler, "after an analyst comment", map[string]int{caseLaneActionable: 1})
}

// Confirming and dismissing replace each other; the dismissal's reserved tag
// comes and goes with it, and withdrawing ends both.
func TestCaseVerdictConfirmAndDismissReplaceEachOther(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := needsReviewFixtureEvent(t, handler)
	reservedTag := func() bool {
		t.Helper()
		tags, err := handler.annotations.GetTags(eventID)
		if err != nil {
			t.Fatal(err)
		}
		for _, tag := range tags {
			if tag.Name == storage.ReservedCaseDispositionTag {
				return true
			}
		}
		return false
	}

	setCaseVerdict(t, handler, eventID, `{"disposition":"dismissed","reason":"benign_expected"}`)
	if !reservedTag() {
		t.Fatal("dismissal did not add the reserved tag")
	}
	if got := setCaseVerdict(t, handler, eventID, `{"disposition":"confirmed","reason":"suspicious"}`); got.Status != "confirmed" {
		t.Fatalf("confirming a dismissed event = %#v", got)
	}
	if reservedTag() {
		t.Fatal("confirming a dismissed event kept the dismissal's reserved tag")
	}
	requireCaseLaneTotals(t, handler, "confirmed after a dismissal", map[string]int{caseLaneActionable: 1})

	if got := setCaseVerdict(t, handler, eventID, `{"disposition":"dismissed","reason":"duplicate"}`); got.Status != storage.CaseDispositionDismissed {
		t.Fatalf("dismissing a confirmed event = %#v", got)
	}
	if !reservedTag() {
		t.Fatal("dismissing a confirmed event did not add the reserved tag")
	}
	requireCaseLaneTotals(t, handler, "dismissed after a confirmation", map[string]int{caseLaneDismissed: 1})

	withdrawCaseVerdict(t, handler, eventID)
	requireCaseLaneTotals(t, handler, "withdrawn", map[string]int{caseLaneNeedsReview: 1})
}

// A verdict given from the inspector to an event that had no annotation puts
// it in the case; withdrawing the verdict takes it out again.
func TestCaseVerdictOnUnannotatedEventLeavesTheCaseWhenWithdrawn(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstCaseLaneFixtureEventID(t, handler)

	setCaseVerdict(t, handler, eventID, `{"disposition":"confirmed","reason":"malicious"}`)
	requireCaseLaneTotals(t, handler, "confirmed", map[string]int{caseLaneActionable: 1})
	// Under the Comments filter a verdict counts, as the comment that records
	// it is shown on the card; under Bookmarks it does not.
	if response := requestCaseLane(t, handler, "/api/case-events?lane=actionable&types=comment&categories=human"); len(response.Events) != 1 {
		t.Fatalf("Comments filter events = %#v, want the confirmed event", response.Events)
	}
	if response := requestCaseLane(t, handler, "/api/case-events?lane=actionable&types=bookmark"); len(response.Events) != 0 {
		t.Fatalf("Bookmarks filter events = %#v, want none", response.Events)
	}

	withdrawCaseVerdict(t, handler, eventID)
	requireCaseLaneTotals(t, handler, "withdrawn", map[string]int{})
}

func TestCaseVerdictRejectsUnknownVerdicts(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	for name, body := range map[string]string{
		"benign is not a confirmation":   `{"disposition":"confirmed","reason":"benign"}`,
		"a confirmation needs a verdict": `{"disposition":"confirmed"}`,
		"malicious is not a dismissal":   `{"disposition":"dismissed","reason":"malicious"}`,
		"active is set by DELETE":        `{"disposition":"active"}`,
	} {
		t.Run(name, func(t *testing.T) {
			res := caseVerdictRequest(t, handler, http.MethodPut, "/api/event/"+eventID+"/case-disposition", body)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", res.Code, res.Body.String())
			}
		})
	}
	requireCaseLaneTotals(t, handler, "after rejected requests", map[string]int{})
}

// The case exports say which verdict an analyst gave.
func TestCaseExportsShowTheHumanVerdict(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := needsReviewFixtureEvent(t, handler)
	setCaseVerdict(t, handler, eventID, `{"disposition":"confirmed","reason":"malicious"}`)

	res := caseVerdictRequest(t, handler, http.MethodGet, "/api/case-events/export?format=csv&lane=actionable", "")
	if res.Code != http.StatusOK {
		t.Fatalf("CSV export: status = %d, body = %s", res.Code, res.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(res.Body.String(), "\xEF\xBB\xBF"))).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("CSV rows = %q, err = %v", rows, err)
	}
	column := -1
	for index, name := range rows[0] {
		if name == "Human Disposition" {
			column = index
		}
	}
	if column < 0 || rows[1][column] != "Confirmed malicious" {
		t.Fatalf("CSV header = %q, row = %q; want a Human Disposition column with Confirmed malicious", rows[0], rows[1])
	}

	res = caseVerdictRequest(t, handler, http.MethodGet, "/api/case-events/export?format=html&lane=actionable", "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "<strong>Disposition:</strong> Confirmed malicious") {
		t.Fatalf("HTML export: status = %d, want the disposition; body = %s", res.Code, res.Body.String())
	}
}
