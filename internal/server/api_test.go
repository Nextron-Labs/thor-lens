package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestHandleEventsRejectsInvalidFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	tests := []string{
		"limit=0",
		"offset=-1",
		"min_score=NaN",
		"bookmarked=yes",
		"object_type_mode=invalid",
		"from=not-a-time",
		"from=2026-01-09T00%3A00%3A00Z&to=2026-01-08T00%3A00%3A00Z",
	}
	for _, query := range tests {
		t.Run(query, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/events?"+query, nil)
			res := httptest.NewRecorder()
			handler.HandleEvents(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
			}
		})
	}
}

func TestHandleEventsReturnsExactHasMore(t *testing.T) {
	handler := newAPIContractHandler(t)

	res := httptest.NewRecorder()
	handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?limit=2", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("first page status = %d body=%s", res.Code, res.Body.String())
	}
	var first storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode first page: %v", err)
	}
	if len(first.Events) != 2 || !first.HasMore {
		t.Fatalf("first page = %#v, want 2 events and has_more", first)
	}

	res = httptest.NewRecorder()
	handler.HandleEvents(res, httptest.NewRequest(http.MethodGet, "/api/events?limit=2&offset=2", nil))
	var second storage.EventsResult
	if err := json.Unmarshal(res.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second page: %v", err)
	}
	if len(second.Events) != 1 || second.HasMore {
		t.Fatalf("second page = %#v, want 1 event and no more pages", second)
	}
}

func TestAnnotationWritesValidateBodyAndEvent(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 1})
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("get fixture event: result=%#v err=%v", result, err)
	}
	eventID := result.Events[0].EventID

	request := httptest.NewRequest(http.MethodPost, "/api/event/"+eventID+"/tags", bytes.NewBufferString(`{"tag":"suspicious","unknown":true}`))
	request.SetPathValue("id", eventID)
	res := httptest.NewRecorder()
	handler.HandleAddTag(res, request)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", res.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/event/not-an-id/comments", bytes.NewBufferString(`{"comment":"test"}`))
	request.SetPathValue("id", "not-an-id")
	res = httptest.NewRecorder()
	handler.HandleAddComment(res, request)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid event ID status = %d, want 400", res.Code)
	}
}

func TestSelectionEndpointsRejectMissingSelectionAndEvent(t *testing.T) {
	handler := newAPIContractHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/api/selections/999/events", bytes.NewBufferString(`{"event_id":"0000000000000000"}`))
	request.SetPathValue("id", "999")
	res := httptest.NewRecorder()
	handler.HandleAddToSelection(res, request)
	if res.Code != http.StatusNotFound {
		t.Fatalf("missing selection status = %d, want 404; body=%s", res.Code, res.Body.String())
	}
}

func newAPIContractHandler(t *testing.T) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	file, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	for i, score := range []int{70, 80, 90} {
		line := fmt.Sprintf(`{"id":"file:C:\\Temp\\file-%d.exe","object":{"type":"file","path":"C:\\Temp\\file-%d.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:0%d:07Z"},"reasons":[{"signature":{"score":%d}}]}`+"\n", i, i, i, score)
		if _, err := file.WriteString(line); err != nil {
			file.Close()
			t.Fatalf("write fixture: %v", err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	_, err = importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "api-contract",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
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
