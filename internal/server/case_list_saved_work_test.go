package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// listedSavedWork lists the cases and returns each one's saved_work, nil for
// a case without it.
func listedSavedWork(t *testing.T, handler http.Handler) map[string]*storage.CaseWorkCounts {
	t.Helper()
	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/cases status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var cases []caseSummary
	decodeSetupResponse(t, response, &cases)
	listed := map[string]*storage.CaseWorkCounts{}
	for _, entry := range cases {
		listed[entry.Name] = entry.SavedWork
	}
	return listed
}

func addCaseTag(t *testing.T, caseDir, eventID, tag string) {
	t.Helper()
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddTag(eventID, tag, storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}
}

// The case list says how much work each case holds: a case nobody touched
// since its import counts nothing, and that is told apart from a case whose
// work was not counted.
func TestCaseListCountsTheSavedWorkOfEachCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	for _, name := range []string{"untouched", "worked-on"} {
		writeListedCase(t, host.casesDir, name, &timeline.CaseMeta{CaseName: name})
	}
	worked := filepath.Join(host.casesDir, "worked-on")
	addCaseTag(t, worked, "event-1", "lateral")

	listed := listedSavedWork(t, handler)
	if listed["untouched"] == nil || *listed["untouched"] != (storage.CaseWorkCounts{}) {
		t.Fatalf("untouched case: saved work = %+v, want counts of zero", listed["untouched"])
	}
	if listed["worked-on"] == nil || *listed["worked-on"] != (storage.CaseWorkCounts{Tags: 1}) {
		t.Fatalf("worked-on case: saved work = %+v, want one tag", listed["worked-on"])
	}
	// Counting creates nothing in a case without databases.
	if _, err := os.Lstat(filepath.Join(host.casesDir, "untouched", "annotations.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the list created the annotations database: %v", err)
	}

	// A change of the case's databases is counted on the next list.
	addCaseTag(t, worked, "event-2", "persistence")
	if listed := listedSavedWork(t, handler); listed["worked-on"] == nil || listed["worked-on"].Tags != 2 {
		t.Fatalf("worked-on case after another tag: saved work = %+v, want two tags", listed["worked-on"])
	}
}

// The counts are kept while the case's databases stay as they are, so that
// the list, which the start page loads again and again, opens no database.
func TestCaseListCountsACaseOnlyWhenItsDatabasesChanged(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "kept", &timeline.CaseMeta{CaseName: "kept"})
	caseDir := filepath.Join(host.casesDir, "kept")
	addCaseTag(t, caseDir, "event-1", "lateral")
	if listed := listedSavedWork(t, handler); listed["kept"] == nil || listed["kept"].Tags != 1 {
		t.Fatalf("first list: saved work = %+v, want one tag", listed["kept"])
	}

	// Stand-in counts show whether the next list counted again.
	host.caseWorkMu.Lock()
	cached := host.caseWork[caseDir]
	cached.counts.Tags = 41
	host.caseWork[caseDir] = cached
	host.caseWorkMu.Unlock()
	if listed := listedSavedWork(t, handler); listed["kept"] == nil || listed["kept"].Tags != 41 {
		t.Fatalf("second list: saved work = %+v, want the kept counts", listed["kept"])
	}

	// A deleted case leaves nothing behind.
	if err := os.RemoveAll(caseDir); err != nil {
		t.Fatal(err)
	}
	listedSavedWork(t, handler)
	host.caseWorkMu.Lock()
	left := len(host.caseWork)
	host.caseWorkMu.Unlock()
	if left != 0 {
		t.Fatalf("kept counts after the case was deleted: %d, want none", left)
	}
}

// The databases of a case that another process has open are not read.
func TestCaseListDoesNotCountACaseOpenElsewhere(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "open-elsewhere", &timeline.CaseMeta{CaseName: "open-elsewhere"})
	caseDir := filepath.Join(host.casesDir, "open-elsewhere")
	addCaseTag(t, caseDir, "event-1", "lateral")
	holdCaseLock(t, caseDir)

	listed := listedSavedWork(t, handler)
	if work, ok := listed["open-elsewhere"]; !ok || work != nil {
		t.Fatalf("case open elsewhere: listed = %v, saved work = %+v; want it listed without counts", ok, work)
	}
}
