package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// serveCommentRoute sends a body-less request to the case API routes.
func serveCommentRoute(mux http.Handler, method, path string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, path, nil))
	return response
}

func commentRoute(eventID string, commentID int64, suffix string) string {
	return fmt.Sprintf("/api/event/%s/comments/%d%s", eventID, commentID, suffix)
}

// onlyComment returns the ID of the event's one live comment.
func onlyComment(t *testing.T, annotations *storage.AnnotationsStore, eventID string) int64 {
	t.Helper()
	comments, err := annotations.GetComments(eventID)
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments of %s = %#v, %v; want one", eventID, comments, err)
	}
	return comments[0].ID
}

// An analyst comment is deleted from every view and export the web UI and
// the HTTP API offer, and Undo (the restore route) brings it back.
func TestCommentRoutesDeleteAndRestoreAnAnalystComment(t *testing.T) {
	handler := newAPIContractHandler(t)
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID
	const text = "pasted the wrong host's password here"
	if err := handler.annotations.AddComment(eventID, text); err != nil {
		t.Fatal(err)
	}
	commentID := onlyComment(t, handler.annotations, eventID)

	// visible reports where the comment shows: the detail, the comment list,
	// the event list's count and both Case exports.
	visible := func() map[string]bool {
		t.Helper()
		shown := map[string]bool{}
		var detail storage.EventRow
		response := serveCommentRoute(mux, http.MethodGet, "/api/event/"+eventID)
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil {
			t.Fatalf("event detail = %d %s", response.Code, response.Body.String())
		}
		shown["detail"] = len(detail.Comments) > 0
		response = serveCommentRoute(mux, http.MethodGet, "/api/event/"+eventID+"/comments")
		shown["comments"] = strings.Contains(response.Body.String(), text)
		var events storage.EventsResult
		response = serveCommentRoute(mux, http.MethodGet, "/api/events?limit=10")
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &events) != nil {
			t.Fatalf("event list = %d %s", response.Code, response.Body.String())
		}
		for _, event := range events.Events {
			if event.EventID == eventID {
				shown["event list count"] = event.CommentCount > 0
			}
		}
		for _, format := range []string{"csv", "html"} {
			response = serveCommentRoute(mux, http.MethodGet, "/api/case-events/export?format="+format)
			if response.Code != http.StatusOK {
				t.Fatalf("%s export = %d %s", format, response.Code, response.Body.String())
			}
			shown[format+" export"] = strings.Contains(response.Body.String(), "wrong host")
		}
		return shown
	}
	everywhere := map[string]bool{"detail": true, "comments": true, "event list count": true, "csv export": true, "html export": true}
	nowhere := map[string]bool{"detail": false, "comments": false, "event list count": false, "csv export": false, "html export": false}
	requireShown := func(step string, want map[string]bool) {
		t.Helper()
		if got := visible(); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: comment shown in %v, want %v", step, got, want)
		}
	}
	requireShown("before the deletion", everywhere)

	if response := serveCommentRoute(mux, http.MethodDelete, commentRoute(eventID, commentID, "")); response.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", response.Code, response.Body.String())
	}
	requireShown("after the deletion", nowhere)
	// Deleting it again changes nothing.
	if response := serveCommentRoute(mux, http.MethodDelete, commentRoute(eventID, commentID, "")); response.Code != http.StatusOK {
		t.Fatalf("repeated delete = %d %s", response.Code, response.Body.String())
	}

	if response := serveCommentRoute(mux, http.MethodPost, commentRoute(eventID, commentID, "/restore")); response.Code != http.StatusOK {
		t.Fatalf("restore = %d %s", response.Code, response.Body.String())
	}
	requireShown("after the restore", everywhere)
	if restored := onlyComment(t, handler.annotations, eventID); restored != commentID {
		t.Fatalf("restored comment ID = %d, want %d", restored, commentID)
	}

	for _, request := range []struct{ method, path string }{
		{http.MethodDelete, commentRoute(eventID, commentID+100, "")},
		{http.MethodPost, commentRoute(eventID, commentID+100, "/restore")},
	} {
		if response := serveCommentRoute(mux, request.method, request.path); response.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s, want 404", request.method, request.path, response.Code, response.Body.String())
		}
	}
}

// An agent comment that a run wrote is withdrawn by undoing that run, so the
// delete route refuses it and says so. An agent comment that no run wrote
// has no such undo: the analyst may delete it.
func TestCommentRoutesRefuseAnAgentCommentOfARun(t *testing.T) {
	handler := newAPIContractHandler(t)
	mux := http.NewServeMux()
	registerCaseAPIRoutes(mux, handler, false)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 2})
	if err != nil || len(result.Events) != 2 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	ofRun, withoutRun := result.Events[0].EventID, result.Events[1].EventID
	if err := handler.annotations.AddCommentWithProvenance(ofRun, "[AI agent] beacon", storage.AnnotationProvenance{
		RunID: "run-7", ScenarioID: "triage",
	}); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(withoutRun, "external client note", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	response := serveCommentRoute(mux, http.MethodDelete, commentRoute(ofRun, onlyComment(t, handler.annotations, ofRun), ""))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "run-7") ||
		!strings.Contains(response.Body.String(), "undo") {
		t.Fatalf("delete of a run's comment = %d %s, want 409 naming the run and its undo", response.Code, response.Body.String())
	}
	onlyComment(t, handler.annotations, ofRun)

	response = serveCommentRoute(mux, http.MethodDelete, commentRoute(withoutRun, onlyComment(t, handler.annotations, withoutRun), ""))
	if response.Code != http.StatusOK {
		t.Fatalf("delete of an agent comment without a run = %d %s", response.Code, response.Body.String())
	}
	if comments, err := handler.annotations.GetComments(withoutRun); err != nil || len(comments) != 0 {
		t.Fatalf("comments after the deletion = %#v, %v; want none", comments, err)
	}
}

// The scan-removal guard counts only live references: a deleted comment and
// a reverted assessment block nothing. A live reference of every kind is
// named with its count and what releases it. Removing the scan leaves the
// deleted comment where no restore can bring it back.
func TestScanRemovalNamesLiveReferencesAndIgnoresDeletedOnes(t *testing.T) {
	service, runtime, _, mux, eventID, preview := newConcurrentScanRemovalFixture(t)
	scanRef := preview.Scan.ScanRef
	annotations := runtime.annotations
	check := func() scanRemovalPreviewDTO {
		t.Helper()
		checked, err := service.previewScanRemoval(context.Background(), scanRef, true)
		if err != nil {
			t.Fatalf("previewScanRemoval() error = %v", err)
		}
		return checked
	}

	selection, err := annotations.CreateSelection("triage")
	if err != nil {
		t.Fatal(err)
	}
	assessment := storage.AIAssessment{
		EventID: eventID, RunID: "run-live", ScenarioID: "triage",
		Verdict: storage.AIAssessmentVerdictSuspicious, Confidence: 0.6,
		Summary: "Unusual parent process.", EvidenceEventIDs: []string{eventID},
	}
	for _, write := range []func() error{
		func() error { return annotations.AddComment(eventID, "remove me") },
		func() error { return annotations.AddTag(eventID, "review", storage.AnnotationCategoryHuman) },
		func() error { return annotations.AddToSelection(selection, eventID) },
		func() error { _, err := annotations.ConfirmCaseEvent(eventID, "suspicious", ""); return err },
		func() error { _, _, err := annotations.UpsertAIAssessmentWithOutcome(assessment); return err },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	blocked := check()
	for _, want := range []string{
		"Saved work refers to 1 event from this scan",
		"1 with comments", "1 with analyst tags or bookmarks", "1 in saved selections",
		"1 with an analyst verdict", "1 with AI run results",
	} {
		if blocked.Removable || !strings.Contains(blocked.BlockingReason, want) {
			t.Fatalf("blocked preview = %#v, want a reason with %q", blocked, want)
		}
	}

	// Release every reference but the comment: the comment then blocks alone.
	if _, err := annotations.RestoreCaseEvent(eventID); err != nil {
		t.Fatal(err)
	}
	for _, release := range []func() error{
		func() error { return annotations.DeleteTag(eventID, "review") },
		func() error { return annotations.RemoveFromSelection(selection, eventID) },
		func() error { _, err := annotations.RevertAgentAnnotations("run-live"); return err },
	} {
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
	commentID := int64(0)
	comments, err := annotations.GetComments(eventID)
	if err != nil {
		t.Fatal(err)
	}
	for _, comment := range comments {
		if comment.Comment == "remove me" {
			commentID = comment.ID
		}
	}
	blocked = check()
	if blocked.Removable || blocked.AnnotationReferences != 1 ||
		!strings.Contains(blocked.BlockingReason, "1 with comments (delete them") ||
		strings.Contains(blocked.BlockingReason, "AI run results") || strings.Contains(blocked.BlockingReason, "verdict") {
		t.Fatalf("preview with the comment alone = %#v", blocked)
	}

	if response := serveCommentRoute(mux, http.MethodDelete, commentRoute(eventID, commentID, "")); response.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", response.Code, response.Body.String())
	}
	removable := check()
	if !removable.Removable || removable.AnnotationReferences != 0 || removable.ConfirmationToken == "" {
		t.Fatalf("preview after the deletion = %#v, want removable", removable)
	}
	if _, _, err := service.removeScan(context.Background(), scanRef, removable.ConfirmationToken); err != nil {
		t.Fatalf("removeScan() error = %v", err)
	}
	if response := serveCommentRoute(mux, http.MethodPost, commentRoute(eventID, commentID, "/restore")); response.Code != http.StatusNotFound {
		t.Fatalf("restore after the scan removal = %d %s, want 404", response.Code, response.Body.String())
	}
}
