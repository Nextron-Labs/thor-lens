package server

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestCaseExportsPreserveSemanticTimeAndSourceProvenance(t *testing.T) {
	ts := time.Date(2026, 8, 22, 9, 0, 0, 0, time.UTC)
	observedAt := ts.Add(2 * time.Hour)
	event := storage.EventRow{
		EventID: "1234567890abcdef", Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED",
		ObservedAt: &observedAt, TimeBasis: "artifact", ObjectType: "file", Title: "evidence",
		Module: "Filescan", ScanID: "scan-1", RecordKind: "assessment",
		SourceFile: "host-1.jsonl", SourceLine: 73,
	}
	csvBytes, err := buildCaseCSV([]storage.EventRow{event}, caseEventsSelection{})
	if err != nil {
		t.Fatalf("buildCaseCSV() error = %v", err)
	}
	records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	columns := make(map[string]string, len(records[0]))
	for i, heading := range records[0] {
		columns[heading] = records[1][i]
	}
	for heading, want := range map[string]string{
		"Observed At (UTC)": observedAt.Format(time.RFC3339Nano),
		"Time Basis":        "artifact",
		"Record Kind":       "assessment",
		"Module":            "Filescan",
		"Scan ID":           "scan-1",
		"Source File":       "host-1.jsonl",
		"Source Line":       "73",
	} {
		if columns[heading] != want {
			t.Fatalf("CSV %s = %q, want %q", heading, columns[heading], want)
		}
	}
	htmlBytes, err := buildCaseHTML("semantic", []storage.EventRow{event}, caseEventsSelection{}, observedAt)
	if err != nil {
		t.Fatalf("buildCaseHTML() error = %v", err)
	}
	for _, want := range []string{"Time basis:</strong> artifact", "Observed:</strong> 2026-08-22T11:00:00Z", "Source:</strong> host-1.jsonl:73"} {
		if !strings.Contains(string(htmlBytes), want) {
			t.Fatalf("HTML export missing %q", want)
		}
	}
}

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

func TestHandleCaseEventsExportUsesRequestedSortDirection(t *testing.T) {
	handler := newAPIContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{
		SortBy: "timestamp",
		Limit:  3,
	})
	if err != nil || len(result.Events) != 3 {
		t.Fatalf("get fixture events: result=%#v err=%v", result, err)
	}
	for _, event := range result.Events {
		if err := handler.annotations.AddTag(
			event.EventID,
			"case-sort",
			storage.AnnotationCategoryHuman,
		); err != nil {
			t.Fatal(err)
		}
	}

	res := httptest.NewRecorder()
	handler.HandleCaseEventsExport(res, httptest.NewRequest(
		http.MethodGet,
		"/api/case-events/export?format=csv&sort_direction=asc",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	body := bytes.TrimPrefix(res.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("csv rows = %d, want header plus three events", len(records))
	}
	for index := 2; index < len(records); index++ {
		if records[index-1][0] >= records[index][0] {
			t.Fatalf("timestamps are not oldest first: %q >= %q", records[index-1][0], records[index][0])
		}
	}
}

func TestCaseExportCommentTextHidesLegacyScoreShadowPrefix(t *testing.T) {
	comment := storage.Comment{
		EventID:  "child-1",
		Comment:  "[AI agent] Correlated with seed seed-1 via same_source_log; parent seed-1; evidence seed-1, child-1. Score-shadow child verified against seed seed-1: same_source_log access.log, line distance 2. AnyDesk was downloaded and silently installed through the webshell.",
		Category: storage.AnnotationCategoryAgent,
		Provenance: &storage.AnnotationProvenance{
			SeedEventID:      "seed-1",
			ParentEventID:    "seed-1",
			RelationType:     "same_source_log",
			EvidenceEventIDs: []string{"seed-1", "child-1"},
			GateVersion:      storage.AnnotationGateScoreShadowV1,
		},
	}

	if got, want := caseExportCommentText(comment), "Same source log access.log, line distance 2. AnyDesk was downloaded and silently installed through the webshell."; got != want {
		t.Fatalf("caseExportCommentText() = %q, want %q", got, want)
	}
}

// A spreadsheet reads a cell that starts with =, +, -, @, a tab or a carriage
// return as a formula. Every text cell, whether it holds evidence, an
// annotation or AI text, is written with a leading apostrophe then, so it
// opens as the text it is. The numbers the export formats itself are written
// as they are: a negative score stays a number.
func TestCaseCSVNeutralizesFormulaCells(t *testing.T) {
	human, agent := storage.AnnotationCategoryHuman, storage.AnnotationCategoryAgent
	selection := caseEventsSelection{
		AnnotationTypes: []string{"comment", "tag", "bookmark", "assessment"},
		Categories:      []string{human, agent},
	}
	// Formatted by the export from times, numbers and fixed labels.
	notText := map[string]bool{
		"Timestamp (UTC)": true, "Observed At (UTC)": true, "Human Disposition": true,
		"Score": true, "Source Line": true, "AI Confidence": true,
	}
	numbers := map[string]string{"Score": "-5", "Source Line": "7", "AI Confidence": "0.50"}
	for _, tc := range []struct {
		name  string
		value string
		want  string
		// Comments are trimmed before they are written.
		wantComment string
	}{
		{"equals", "=1+1", "'=1+1", "'=1+1"},
		{"plus", "+1+1", "'+1+1", "'+1+1"},
		{"minus", "-1+1", "'-1+1", "'-1+1"},
		{"at", "@SUM(1,1)", "'@SUM(1,1)", "'@SUM(1,1)"},
		{"tab", "\t=1+1", "'\t=1+1", "'=1+1"},
		{"carriage return", "\r=1+1", "'\r=1+1", "'=1+1"},
		{"equals after the first character", "1=1+1", "1=1+1", "1=1+1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := storage.EventRow{
				EventID: tc.value, TimeKind: tc.value, Score: -5, ObjectType: tc.value,
				Title: tc.value, Entity: tc.value, Hostname: tc.value, TimeBasis: tc.value,
				RecordKind: tc.value, Module: tc.value, ScanID: tc.value, SourceFile: tc.value,
				SourceLine: 7, CaseLane: tc.value,
				Comments:   []storage.Comment{{Comment: tc.value, Category: human}, {Comment: tc.value, Category: agent}},
				TagDetails: []storage.Tag{{Name: tc.value, Category: human}, {Name: tc.value, Category: agent}},
				Bookmarks:  []storage.Bookmark{{Label: tc.value, Category: human}, {Label: tc.value, Category: agent}},
				AIAssessments: []storage.AIAssessment{{
					Verdict: tc.value, Confidence: 0.5, Summary: tc.value, EvidenceEventIDs: []string{tc.value},
				}},
			}
			csvBytes, err := buildCaseCSV([]storage.EventRow{event}, selection)
			if err != nil {
				t.Fatalf("buildCaseCSV() error = %v", err)
			}
			records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
			if err != nil {
				t.Fatalf("parse CSV: %v", err)
			}
			for i, heading := range records[0] {
				got := records[1][i]
				want := tc.want
				switch {
				case numbers[heading] != "":
					want = numbers[heading]
				case notText[heading]:
					continue
				case heading == "Human Comments" || heading == "AI Comments":
					want = tc.wantComment
				}
				if got != want {
					t.Errorf("CSV %s = %q, want %q", heading, got, want)
				}
			}
		})
	}
}
