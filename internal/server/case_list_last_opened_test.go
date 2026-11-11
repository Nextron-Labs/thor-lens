package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// listedLastOpened lists the cases and returns each one's last_opened, nil
// for a case without it.
func listedLastOpened(t *testing.T, handler http.Handler) map[string]*time.Time {
	t.Helper()
	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/cases status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var cases []map[string]json.RawMessage
	decodeSetupResponse(t, response, &cases)
	listed := map[string]*time.Time{}
	for _, entry := range cases {
		var name string
		if err := json.Unmarshal(entry["name"], &name); err != nil {
			t.Fatalf("case name %s: %v", entry["name"], err)
		}
		listed[name] = nil
		raw, ok := entry["last_opened"]
		if !ok {
			continue
		}
		var opened time.Time
		if err := json.Unmarshal(raw, &opened); err != nil {
			t.Fatalf("last_opened of %s = %s: %v", name, raw, err)
		}
		listed[name] = &opened
	}
	return listed
}

// A service takes the case lock, and writes its owner into the lock file,
// every time it opens a case, so the file's modification time is when the
// case was last opened. A case without the file has never been opened by a
// service that locks cases, and the list leaves last_opened out.
func TestCaseListReportsWhenEachCaseWasLastOpened(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "opened-before", &timeline.CaseMeta{CaseName: "opened-before"})
	writeListedCase(t, host.casesDir, "never-opened", &timeline.CaseMeta{CaseName: "never-opened"})
	writeListedCase(t, host.casesDir, "lock-is-a-directory", &timeline.CaseMeta{CaseName: "lock-is-a-directory"})

	openedBefore := time.Date(2026, time.November, 10, 8, 30, 0, 0, time.UTC)
	lockPath := filepath.Join(host.casesDir, "opened-before", caseLockFileName)
	if err := os.WriteFile(lockPath, []byte("pid=1 started=2026-11-10T08:30:00Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(lockPath, openedBefore, openedBefore); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(host.casesDir, "lock-is-a-directory", caseLockFileName), 0o700); err != nil {
		t.Fatal(err)
	}

	listed := listedLastOpened(t, handler)
	if got := listed["opened-before"]; got == nil || !got.Equal(openedBefore) || got.Location() != time.UTC {
		t.Errorf("last_opened of opened-before = %v, want %v in UTC", got, openedBefore)
	}
	for _, name := range []string{"never-opened", "lock-is-a-directory"} {
		if got, ok := listed[name]; !ok || got != nil {
			t.Errorf("%s: listed = %v, last_opened = %v; want it listed without last_opened", name, ok, got)
		}
	}

	// Opening a case through the service records the time it was opened.
	const caseName = "opened-now"
	before := time.Now().Add(-2 * time.Second)
	response := serveSetupRequest(handler, newMultipartImportRequest(t, caseName, "tiny-audit.jsonl", setupTestAuditTrailLine+"\n", true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("import status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if completed := waitForSetupImport(t, handler, accepted.ID); completed.Status != "completed" {
		t.Fatalf("import = %#v, want completed", completed)
	}
	if state := host.appState(); state.ActiveCase == nil || state.ActiveCase.Name != caseName {
		t.Fatalf("active case after the import = %#v, want %s", state.ActiveCase, caseName)
	}
	after := time.Now().Add(2 * time.Second)
	if got := listedLastOpened(t, handler)[caseName]; got == nil || got.Before(before) || got.After(after) {
		t.Errorf("last_opened of %s = %v, want between %v and %v", caseName, got, before, after)
	}
}
