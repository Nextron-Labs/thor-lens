package server

import (
	"bytes"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

var updateCaseExportGolden = flag.Bool("update-case-export-golden", false, "rewrite testdata/case_export_golden.* from the current output")

// caseExportGoldenLog has evidence on three days and one untimed event. Titles
// and paths start like spreadsheet formulas and hold HTML markup, so the
// golden files also pin the CSV formula neutralisation and the HTML escaping.
const caseExportGoldenLog = `{"id":"file:C:\\Temp\\=cmd.exe","object":{"type":"file","path":"C:\\Temp\\=cmd.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:00:07Z"},"reasons":[{"signature":{"score":70}}]}
{"id":"file:C:\\Temp\\<b>bold & \"co\".exe","object":{"type":"file","path":"C:\\Temp\\<b>bold & \"co\".exe"},"timestamps":{"MODIFIED":"2026-01-08T18:30:00Z"},"reasons":[{"signature":{"score":90}}]}
{"id":"file:C:\\Temp\\+plus.dll","object":{"type":"file","path":"C:\\Temp\\+plus.dll"},"timestamps":{"CREATED":"2026-01-09T03:00:00Z"},"reasons":[{"signature":{"score":80}}]}
{"id":"file:C:\\Temp\\@at.ps1","object":{"type":"file","path":"C:\\Temp\\@at.ps1"},"timestamps":{"CREATED":"2026-01-09T03:00:00Z"},"reasons":[{"signature":{"score":60}}]}
{"id":"file:C:\\Temp\\-minus.bat","object":{"type":"file","path":"C:\\Temp\\-minus.bat"},"timestamps":{"MODIFIED":"2026-01-10T12:00:00Z"},"reasons":[{"signature":{"score":75}}]}
{"id":"file:C:\\Temp\\untimed.txt","object":{"type":"file","path":"C:\\Temp\\untimed.txt"},"reasons":[{"signature":{"score":50}}]}
{"id":"file:C:\\Temp\\dismissed.exe","object":{"type":"file","path":"C:\\Temp\\dismissed.exe"},"timestamps":{"MODIFIED":"2026-01-09T09:00:00Z"},"reasons":[{"signature":{"score":65}}]}
`

// newCaseExportGoldenHandler imports caseExportGoldenLog and annotates it:
// analyst tags, comments, a bookmark and a confirmation, agent comments and
// tags, a malicious AI assessment and a dismissal. The lanes it leaves
// (actionable and needs review, one event dismissed) do not depend on how a
// benign verdict is weighed.
func newCaseExportGoldenHandler(t *testing.T) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(caseExportGoldenLog), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "case-export-golden", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	handler := NewAPIHandler(query, annotations, caseDir, nil)

	events, err := query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string, len(events.Events))
	for _, event := range events.Events {
		ids[event.Title] = event.EventID
	}
	id := func(title string) string {
		t.Helper()
		if ids[title] == "" {
			t.Fatalf("no fixture event is titled %q; titles: %v", title, ids)
		}
		return ids[title]
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(annotations.AddTag(id("=cmd.exe"), "=SUM(A1)", storage.AnnotationCategoryHuman))
	must(annotations.AddCommentWithCategory(id("=cmd.exe"), "Line one\nline two <i>emphasis</i>", storage.AnnotationCategoryHuman))
	must(annotations.SetBookmark(id("=cmd.exe"), "@mention"))
	must(annotations.AddCommentWithCategory(id(`<b>bold & "co".exe`), `agent correlation <script>alert("x")</script>`, storage.AnnotationCategoryAgent))
	must(annotations.AddTag(id(`<b>bold & "co".exe`), "+agent", storage.AnnotationCategoryAgent))
	must(annotations.AddTag(id("+plus.dll"), "lateral", storage.AnnotationCategoryAgent))
	_, _, err = annotations.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
		EventID: id("+plus.dll"), RunID: "run-1", ScenarioID: "scenario-1", ScenarioVersion: "2",
		Verdict: storage.AIAssessmentVerdictMalicious, Confidence: 0.9, Provider: "provider", Model: "model",
		Summary: `-dangerous "quoted" <tag>`, EvidenceEventIDs: []string{id("+plus.dll"), id("=cmd.exe")},
	})
	must(err)
	must(annotations.AddCommentWithCategory(id("@at.ps1"), "=HYPERLINK(\"x\")", storage.AnnotationCategoryAgent))
	_, err = annotations.ConfirmCaseEvent(id("-minus.bat"), storage.AIAssessmentVerdictMalicious, "confirmed & checked")
	must(err)
	must(annotations.AddCommentWithCategory(id("untimed.txt"), "untimed but relevant", storage.AnnotationCategoryHuman))
	_, err = annotations.DismissCaseEvent(id("dismissed.exe"), "duplicate", "")
	must(err)
	return handler
}

// generatedAtPattern matches the time an HTML report names as its creation
// time, which differs from run to run.
var generatedAtPattern = regexp.MustCompile(`Generated \d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC`)

// The case export answers byte for byte as the golden files from before it was
// streamed in pages say, in both formats.
func TestCaseExportMatchesGolden(t *testing.T) {
	handler := newCaseExportGoldenHandler(t)
	routes := newCaseAPIHandler(handler, false)
	for _, test := range []struct{ name, query string }{
		{"open.csv", "format=csv"},
		{"open.html", "format=html"},
		{"actionable-asc.html", "format=html&lane=actionable&sort_direction=asc"},
		{"dismissed.csv", "format=csv&lane=dismissed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/case-events/export?"+test.query, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("export %s = %d %s", test.query, response.Code, response.Body.String())
			}
			got := generatedAtPattern.ReplaceAll(response.Body.Bytes(), []byte("Generated 2026-01-01 00:00:00 UTC"))
			golden := filepath.Join("testdata", "case_export_golden."+test.name)
			if *updateCaseExportGolden {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read golden (rewrite it with -update-case-export-golden): %v", err)
			}
			if !bytes.Equal(got, want) {
				at := 0
				for at < len(got) && at < len(want) && got[at] == want[at] {
					at++
				}
				t.Errorf("export %s differs from %s at byte %d of %d (golden %d):\n got: %q\nwant: %q",
					test.query, golden, at, len(got), len(want), excerpt(got, at), excerpt(want, at))
			}
		})
	}
}

// excerpt returns up to 80 bytes of data around offset at.
func excerpt(data []byte, at int) string {
	start, end := max(0, at-40), min(len(data), at+40)
	return strings.ToValidUTF8(string(data[start:end]), "?")
}
