package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestAPIQuerySnapshotReadsFreshMetadataAndRejectsStaleVersion(t *testing.T) {
	handler := newAPIContractHandler(t)
	meta, err := timeline.LoadCaseMeta(handler.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	meta.CaseName = "fresh-live-name"
	if err := meta.Save(handler.caseDir); err != nil {
		t.Fatal(err)
	}

	wrapped := handler.WithQuerySnapshot(http.HandlerFunc(handler.HandleMeta))
	response := httptest.NewRecorder()
	wrapped.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusOK || response.Header().Get(dataVersionHeader) != "1" {
		t.Fatalf("fresh request status/header = %d/%q", response.Code, response.Header().Get(dataVersionHeader))
	}
	var body struct {
		CaseName    string `json:"case_name"`
		DataVersion uint64 `json:"data_version"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.CaseName != "fresh-live-name" || body.DataVersion != 1 {
		t.Fatalf("fresh metadata response = %#v", body)
	}

	if _, err := handler.query.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}
	stale := httptest.NewRecorder()
	wrapped.ServeHTTP(stale, httptest.NewRequest(http.MethodGet, "/api/meta?data_version=1", nil))
	if stale.Code != http.StatusConflict || stale.Header().Get(dataVersionHeader) != "2" {
		t.Fatalf("stale request status/header = %d/%q", stale.Code, stale.Header().Get(dataVersionHeader))
	}
}
