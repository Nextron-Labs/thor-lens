package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// `thorlens import --replace` keeps the previous case in a hidden sibling named
// .replaced-<case>-<UTC time>[-<n>]. The launcher must neither list it as a
// second case nor open or remove it.
func TestCaseHostIgnoresPreviousCasesKeptByImportReplace(t *testing.T) {
	host, handler := newSetupTestHost(t)
	meta := &timeline.CaseMeta{
		CaseName:     "demo",
		ImportTime:   time.Date(2026, time.October, 22, 10, 15, 0, 0, time.UTC),
		InputLines:   1,
		TimelineRows: 1,
	}
	kept := []string{".replaced-demo-20261022T101500Z", ".replaced-demo-20261022T101500Z-2"}
	// Each kept directory is a complete case with its analyst stores. The
	// control has the same content under a name without the leading dot: it is
	// listed, so the dot is the only reason the kept directories are not.
	control := "replaced-demo-20261022T101500Z"
	for _, name := range append([]string{"demo", control}, kept...) {
		writeListedCase(t, host.casesDir, name, meta)
		for _, store := range []string{"annotations.sqlite", "agent_status.sqlite"} {
			if err := os.WriteFile(filepath.Join(host.casesDir, name, store), []byte("notes"), 0o600); err != nil {
				t.Fatalf("write %s in %s: %v", store, name, err)
			}
		}
	}

	listed, err := host.listCases()
	if err != nil {
		t.Fatalf("listCases() error = %v", err)
	}
	var names []string
	for _, summary := range listed {
		names = append(names, summary.Name)
	}
	sort.Strings(names)
	if got, want := strings.Join(names, ","), "demo,"+control; got != want {
		t.Fatalf("listCases() = %s, want %s", got, want)
	}

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/cases status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var cases []caseSummary
	decodeSetupResponse(t, response, &cases)
	for _, summary := range cases {
		if strings.HasPrefix(summary.Name, ".") {
			t.Errorf("GET /api/cases lists the hidden directory %q", summary.Name)
		}
	}
	if len(cases) != 2 {
		t.Errorf("GET /api/cases = %d cases, want demo and %s", len(cases), control)
	}

	for _, name := range kept {
		activate := httptest.NewRequest(http.MethodPost, "/api/cases/"+name+"/activate", nil)
		activate.Header.Set(setupRequestHeader, "1")
		if response := serveSetupRequest(handler, activate); response.Code != http.StatusBadRequest {
			t.Errorf("activating %s: status = %d, want 400; body=%s", name, response.Code, response.Body.String())
		}
		remove := httptest.NewRequest(http.MethodDelete, "/api/cases/"+name, nil)
		remove.Header.Set(setupRequestHeader, "1")
		if response := serveSetupRequest(handler, remove); response.Code != http.StatusBadRequest {
			t.Errorf("removing %s: status = %d, want 400; body=%s", name, response.Code, response.Body.String())
		}
		if _, err := os.Stat(filepath.Join(host.casesDir, name, "annotations.sqlite")); err != nil {
			t.Errorf("kept directory %s lost its notes: %v", name, err)
		}
	}
}
