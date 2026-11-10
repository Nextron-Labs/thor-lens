package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestCaseDispositionAPIControlsCaseViews(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	if err := handler.annotations.AddCommentWithCategory(eventID, "AI finding", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	dismiss := httptest.NewRequest(http.MethodPut, "/api/event/"+eventID+"/case-disposition", bytes.NewBufferString(
		`{"disposition":"dismissed","reason":"incorrect_ai_interpretation","note":"audit trail"}`,
	))
	dismiss.Header.Set("Content-Type", "application/json")
	dismiss.SetPathValue("id", eventID)
	res := httptest.NewRecorder()
	handler.HandleSetCaseDisposition(res, dismiss)
	if res.Code != http.StatusOK {
		t.Fatalf("dismiss status = %d body=%s", res.Code, res.Body.String())
	}

	active := requestCaseEvents(t, handler, "/api/case-events?disposition=active&limit=10")
	if len(active.Events) != 0 || active.DismissedTotal != 1 {
		t.Fatalf("active response = %#v, want no active event and one dismissed", active)
	}
	dismissed := requestCaseEvents(t, handler, "/api/case-events?disposition=dismissed&limit=10")
	if len(dismissed.Events) != 1 || dismissed.Events[0].EventID != eventID || dismissed.DismissedTotal != 1 {
		t.Fatalf("dismissed response = %#v", dismissed)
	}
	metadata := dismissed.Events[0].CaseDisposition
	if metadata == nil || metadata.Status != storage.CaseDispositionDismissed || metadata.Reason != storage.CaseDispositionReasonIncorrectAIInterpretation || metadata.Note != "audit trail" {
		t.Fatalf("case disposition metadata = %#v", metadata)
	}

	restore := httptest.NewRequest(http.MethodDelete, "/api/event/"+eventID+"/case-disposition", nil)
	restore.SetPathValue("id", eventID)
	res = httptest.NewRecorder()
	handler.HandleRestoreCaseEvent(res, restore)
	if res.Code != http.StatusOK {
		t.Fatalf("restore status = %d body=%s", res.Code, res.Body.String())
	}
	active = requestCaseEvents(t, handler, "/api/case-events?limit=10")
	if len(active.Events) != 1 || active.DismissedTotal != 0 {
		t.Fatalf("restored active response = %#v", active)
	}
}

func TestCaseViewUsesSelectionDispositionSnapshotForMetadata(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	if err := handler.annotations.AddComment(eventID, "analyst finding"); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.annotations.DismissCaseEvent(eventID, storage.CaseDispositionReasonNotRelevant, "first snapshot"); err != nil {
		t.Fatal(err)
	}
	selection := caseEventsSelection{
		AnnotationTypes: []string{"comment", "tag", "bookmark"},
		Categories:      []string{storage.AnnotationCategoryHuman, storage.AnnotationCategoryAgent},
		Disposition:     storage.CaseDispositionDismissed,
	}
	membership, err := handler.selectCaseEvents(selection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handler.annotations.DismissCaseEvent(eventID, storage.CaseDispositionReasonFalsePositive, "later state"); err != nil {
		t.Fatal(err)
	}
	loaded, err := handler.loadCaseEvents(
		context.Background(), membership.EventIDs, membership.Dispositions,
		selection.sortDescending(), 10, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Events) != 1 || loaded.Events[0].CaseDisposition == nil ||
		loaded.Events[0].CaseDisposition.Reason != storage.CaseDispositionReasonNotRelevant ||
		loaded.Events[0].CaseDisposition.Note != "first snapshot" {
		t.Fatalf("loaded events = %#v, want disposition from membership snapshot", loaded.Events)
	}
}

func TestDismissedTotalExcludesOrphanedAnnotationIDs(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	realEventID := result.Events[0].EventID
	for _, eventID := range []string{realEventID, "deadbeefdeadbeef"} {
		if err := handler.annotations.AddComment(eventID, "dismissed candidate"); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.annotations.DismissCaseEvent(eventID, storage.CaseDispositionReasonNotRelevant, ""); err != nil {
			t.Fatal(err)
		}
	}
	response := requestCaseEvents(t, handler, "/api/case-events?disposition=active&limit=10")
	if response.DismissedTotal != 1 {
		t.Fatalf("dismissed_total = %d, want only the existing DuckDB event", response.DismissedTotal)
	}
}

func TestCaseDispositionAPIRejectsInvalidInput(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	for name, body := range map[string]string{
		"missing disposition": `{"reason":"not_relevant"}`,
		"invalid reason":      `{"disposition":"dismissed","reason":"maybe"}`,
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/event/"+eventID+"/case-disposition", strings.NewReader(body))
			req.SetPathValue("id", eventID)
			res := httptest.NewRecorder()
			handler.HandleSetCaseDisposition(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}

	res := httptest.NewRecorder()
	handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, "/api/case-events?disposition=hidden", nil))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid filter status = %d, want 400; body=%s", res.Code, res.Body.String())
	}
}

func TestDefaultCaseExportsExcludeDismissedEvents(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 2})
	if err != nil || len(result.Events) != 2 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	activeID := result.Events[0].EventID
	dismissedID := result.Events[1].EventID
	if err := handler.annotations.AddComment(activeID, "ACTIVE-MARKER"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddComment(dismissedID, "DISMISSED-MARKER"); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.annotations.DismissCaseEvent(dismissedID, storage.CaseDispositionReasonNotRelevant, ""); err != nil {
		t.Fatal(err)
	}

	for _, format := range []string{"csv", "html"} {
		t.Run(format, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.HandleCaseEventsExport(res, httptest.NewRequest(
				http.MethodGet,
				"/api/case-events/export?format="+format,
				nil,
			))
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
			}
			body := res.Body.String()
			if !strings.Contains(body, "ACTIVE-MARKER") || strings.Contains(body, "DISMISSED-MARKER") {
				t.Fatalf("%s export did not apply active disposition: %s", format, body)
			}
		})
	}
}

type caseEventsContractResponse struct {
	storage.EventsResult
	DismissedTotal int `json:"dismissed_total"`
}

func requestCaseEvents(t *testing.T, handler *APIHandler, target string) caseEventsContractResponse {
	t.Helper()
	res := httptest.NewRecorder()
	handler.HandleCaseEvents(res, httptest.NewRequest(http.MethodGet, target, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("case events status = %d body=%s", res.Code, res.Body.String())
	}
	var response caseEventsContractResponse
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode case events: %v", err)
	}
	return response
}

// A dismissal note may have 2,000 characters, as the Case View's note field
// says, also when they take several bytes each.
func TestCaseDispositionAPINoteLimitCountsCharacters(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	dismiss := func(note string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]string{"disposition": "dismissed", "reason": "other", "note": note})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPut, "/api/event/"+eventID+"/case-disposition", bytes.NewReader(body))
		req.SetPathValue("id", eventID)
		res := httptest.NewRecorder()
		handler.HandleSetCaseDisposition(res, req)
		return res
	}

	note := strings.Repeat("調", 700)
	res := dismiss(note)
	if res.Code != http.StatusOK {
		t.Fatalf("dismiss with 700 characters (%d bytes): status = %d, want 200; body=%s", len(note), res.Code, res.Body.String())
	}
	var disposition storage.CaseDisposition
	if err := json.Unmarshal(res.Body.Bytes(), &disposition); err != nil || disposition.Note != note {
		t.Fatalf("dismiss response = %s, err %v; want the note stored", res.Body.String(), err)
	}

	res = dismiss(strings.Repeat("調", 2001))
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "must not exceed 2000 characters") {
		t.Fatalf("dismiss with 2,001 characters: status = %d body=%s; want 400 and the limit", res.Code, res.Body.String())
	}
}
