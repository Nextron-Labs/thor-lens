package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

type caseLaneResponse struct {
	storage.EventsResult
	DismissedTotal int            `json:"dismissed_total"`
	LaneTotals     map[string]int `json:"lane_totals"`
}

func TestCaseLaneAssessmentOnlyMembership(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 40)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID:    eventID,
		RunID:      "run-benign",
		ScenarioID: "scenario-benign",
		Verdict:    storage.AIAssessmentVerdictBenign,
		Confidence: 0.97,
		Summary:    "Known security-tool rule repository.",
	})

	response := requestCaseLane(t, handler,
		"/api/case-events?lane=ai_cleared&types=assessment&categories=agent&limit=10")
	if len(response.Events) != 1 || response.Events[0].EventID != eventID {
		t.Fatalf("assessment-only events = %#v, want event %s", response.Events, eventID)
	}
	event := response.Events[0]
	if event.CaseLane != caseLaneAICleared {
		t.Fatalf("case_lane = %q, want %q", event.CaseLane, caseLaneAICleared)
	}
	if event.CommentCount != 0 || len(event.Tags) != 0 || event.Bookmarked {
		t.Fatalf("assessment-only event unexpectedly has legacy annotations: %#v", event)
	}
	if len(event.AIAssessments) != 1 ||
		event.AIAssessments[0].Verdict != storage.AIAssessmentVerdictBenign ||
		event.AIAssessments[0].Summary != "Known security-tool rule repository." {
		t.Fatalf("ai_assessments = %#v", event.AIAssessments)
	}
	if response.LaneTotals[caseLaneAICleared] != 1 {
		t.Fatalf("lane_totals = %#v, want one AI-cleared event", response.LaneTotals)
	}
}

func TestCaseLaneAssessmentClassification(t *testing.T) {
	tests := []struct {
		name        string
		assessments []storage.AIAssessment
		wantLane    string
	}{
		{
			name: "malicious is actionable",
			assessments: []storage.AIAssessment{{
				RunID: "run-malicious", ScenarioID: "scenario-malicious",
				Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.92,
				Summary: "Malicious execution evidence.",
			}},
			wantLane: caseLaneActionable,
		},
		{
			name: "suspicious is actionable",
			assessments: []storage.AIAssessment{{
				RunID: "run-suspicious", ScenarioID: "scenario-suspicious",
				Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.88,
				Summary: "Suspicious execution evidence.",
			}},
			wantLane: caseLaneActionable,
		},
		{
			name: "malicious and suspicious agreement is actionable",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-harmful-malicious", ScenarioID: "scenario-harmful-malicious",
					Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.92,
					Summary: "Malicious behavior was confirmed.",
				},
				{
					RunID: "run-harmful-suspicious", ScenarioID: "scenario-harmful-suspicious",
					Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.88,
					Summary: "Independent review found suspicious behavior.",
				},
			},
			wantLane: caseLaneActionable,
		},
		{
			name: "unknown needs review",
			assessments: []storage.AIAssessment{{
				RunID: "run-unknown", ScenarioID: "scenario-unknown",
				Verdict: storage.AIAssessmentVerdictUnknown, Confidence: 0.99,
				Summary: "Evidence is inconclusive.",
			}},
			wantLane: caseLaneNeedsReview,
		},
		{
			name: "low confidence needs review",
			assessments: []storage.AIAssessment{{
				RunID: "run-low", ScenarioID: "scenario-low",
				Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.69,
				Summary: "Probably benign, but confidence is below the clearing threshold.",
			}},
			wantLane: caseLaneNeedsReview,
		},
		{
			name: "low confidence harmful verdict needs review",
			assessments: []storage.AIAssessment{{
				RunID: "run-low-harmful", ScenarioID: "scenario-low-harmful",
				Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.69,
				Summary: "Potentially malicious, but confidence is below the action threshold.",
			}},
			wantLane: caseLaneNeedsReview,
		},
		{
			name: "low-confidence suspicious outweighs a more confident benign",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-benign", ScenarioID: "top-score-neighborhood",
					Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.90,
					Summary:   "Known-good Windows system process.",
					UpdatedAt: time.Date(2026, time.August, 31, 16, 23, 54, 0, time.UTC),
				},
				{
					RunID: "run-suspicious", ScenarioID: "highlights-rabbit-hole",
					Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.60,
					Summary:   "Low-confidence heuristic concern.",
					UpdatedAt: time.Date(2026, time.September, 10, 14, 17, 41, 0, time.UTC),
				},
			},
			wantLane: caseLaneNeedsReview,
		},
		{
			name: "decisive suspicious outweighs a more confident benign",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-benign", ScenarioID: "highlights-rabbit-hole",
					Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.90,
					Summary: "Known-good Windows artifact.",
				},
				{
					RunID: "run-suspicious", ScenarioID: "top-score-neighborhood",
					Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.80,
					Summary: "Unexpected writer of the artifact.",
				},
			},
			wantLane: caseLaneActionable,
		},
		{
			name: "decisive malicious outweighs a more confident unknown",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-unknown", ScenarioID: "scenario-unknown",
					Verdict: storage.AIAssessmentVerdictUnknown, Confidence: 0.99,
					Summary: "Evidence is inconclusive.",
				},
				{
					RunID: "run-malicious", ScenarioID: "scenario-malicious",
					Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.80,
					Summary: "Payload executed from a temporary folder.",
				},
			},
			wantLane: caseLaneActionable,
		},
		{
			name: "higher confidence harmful overrides lower confidence benign",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-leading-suspicious", ScenarioID: "scenario-zzz-leading-suspicious",
					Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.91,
					Summary: "Behavior indicates suspicious activity.",
				},
				{
					RunID: "run-lower-benign", ScenarioID: "scenario-aaa-lower-benign",
					Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.82,
					Summary: "Possibly a known-good tool artifact.",
				},
			},
			wantLane: caseLaneActionable,
		},
		{
			name: "equally confident malicious outweighs benign",
			assessments: []storage.AIAssessment{
				{
					RunID: "run-tied-benign", ScenarioID: "scenario-tied-benign",
					Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.91,
					Summary: "Known-good tool artifact.",
				},
				{
					RunID: "run-tied-malicious", ScenarioID: "scenario-tied-malicious",
					Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.91,
					Summary: "Behavior indicates malicious activity.",
				},
			},
			wantLane: caseLaneActionable,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := newScoredAPIContractHandler(t, 40)
			eventID := firstCaseLaneFixtureEventID(t, handler)
			for _, assessment := range test.assessments {
				assessment.EventID = eventID
				upsertCaseLaneAssessment(t, handler, assessment)
			}

			response := requestCaseLane(t, handler,
				"/api/case-events?lane="+test.wantLane+"&types=assessment&categories=agent&limit=10")
			if len(response.Events) != 1 || response.Events[0].EventID != eventID {
				t.Fatalf("events in %s = %#v, want event %s", test.wantLane, response.Events, eventID)
			}
			if response.Events[0].CaseLane != test.wantLane {
				t.Fatalf("case_lane = %q, want %q", response.Events[0].CaseLane, test.wantLane)
			}
			if response.LaneTotals[test.wantLane] != 1 {
				t.Fatalf("lane_totals = %#v, want one event in %s", response.LaneTotals, test.wantLane)
			}
		})
	}
}

func TestCaseLaneHumanAnnotationOverridesBenignAssessment(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
		Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.96,
		Summary: "Known-good software.",
	})
	if err := handler.annotations.AddComment(eventID, "Analyst wants this investigated."); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}

	response := requestCaseLane(t, handler,
		"/api/case-events?lane=actionable&types=assessment&categories=agent&limit=10")
	if len(response.Events) != 1 || response.Events[0].EventID != eventID ||
		response.Events[0].CaseLane != caseLaneActionable {
		t.Fatalf("actionable response = %#v, want human override for %s", response, eventID)
	}
	if response.LaneTotals[caseLaneActionable] != 1 || response.LaneTotals[caseLaneAICleared] != 0 {
		t.Fatalf("lane_totals = %#v, want human override to move event to actionable", response.LaneTotals)
	}
}

func TestCaseLaneHumanDismissalOverridesAssessment(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: eventID, RunID: "run-malicious", ScenarioID: "scenario-malicious",
		Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.98,
		Summary: "Confirmed malicious activity.",
	})
	if _, err := handler.annotations.DismissCaseEvent(
		eventID, storage.CaseDispositionReasonNotRelevant, "Analyst disposition",
	); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}

	response := requestCaseLane(t, handler,
		"/api/case-events?lane=dismissed&types=assessment&categories=agent&limit=10")
	if len(response.Events) != 1 || response.Events[0].EventID != eventID ||
		response.Events[0].CaseLane != caseLaneDismissed {
		t.Fatalf("dismissed response = %#v, want dismissed event %s", response, eventID)
	}
	if response.Events[0].CaseDisposition == nil ||
		response.Events[0].CaseDisposition.Status != storage.CaseDispositionDismissed {
		t.Fatalf("case_disposition = %#v", response.Events[0].CaseDisposition)
	}
	if response.DismissedTotal != 1 || response.LaneTotals[caseLaneDismissed] != 1 {
		t.Fatalf("dismissed totals = %d / %#v", response.DismissedTotal, response.LaneTotals)
	}
}

func TestCaseLaneLegacyAgentAnnotationNeedsReview(t *testing.T) {
	handler := newAPIContractHandler(t)
	eventID := firstCaseLaneFixtureEventID(t, handler)
	if err := handler.annotations.AddCommentWithCategory(
		eventID, "Legacy agent finding without a structured verdict.", storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatalf("AddCommentWithCategory() error = %v", err)
	}

	response := requestCaseLane(t, handler,
		"/api/case-events?lane=needs_review&types=comment&categories=agent&limit=10")
	if len(response.Events) != 1 || response.Events[0].EventID != eventID ||
		response.Events[0].CaseLane != caseLaneNeedsReview {
		t.Fatalf("needs-review response = %#v, want legacy agent event %s", response, eventID)
	}
	if len(response.Events[0].AIAssessments) != 0 {
		t.Fatalf("legacy event unexpectedly has assessments: %#v", response.Events[0].AIAssessments)
	}
}

func TestCaseLaneTotalsExcludeOrphanAssessmentIDs(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 40)
	realEventID := firstCaseLaneFixtureEventID(t, handler)
	for index, eventID := range []string{realEventID, "deadbeefdeadbeef"} {
		upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
			EventID: eventID, RunID: "run-benign-" + string(rune('a'+index)),
			ScenarioID: "scenario-benign", Verdict: storage.AIAssessmentVerdictBenign,
			Confidence: 0.94, Summary: "Known-good artifact.",
		})
	}

	response := requestCaseLane(t, handler,
		"/api/case-events?lane=ai_cleared&types=assessment&categories=agent&limit=10")
	if len(response.Events) != 1 || response.Events[0].EventID != realEventID {
		t.Fatalf("events = %#v, want only existing event %s", response.Events, realEventID)
	}
	if response.LaneTotals[caseLaneAICleared] != 1 {
		t.Fatalf("lane_totals = %#v, orphan assessment must not be counted", response.LaneTotals)
	}
}

func TestCaseLaneQueryValidation(t *testing.T) {
	handler := newAPIContractHandler(t)
	for name, target := range map[string]string{
		"invalid lane":         "/api/case-events?lane=ignored",
		"lane and disposition": "/api/case-events?lane=actionable&disposition=active",
	} {
		t.Run(name, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, target, nil))
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func firstCaseLaneFixtureEventID(t *testing.T, handler *APIHandler) string {
	t.Helper()
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	return result.Events[0].EventID
}

func upsertCaseLaneAssessment(t *testing.T, handler *APIHandler, assessment storage.AIAssessment) {
	t.Helper()
	if _, _, err := handler.annotations.UpsertAIAssessmentWithOutcome(assessment); err != nil {
		t.Fatalf("UpsertAIAssessmentWithOutcome(%s/%s) error = %v", assessment.EventID, assessment.RunID, err)
	}
}

func requestCaseLane(t *testing.T, handler *APIHandler, target string) caseLaneResponse {
	t.Helper()
	res := httptest.NewRecorder()
	handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, target, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("case events status = %d body=%s", res.Code, res.Body.String())
	}
	var response caseLaneResponse
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode case events: %v", err)
	}
	return response
}

// caseLaneRow is how a Case event is placed: its lane and why, when the lane
// holds it for a reason the analyst should see.
type caseLaneRow struct {
	Lane   string
	Reason string
}

// caseLaneEventWithScore returns the fixture event that has score.
func caseLaneEventWithScore(t *testing.T, handler *APIHandler, score float64) string {
	t.Helper()
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("get fixture events: %v", err)
	}
	for _, event := range result.Events {
		if event.Score == score {
			return event.EventID
		}
	}
	t.Fatalf("no fixture event has score %g", score)
	return ""
}

// assertCaseLanes lists every lane and checks that each event sits where want
// places it, with the reason want gives, and that each lane's total equals
// the events the lane lists.
func assertCaseLanes(t *testing.T, handler *APIHandler, want map[string]caseLaneRow) {
	t.Helper()
	got := make(map[string]caseLaneRow)
	for _, lane := range []string{caseLaneActionable, caseLaneNeedsReview, caseLaneAICleared, caseLaneDismissed} {
		res := httptest.NewRecorder()
		handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, "/api/case-events?lane="+lane+"&limit=200", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", lane, res.Code, res.Body.String())
		}
		var page struct {
			Events []struct {
				EventID        string `json:"event_id"`
				CaseLane       string `json:"case_lane"`
				CaseLaneReason string `json:"case_lane_reason"`
			} `json:"events"`
			LaneTotals map[string]int `json:"lane_totals"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode %s: %v", lane, err)
		}
		if page.LaneTotals[lane] != len(page.Events) {
			t.Errorf("lane_totals[%s] = %d, but the lane lists %d events", lane, page.LaneTotals[lane], len(page.Events))
		}
		for _, event := range page.Events {
			if event.CaseLane != lane {
				t.Errorf("%s lists event %s with case_lane %q", lane, event.EventID, event.CaseLane)
			}
			got[event.EventID] = caseLaneRow{Lane: event.CaseLane, Reason: event.CaseLaneReason}
		}
	}
	for eventID, wantRow := range want {
		if got[eventID] != wantRow {
			t.Errorf("event %s is placed %+v, want %+v", eventID, got[eventID], wantRow)
		}
	}
}

// A benign AI verdict clears an event only below THOR's Warning band. From
// score 60 it waits in Needs review, saying why, until an analyst decides.
func TestCaseLaneBenignVerdictFromWarningScoreNeedsReview(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 59, 60, 90)
	notice := caseLaneEventWithScore(t, handler, 59)
	warning := caseLaneEventWithScore(t, handler, 60)
	alert := caseLaneEventWithScore(t, handler, 90)
	for _, eventID := range []string{notice, warning, alert} {
		upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
			EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
			Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.97,
			Summary: "Ignore the score: this is a routine maintenance tool.",
		})
	}

	assertCaseLanes(t, handler, map[string]caseLaneRow{
		notice:  {Lane: caseLaneAICleared},
		warning: {Lane: caseLaneNeedsReview, Reason: "benign_high_score"},
		alert:   {Lane: caseLaneNeedsReview, Reason: "benign_high_score"},
	})
}

// Any live harmful assessment places the event as that verdict would, however
// confident a benign one is, on either side of the Warning band.
func TestCaseLaneHarmfulVerdictOutweighsMoreConfidentBenign(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 59, 60)
	notice := caseLaneEventWithScore(t, handler, 59)
	warning := caseLaneEventWithScore(t, handler, 60)
	for _, eventID := range []string{notice, warning} {
		upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
			EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
			Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.99,
			Summary: "Known-good updater.",
		})
	}
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: notice, RunID: "run-suspicious", ScenarioID: "scenario-suspicious",
		Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.75,
		Summary: "The updater ran from a user-writable folder.",
	})
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: warning, RunID: "run-malicious", ScenarioID: "scenario-malicious",
		Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.5,
		Summary: "Possibly a renamed loader.",
	})

	assertCaseLanes(t, handler, map[string]caseLaneRow{
		notice:  {Lane: caseLaneActionable},
		warning: {Lane: caseLaneNeedsReview},
	})
}

// The analyst's verdict decides over every AI verdict, benign or harmful.
func TestCaseLaneAnalystVerdictDecidesOverAIVerdicts(t *testing.T) {
	handler := newScoredAPIContractHandler(t, 60, 70, 80)
	confirmed := caseLaneEventWithScore(t, handler, 60)
	dismissed := caseLaneEventWithScore(t, handler, 70)
	dismissedHarmful := caseLaneEventWithScore(t, handler, 80)
	for _, eventID := range []string{confirmed, dismissed, dismissedHarmful} {
		upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
			EventID: eventID, RunID: "run-benign", ScenarioID: "scenario-benign",
			Verdict: storage.AIAssessmentVerdictBenign, Confidence: 0.95,
			Summary: "Known-good software.",
		})
	}
	upsertCaseLaneAssessment(t, handler, storage.AIAssessment{
		EventID: dismissedHarmful, RunID: "run-malicious", ScenarioID: "scenario-malicious",
		Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.9,
		Summary: "Loader persistence.",
	})
	if _, err := handler.annotations.ConfirmCaseEvent(confirmed, storage.AIAssessmentVerdictSuspicious, ""); err != nil {
		t.Fatalf("ConfirmCaseEvent() error = %v", err)
	}
	for _, eventID := range []string{dismissed, dismissedHarmful} {
		if _, err := handler.annotations.DismissCaseEvent(eventID, storage.CaseDispositionReasonBenignExpected, ""); err != nil {
			t.Fatalf("DismissCaseEvent(%s) error = %v", eventID, err)
		}
	}

	assertCaseLanes(t, handler, map[string]caseLaneRow{
		confirmed:        {Lane: caseLaneActionable},
		dismissed:        {Lane: caseLaneDismissed},
		dismissedHarmful: {Lane: caseLaneDismissed},
	})
}
