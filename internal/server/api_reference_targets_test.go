package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestHandleReferenceTargetsResolvesExactCaseInsensitiveObjectID(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 3})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	want := result.Events[0]
	if err := handler.annotations.AddTag(want.EventID, "reference-match", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddComment(want.EventID, "follow this reference"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmark(want.EventID, "important reference"); err != nil {
		t.Fatal(err)
	}

	targetID := "  " + strings.ToUpper(want.ObjectID) + "  "
	res := httptest.NewRecorder()
	handler.HandleReferenceTargets(res, httptest.NewRequest(
		http.MethodGet,
		"/api/reference-targets?target_id="+url.QueryEscape(targetID),
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}

	var response referenceTargetResponse
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.TargetID != strings.TrimSpace(targetID) {
		t.Fatalf("target_id = %q, want trimmed %q", response.TargetID, strings.TrimSpace(targetID))
	}
	if response.HasMore {
		t.Fatal("has_more = true, want false")
	}
	if len(response.Events) != 1 || response.Events[0].EventID != want.EventID {
		t.Fatalf("events = %#v, want exact match %q", response.Events, want.EventID)
	}
	got := response.Events[0]
	if len(got.Tags) != 1 || got.Tags[0] != "reference-match" {
		t.Fatalf("tags = %#v, want reference-match", got.Tags)
	}
	if !got.Bookmarked || got.CommentCount != 1 {
		t.Fatalf("annotation summary = bookmarked:%t comments:%d, want true/1", got.Bookmarked, got.CommentCount)
	}
}

func TestHandleReferenceTargetsResolvesEventIDAndRejectsPartialObjectID(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	want := result.Events[0]

	request := func(targetID string) referenceTargetResponse {
		t.Helper()
		res := httptest.NewRecorder()
		handler.HandleReferenceTargets(res, httptest.NewRequest(
			http.MethodGet,
			"/api/reference-targets?target_id="+url.QueryEscape(targetID),
			nil,
		))
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
		var response referenceTargetResponse
		if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return response
	}

	byEventID := request(strings.ToUpper(want.EventID))
	if len(byEventID.Events) != 1 || byEventID.Events[0].EventID != want.EventID {
		t.Fatalf("event ID match = %#v, want %q", byEventID.Events, want.EventID)
	}

	partial := request(strings.TrimSuffix(want.ObjectID, ".exe"))
	if len(partial.Events) != 0 || partial.HasMore {
		t.Fatalf("partial match = %#v, want no events", partial)
	}
}

func TestHandleReferenceTargetsReportsHasMore(t *testing.T) {
	const sharedTarget = `file:C:\Temp\shared.exe`
	handler := newReferenceTargetTestHandler(t, `{"id":"file:C:\\Temp\\shared.exe","object":{"type":"file","path":"C:\\Temp\\shared.exe"},"timestamps":{"CREATED":"2026-01-08T14:00:07Z","MODIFIED":"2026-01-08T14:01:07Z","ACCESSED":"2026-01-08T14:02:07Z"},"reasons":[{"signature":{"score":80}}]}`+"\n")

	res := httptest.NewRecorder()
	handler.HandleReferenceTargets(res, httptest.NewRequest(
		http.MethodGet,
		"/api/reference-targets?target_id="+url.QueryEscape(sharedTarget)+"&limit=2",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	var response referenceTargetResponse
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response.Events) != 2 || !response.HasMore {
		t.Fatalf("response = %#v, want two events and has_more", response)
	}
}

func TestHandleReferenceTargetsValidatesQuery(t *testing.T) {
	handler := newAPIContractHandler(t)
	for _, query := range []string{"", "target_id=+", "target_id=file&limit=0", "target_id=file&limit=101"} {
		t.Run(query, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.HandleReferenceTargets(res, httptest.NewRequest(
				http.MethodGet,
				"/api/reference-targets?"+query,
				nil,
			))
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func newReferenceTargetTestHandler(t *testing.T, auditContent string) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(auditContent), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "reference-target-api",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}); err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	return NewAPIHandler(query, annotations, caseDir, nil)
}
