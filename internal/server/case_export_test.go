package server

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestHandleCaseEventsExportCSVUsesActiveFilters(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 2})
	if err != nil || len(result.Events) != 2 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	if err := handler.annotations.AddTag(
		result.Events[0].EventID,
		"human-tag",
		storage.AnnotationCategoryHuman,
	); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(
		result.Events[1].EventID,
		"agent correlation",
		storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	handler.HandleCaseEventsExport(res, httptest.NewRequest(
		http.MethodGet,
		"/api/case-events/export?format=csv&types=comment&categories=agent",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	if contentType := res.Header().Get("Content-Type"); contentType != "text/csv; charset=utf-8" {
		t.Fatalf("content type = %q", contentType)
	}
	if disposition := res.Header().Get("Content-Disposition"); !strings.Contains(disposition, "api-contract-case-") || !strings.HasSuffix(disposition, `.csv"`) {
		t.Fatalf("content disposition = %q", disposition)
	}

	body := bytes.TrimPrefix(res.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("csv rows = %d, want header plus one event", len(records))
	}
	if got := records[1][9]; got != "agent correlation" {
		t.Fatalf("AI comments = %q", got)
	}
	if strings.Contains(res.Body.String(), "human-tag") {
		t.Fatal("CSV included a human tag outside the active filter")
	}
}

func TestHandleCaseEventsExportHTMLIsStandaloneAndEscaped(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 2})
	if err != nil || len(result.Events) != 2 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	if err := handler.annotations.AddTag(
		result.Events[0].EventID,
		"human-tag",
		storage.AnnotationCategoryHuman,
	); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(
		result.Events[1].EventID,
		`agent correlation <script>alert("x")</script>`,
		storage.AnnotationCategoryAgent,
	); err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	handler.HandleCaseEventsExport(res, httptest.NewRequest(
		http.MethodGet,
		"/api/case-events/export?format=html",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	if contentType := res.Header().Get("Content-Type"); contentType != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", contentType)
	}
	body := res.Body.String()
	for _, expected := range []string{
		"<!doctype html>",
		"api-contract",
		"All annotations",
		"human-tag",
		"agent correlation",
		"&lt;script&gt;",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("HTML report missing %q", expected)
		}
	}
	if strings.Contains(body, `<script>alert("x")</script>`) {
		t.Fatal("HTML report contains an unescaped script element")
	}
}

func TestHandleCaseEventsExportRejectsInvalidFormat(t *testing.T) {
	handler := newAPIContractHandler(t)
	res := httptest.NewRecorder()
	handler.HandleCaseEventsExport(res, httptest.NewRequest(
		http.MethodGet,
		"/api/case-events/export?format=pdf",
		nil,
	))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", res.Code, res.Body.String())
	}
}
