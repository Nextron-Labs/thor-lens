package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const setupTestAuditTrailLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07.123456789Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

func TestSetupImportContractsExposeAssessmentCoverage(t *testing.T) {
	result := &importer.Result{
		Counters: importer.Counters{
			InputLines: 5, SourceRecords: 5,
			AssessmentSourceRecords: 4, TimedAssessmentRecords: 3, DetectionBearingSourceRecords: 2,
		},
		FileResults: []importer.FileResult{{
			Path: "host.jsonl",
			Counters: importer.Counters{
				InputLines: 5, SourceRecords: 5,
				AssessmentSourceRecords: 4, TimedAssessmentRecords: 3, DetectionBearingSourceRecords: 2,
			},
		}},
	}
	webResult := buildImportResult(result, time.Second)
	if webResult.AssessmentSourceRecords != 4 || webResult.TimedAssessmentRecords != 3 ||
		webResult.DetectionBearingSourceRecords != 2 || len(webResult.FileResults) != 1 ||
		webResult.FileResults[0].AssessmentSourceRecords != 4 || webResult.FileResults[0].TimedAssessmentRecords != 3 ||
		webResult.FileResults[0].DetectionBearingSourceRecords != 2 {
		t.Fatalf("setup import result = %#v, want assessment coverage 4/3/2", webResult)
	}

	summary := summaryFromMeta("case", &timeline.CaseMeta{
		AssessmentSourceRecords: 4, TimedAssessmentRecords: 3, DetectionBearingSourceRecords: 2,
	}, caseListIngestionLists)
	if summary.AssessmentSourceRecords != 4 || summary.TimedAssessmentRecords != 3 || summary.DetectionBearingSourceRecords != 2 {
		t.Fatalf("case summary = %#v, want assessment coverage 4/3/2", summary)
	}
}

func TestCaseHostStartsInSetupModeWithoutCase(t *testing.T) {
	_, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}

	var state serverAppState
	decodeSetupResponse(t, response, &state)
	if state.Mode != "setup" {
		t.Fatalf("mode = %q, want setup", state.Mode)
	}
	if state.ActiveCase != nil || state.ActiveImport != nil {
		t.Fatalf("unexpected active state: case=%#v import=%#v", state.ActiveCase, state.ActiveImport)
	}
}

func TestEmbeddedUIContainsCaseImporter(t *testing.T) {
	t.Helper()
	found := false
	err := fs.WalkDir(staticFS, "static", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || filepath.Ext(path) != ".js" {
			return walkErr
		}
		data, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte("Import THOR evidence")) && bytes.Contains(data, []byte("/imports")) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("inspect embedded UI: %v", err)
	}
	if !found {
		t.Fatal("embedded UI does not contain the browser case importer")
	}
}

func TestNewCaseHostWithExplicitCaseDoesNotCreateCasesDirectory(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "not-needed", "cases")
	host, err := newCaseHost(Config{CaseDir: "/an/explicit/case", CasesDir: casesDir})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	host.Close()
	if _, err := os.Lstat(casesDir); !os.IsNotExist(err) {
		t.Fatalf("explicit-case host created unused cases directory: err=%v", err)
	}
}

func TestCaseHostRejectsCaseAPIWithoutActiveCase(t *testing.T) {
	_, handler := newSetupTestHost(t)

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "no case is active") {
		t.Fatalf("body = %q, want no-active-case error", response.Body.String())
	}
}

func TestCaseHostSetupMutationsRequireRequestHeader(t *testing.T) {
	_, handler := newSetupTestHost(t)

	tests := []struct {
		name    string
		request *http.Request
	}{
		{
			name:    "activate case",
			request: httptest.NewRequest(http.MethodPost, "/api/cases/example/activate", nil),
		},
		{
			name:    "remove case",
			request: httptest.NewRequest(http.MethodDelete, "/api/cases/example", nil),
		},
		{
			name:    "close case",
			request: httptest.NewRequest(http.MethodPost, "/api/case/close", nil),
		},
		{
			name:    "create import",
			request: httptest.NewRequest(http.MethodPost, "/api/imports", nil),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := serveSetupRequest(handler, test.request)
			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", response.Code, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), "missing setup request header") {
				t.Fatalf("body = %q, want missing-header error", response.Body.String())
			}
		})
	}
}

func TestCaseHostListCasesIgnoresInvalidDirectories(t *testing.T) {
	host, handler := newSetupTestHost(t)

	validImportTime := time.Date(2026, time.August, 18, 12, 0, 0, 0, time.UTC)
	writeListedCase(t, host.casesDir, "valid-case", &timeline.CaseMeta{
		CaseName:     "metadata-name-different-from-folder",
		ImportTime:   validImportTime,
		InputLines:   2,
		TimelineRows: 2,
		SourceFiles:  []string{"audit.jsonl"},
	})
	writeListedCase(t, host.casesDir, " leading-space", &timeline.CaseMeta{CaseName: "invalid-name"})
	writeListedCase(t, host.casesDir, ".hidden-case", &timeline.CaseMeta{CaseName: "hidden"})

	if err := os.MkdirAll(filepath.Join(host.casesDir, "missing-meta", "events"), 0o755); err != nil {
		t.Fatalf("create missing-meta fixture: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(host.casesDir, "invalid-meta", "events"), 0o755); err != nil {
		t.Fatalf("create invalid-meta fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(host.casesDir, "invalid-meta", "meta.json"), []byte("not json"), 0o600); err != nil {
		t.Fatalf("write invalid metadata: %v", err)
	}
	if err := os.Mkdir(filepath.Join(host.casesDir, "missing-events"), 0o755); err != nil {
		t.Fatalf("create missing-events fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(host.casesDir, "regular-file"), []byte("not a case"), 0o600); err != nil {
		t.Fatalf("write regular-file fixture: %v", err)
	}

	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var cases []caseSummary
	decodeSetupResponse(t, response, &cases)
	if len(cases) != 1 {
		t.Fatalf("cases = %#v, want only valid-case", cases)
	}
	if cases[0].Name != "valid-case" || !cases[0].ImportTime.Equal(validImportTime) || cases[0].TimelineRows != 2 {
		t.Fatalf("case summary = %#v, want directory-backed identifier and valid fixture metadata", cases[0])
	}
	if cases[0].RemovalToken == "" {
		t.Fatal("case summary did not include a removal confirmation token")
	}
}

func TestCaseHostRemovesCaseAndUpdatesList(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{
		CaseName:     "remove-me",
		TimelineRows: 2,
	})
	writeListedCase(t, host.casesDir, "keep-me", &timeline.CaseMeta{
		CaseName:     "keep-me",
		TimelineRows: 1,
	})
	if err := os.WriteFile(filepath.Join(host.casesDir, "remove-me", "case-note.txt"), []byte("case data"), 0o600); err != nil {
		t.Fatalf("write removable case data: %v", err)
	}

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "remove-me", true))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var removed removeCaseResponse
	decodeSetupResponse(t, response, &removed)
	if removed.RemovedCase != "remove-me" {
		t.Fatalf("response = %#v, want removed case name", removed)
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, "remove-me")); !os.IsNotExist(err) {
		t.Fatalf("removed case still exists: err=%v", err)
	}
	entries, err := os.ReadDir(host.casesDir)
	if err != nil {
		t.Fatalf("read cases directory after removal: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".thorlens-removing-") {
			t.Fatalf("successful removal left quarantine entry %q", entry.Name())
		}
	}
	if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "keep-me")); err != nil {
		t.Fatalf("sibling case was affected: %v", err)
	}

	listResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200; body=%s", listResponse.Code, listResponse.Body.String())
	}
	var cases []caseSummary
	decodeSetupResponse(t, listResponse, &cases)
	if len(cases) != 1 || cases[0].Name != "keep-me" {
		t.Fatalf("cases after removal = %#v, want only keep-me", cases)
	}
}

func TestCaseHostRemovalRequiresCurrentListedIdentity(t *testing.T) {
	t.Run("missing confirmation token", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "remove-me"})
		request := httptest.NewRequest(http.MethodDelete, "/api/cases/remove-me", nil)
		request.Header.Set(setupRequestHeader, "1")

		response := serveSetupRequest(handler, request)
		if response.Code != http.StatusPreconditionRequired {
			t.Fatalf("status = %d, want 428; body=%s", response.Code, response.Body.String())
		}
		if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "remove-me")); err != nil {
			t.Fatalf("case changed without confirmation token: %v", err)
		}
	})

	t.Run("case replaced after listing", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "original-case"})
		request := newRemoveCaseRequest(t, host, "remove-me", true)
		if err := os.Rename(
			filepath.Join(host.casesDir, "remove-me"),
			filepath.Join(host.casesDir, "original-moved"),
		); err != nil {
			t.Fatalf("move listed case: %v", err)
		}
		writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "replacement-case"})

		response := serveSetupRequest(handler, request)
		if response.Code != http.StatusPreconditionFailed {
			t.Fatalf("status = %d, want 412; body=%s", response.Code, response.Body.String())
		}
		meta, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "remove-me"))
		if err != nil || meta.CaseName != "replacement-case" {
			t.Fatalf("replacement case was affected: meta=%#v err=%v", meta, err)
		}
		meta, err = timeline.LoadCaseMeta(filepath.Join(host.casesDir, "original-moved"))
		if err != nil || meta.CaseName != "original-case" {
			t.Fatalf("original case was affected: meta=%#v err=%v", meta, err)
		}
	})
}

func TestCaseHostReportsIncompleteQuarantinedCleanup(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "remove-me"})
	host.removeCaseTree = func(_ *os.Root, _ string) error {
		return errors.New("forced cleanup failure")
	}

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "remove-me", true))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "removed from the case list") ||
		!strings.Contains(response.Body.String(), "manual cleanup") {
		t.Fatalf("body = %q, want explicit incomplete-cleanup warning", response.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, "remove-me")); !os.IsNotExist(err) {
		t.Fatalf("logically removed case is still visible: err=%v", err)
	}
	entries, err := os.ReadDir(host.casesDir)
	if err != nil {
		t.Fatalf("read cases directory: %v", err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".thorlens-removing-") {
		t.Fatalf("quarantined cleanup entries = %#v, want one hidden tombstone", entries)
	}
	if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, entries[0].Name())); err != nil {
		t.Fatalf("quarantined case data was unexpectedly destroyed: %v", err)
	}
}

func TestCaseHostRejectsRemovingAbsentOrInvalidCase(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "missing-case", true))
		if response.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", response.Code, response.Body.String())
		}
	})

	t.Run("regular file", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		path := filepath.Join(host.casesDir, "not-a-directory")
		if err := os.WriteFile(path, []byte("not a case"), 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "not-a-directory", true))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
		}
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("invalid path was removed: %v", err)
		}
	})

	t.Run("missing events", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		caseDir := filepath.Join(host.casesDir, "missing-events")
		if err := os.Mkdir(caseDir, 0o755); err != nil {
			t.Fatalf("create fixture: %v", err)
		}
		if err := (&timeline.CaseMeta{CaseName: "missing-events"}).Save(caseDir); err != nil {
			t.Fatalf("save fixture metadata: %v", err)
		}
		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "missing-events", true))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
		}
		if _, err := os.Lstat(caseDir); err != nil {
			t.Fatalf("invalid case was removed: %v", err)
		}
	})

	t.Run("invalid metadata", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		caseDir := filepath.Join(host.casesDir, "invalid-meta")
		if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0o755); err != nil {
			t.Fatalf("create fixture: %v", err)
		}
		if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte("not json"), 0o600); err != nil {
			t.Fatalf("write fixture metadata: %v", err)
		}
		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "invalid-meta", true))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
		}
		if _, err := os.Lstat(caseDir); err != nil {
			t.Fatalf("invalid case was removed: %v", err)
		}
	})
}

func TestCaseHostRejectsCaseRemovalSymlinkWithoutDeletingTarget(t *testing.T) {
	host, handler := newSetupTestHost(t)
	outsideDir := filepath.Join(filepath.Dir(host.casesDir), "outside-case")
	writeListedCase(t, filepath.Dir(outsideDir), filepath.Base(outsideDir), &timeline.CaseMeta{CaseName: "outside-case"})
	link := filepath.Join(host.casesDir, "linked-case")
	if err := os.Symlink(outsideDir, link); err != nil {
		t.Skipf("create symlink fixture: %v", err)
	}

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "linked-case", true))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("case symlink changed: info=%v err=%v", info, err)
	}
	if _, err := timeline.LoadCaseMeta(outsideDir); err != nil {
		t.Fatalf("symlink target outside cases root was affected: %v", err)
	}
}

func TestCaseHostRejectsCaseRemovalTraversalWithoutDeletingOutsideRoot(t *testing.T) {
	host, handler := newSetupTestHost(t)
	outsideDir := filepath.Join(filepath.Dir(host.casesDir), "outside-case")
	writeListedCase(t, filepath.Dir(outsideDir), filepath.Base(outsideDir), &timeline.CaseMeta{CaseName: "outside-case"})

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "../outside-case", true))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
	}
	if _, err := timeline.LoadCaseMeta(outsideDir); err != nil {
		t.Fatalf("case outside cases root was affected: %v", err)
	}
}

func TestQuarantineCaseForRemovalRejectsReplacedDirectory(t *testing.T) {
	host, _ := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "original-case"})
	writeListedCase(t, host.casesDir, "replacement", &timeline.CaseMeta{CaseName: "replacement-case"})

	root, err := os.OpenRoot(host.casesDir)
	if err != nil {
		t.Fatalf("open cases root: %v", err)
	}
	defer root.Close()
	expectedInfo, err := root.Lstat("remove-me")
	if err != nil {
		t.Fatalf("inspect original case: %v", err)
	}
	if err := root.Rename("remove-me", "original-moved"); err != nil {
		t.Fatalf("move original case: %v", err)
	}
	if err := root.Rename("replacement", "remove-me"); err != nil {
		t.Fatalf("replace case name: %v", err)
	}

	tombstone, changed, err := quarantineCaseForRemoval(root, "remove-me", expectedInfo)
	if err != nil {
		t.Fatalf("quarantine changed case: %v", err)
	}
	if !changed || tombstone != "" {
		t.Fatalf("quarantine result = (%q, %v), want restored conflict", tombstone, changed)
	}
	meta, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "remove-me"))
	if err != nil || meta.CaseName != "replacement-case" {
		t.Fatalf("replacement case was not restored intact: meta=%#v err=%v", meta, err)
	}
	meta, err = timeline.LoadCaseMeta(filepath.Join(host.casesDir, "original-moved"))
	if err != nil || meta.CaseName != "original-case" {
		t.Fatalf("original case was affected: meta=%#v err=%v", meta, err)
	}
}

func TestCaseHostRejectsCaseRemovalDuringRuntimeOrImport(t *testing.T) {
	t.Run("active runtime", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "remove-me"})
		host.runtimeMu.Lock()
		host.runtime = &caseRuntime{
			caseDir: filepath.Join(host.casesDir, "active-case"),
			meta:    &timeline.CaseMeta{CaseName: "active-case"},
		}
		host.runtimeMu.Unlock()

		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "remove-me", true))
		if response.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
		}
		if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "remove-me")); err != nil {
			t.Fatalf("case was removed during active runtime: %v", err)
		}
	})

	t.Run("active import", func(t *testing.T) {
		host, handler := newSetupTestHost(t)
		writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "remove-me"})
		host.jobsMu.Lock()
		host.jobs["running-import"] = &importJobState{job: importJobDTO{
			ID:       "running-import",
			Status:   "importing",
			CaseName: "another-case",
		}}
		host.jobsMu.Unlock()

		response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "remove-me", true))
		if response.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
		}
		if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "remove-me")); err != nil {
			t.Fatalf("case was removed during active import: %v", err)
		}
	})
}

func TestCaseRemovalWaitsForImportAdmission(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "remove-me", &timeline.CaseMeta{CaseName: "remove-me"})

	host.importAdmission.Lock()
	responseChannel := make(chan *httptest.ResponseRecorder, 1)
	request := newRemoveCaseRequest(t, host, "remove-me", true)
	go func() {
		responseChannel <- serveSetupRequest(handler, request)
	}()

	select {
	case response := <-responseChannel:
		host.importAdmission.Unlock()
		t.Fatalf("removal completed during import admission with status %d", response.Code)
	case <-time.After(50 * time.Millisecond):
	}
	host.importAdmission.Unlock()

	select {
	case response := <-responseChannel:
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 after admission release; body=%s", response.Code, response.Body.String())
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("case removal did not resume after import admission was released")
	}
}

func TestImportPublicationWaitsForRemovalAdmission(t *testing.T) {
	host, _ := newSetupTestHost(t)
	job := &importJobState{
		job: importJobDTO{
			ID:       "activation-race",
			Status:   "activating",
			Phase:    "activating",
			CaseName: "activation-race",
		},
		caseDir: filepath.Join(host.casesDir, "not-yet-published"),
	}

	// A removal request holds importAdmission for its entire decision and
	// deletion. Import publication must not install a runtime or become terminal
	// until that critical section has ended.
	host.importAdmission.Lock()
	publicationDone := make(chan error, 1)
	go func() {
		publicationDone <- host.publishImportedCase(job, &importResult{})
	}()

	select {
	case err := <-publicationDone:
		host.importAdmission.Unlock()
		t.Fatalf("import publication completed during removal admission: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if snapshot := job.snapshot(); snapshot.Status != "activating" {
		host.importAdmission.Unlock()
		t.Fatalf("job status while blocked = %q, want activating", snapshot.Status)
	}
	host.importAdmission.Unlock()

	select {
	case err := <-publicationDone:
		if err == nil {
			t.Fatal("publication of missing fixture unexpectedly succeeded")
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("import publication did not resume after removal admission was released")
	}
	if snapshot := job.snapshot(); snapshot.Status != "failed" || snapshot.Phase != "activation_failed" {
		t.Fatalf("job after failed publication = %#v, want activation failure", snapshot)
	}
}

func TestCaseActivationWaitsForImportAdmission(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "existing-case", &timeline.CaseMeta{CaseName: "existing-case"})

	host.importAdmission.Lock()
	responseChannel := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		request := httptest.NewRequest(http.MethodPost, "/api/cases/existing-case/activate", nil)
		request.Header.Set(setupRequestHeader, "1")
		responseChannel <- serveSetupRequest(handler, request)
	}()

	select {
	case response := <-responseChannel:
		host.importAdmission.Unlock()
		t.Fatalf("activation completed during import admission with status %d", response.Code)
	case <-time.After(50 * time.Millisecond):
	}
	host.importAdmission.Unlock()

	select {
	case response := <-responseChannel:
		// This fixture has no Parquet event files, so opening it may fail, but the
		// request must only proceed after import admission has been released.
		if response.Code != http.StatusInternalServerError {
			t.Fatalf("activation status = %d, want 500 for incomplete fixture; body=%s", response.Code, response.Body.String())
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("activation did not resume after import admission was released")
	}
}

// The case list leaves out a directory without case metadata, so activating
// one is a request for a case that does not exist: 404, as for a missing
// directory, and not a server failure that names the directory's path.
func TestCaseActivationOfADirectoryWithoutMetadataIsNotFound(t *testing.T) {
	host, handler := newSetupTestHost(t)
	caseDir := filepath.Join(host.casesDir, "plain-directory")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/cases/plain-directory/activate", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), host.casesDir) {
		t.Fatalf("activation = %d %s, want 404 without the directory's path", response.Code, response.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	decodeSetupResponse(t, response, &body)
	if body.Error != "case not found" {
		t.Fatalf("error = %q, want %q", body.Error, "case not found")
	}
	if state := host.appState(); state.ActiveCase != nil {
		t.Fatalf("active case after the refused activation = %#v, want none", state.ActiveCase)
	}
}

func TestCaseHostImportsAndActivatesCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "browser-import"

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if accepted.ID == "" {
		t.Fatal("accepted import has empty job ID")
	}

	completed := waitForSetupImport(t, handler, accepted.ID)
	if completed.Status != "completed" || completed.Phase != "completed" {
		t.Fatalf("terminal import = %#v, want completed", completed)
	}
	if completed.Result == nil || completed.Result.InputLines != 1 || completed.Result.TimelineRows != 1 {
		t.Fatalf("import result = %#v, want one input and timeline row", completed.Result)
	}

	caseDir := filepath.Join(host.casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta(%q) error = %v", caseDir, err)
	}
	if meta.CaseName != caseName || meta.InputLines != 1 || meta.TimelineRows != 1 {
		t.Fatalf("persisted metadata = %#v, want imported case", meta)
	}
	if info, err := os.Stat(filepath.Join(caseDir, "events")); err != nil || !info.IsDir() {
		t.Fatalf("persistent events directory: info=%v err=%v", info, err)
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "ready" || state.ActiveCase == nil || state.ActiveCase.Name != caseName {
		t.Fatalf("app state = %#v, want ready case %q", state, caseName)
	}

	metaResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if metaResponse.Code != http.StatusOK {
		t.Fatalf("meta status = %d, want 200; body=%s", metaResponse.Code, metaResponse.Body.String())
	}
	var apiMeta struct {
		CaseName     string `json:"case_name"`
		TimelineRows int64  `json:"timeline_rows"`
	}
	decodeSetupResponse(t, metaResponse, &apiMeta)
	if apiMeta.CaseName != caseName || apiMeta.TimelineRows != 1 {
		t.Fatalf("API metadata = %#v, want activated imported case", apiMeta)
	}
}

func TestCaseHostImportsMultipleFilesAsOneAtomicCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "browser-multi-import"
	const hostALine = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST-A","level":"Notice","module":"FileScan","scan_id":"scan-a"},"message":"File assessment A","score":25,"subject":{"type":"file","path":"C:\\Temp\\a.exe","file_times":{"modified":"2020-01-02T03:04:05Z"}},"reasons":[]}`
	const hostBLine = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:42:33Z","hostname":"HOST-B","level":"Notice","module":"FileScan","scan_id":"scan-b"},"message":"File assessment B","score":25,"subject":{"type":"file","path":"C:\\Temp\\b.exe","file_times":{"modified":"2020-01-02T03:04:05Z"}},"reasons":[]}`
	files := []setupUpload{
		{name: "host-a.jsonl", content: hostALine + "\n"},
		{name: "host-b.jsonl", content: hostBLine + "\n"},
	}

	response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, caseName, files, true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	if accepted.FileName != "host-a.jsonl" || accepted.FileCount != 2 ||
		strings.Join(accepted.FileNames, ",") != "host-a.jsonl,host-b.jsonl" {
		t.Fatalf("accepted file contract = %#v, want first filename plus both source files", accepted)
	}
	wantBytes := int64(len(files[0].content) + len(files[1].content))
	if accepted.TotalBytes != wantBytes {
		t.Fatalf("accepted total bytes = %d, want %d", accepted.TotalBytes, wantBytes)
	}

	completed := waitForSetupImport(t, handler, accepted.ID)
	if completed.Status != "completed" || completed.Result == nil {
		t.Fatalf("terminal import = %#v, want completed result", completed)
	}
	if completed.Result.InputLines != 2 || completed.Result.TimelineRows != 2 ||
		len(completed.Result.FileResults) != 2 {
		t.Fatalf("multi-file result = %#v, want two imported source records", completed.Result)
	}
	if completed.Result.FileResults[0].FileName != "host-a.jsonl" ||
		completed.Result.FileResults[1].FileName != "host-b.jsonl" {
		t.Fatalf("file results = %#v, want stable uploaded basenames", completed.Result.FileResults)
	}

	caseDir := filepath.Join(host.casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta(%q) error = %v", caseDir, err)
	}
	if strings.Join(meta.SourceFiles, ",") != "host-a.jsonl,host-b.jsonl" {
		t.Fatalf("metadata source files = %#v, want stable uploaded basenames", meta.SourceFiles)
	}
	if strings.Join(meta.Hostnames, ",") != "HOST-A,HOST-B" {
		t.Fatalf("metadata hostnames = %#v, want both imported hosts", meta.Hostnames)
	}

	eventsResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/events?limit=10", nil))
	if eventsResponse.Code != http.StatusOK {
		t.Fatalf("events status = %d, want 200; body=%s", eventsResponse.Code, eventsResponse.Body.String())
	}
	var eventsPage struct {
		Events []struct {
			EventID    string `json:"event_id"`
			Hostname   string `json:"hostname"`
			SourceFile string `json:"source_file"`
		} `json:"events"`
	}
	decodeSetupResponse(t, eventsResponse, &eventsPage)
	if len(eventsPage.Events) != 2 {
		t.Fatalf("events = %#v, want one event from each source", eventsPage.Events)
	}
	eventIDs := make(map[string]struct{}, len(eventsPage.Events))
	sourceByHost := make(map[string]string, len(eventsPage.Events))
	for _, event := range eventsPage.Events {
		eventIDs[event.EventID] = struct{}{}
		sourceByHost[event.Hostname] = event.SourceFile
	}
	if len(eventIDs) != 2 || sourceByHost["HOST-A"] != "host-a.jsonl" || sourceByHost["HOST-B"] != "host-b.jsonl" {
		t.Fatalf("event provenance = %#v ids=%#v, want distinct stable host/source identities", sourceByHost, eventIDs)
	}
	waitForUploadStagingCleanup(t, host.casesDir)
}

func TestPublicImportErrorHidesCasePublicationStagingPath(t *testing.T) {
	caseRoot := t.TempDir()
	job := &importJobState{
		job:     importJobDTO{CaseName: "browser-case"},
		caseDir: filepath.Join(caseRoot, "browser-case"),
	}
	privateStage := filepath.Join(caseRoot, ".browser-case.import-123456789", "events", "part.parquet")
	message := publicImportError(fmt.Errorf("write %s: permission denied", privateStage), job)
	if strings.Contains(message, caseRoot) || strings.Contains(message, ".browser-case.import-123456789") {
		t.Fatalf("public error exposed private case staging path: %q", message)
	}
}

func TestImportJobProgressUsesUploadedNames(t *testing.T) {
	job := &importJobState{
		job:         importJobDTO{FileNames: []string{"host-a.jsonl", "host-b.jsonl"}, FileCount: 2},
		sourceNames: []string{"host-a.jsonl", "host-b.jsonl"},
	}
	job.applyProgress(importer.Progress{
		Phase:       importer.ProgressPhaseProcessing,
		CurrentFile: "/private/tmp/upload-secret/host-b.jsonl",
		FileIndex:   2,
		FileCount:   2,
	})
	snapshot := job.snapshot()
	if snapshot.CurrentFile != "host-b.jsonl" || snapshot.CurrentFileIndex != 2 {
		t.Fatalf("progress = %#v, want sanitized second uploaded filename", snapshot)
	}
	if strings.Contains(snapshot.CurrentFile, "upload-secret") {
		t.Fatalf("progress exposed upload staging path %q", snapshot.CurrentFile)
	}

	job.applyProgress(importer.Progress{Phase: importer.ProgressPhaseFinalizing, FileCount: 2})
	snapshot = job.snapshot()
	if snapshot.CurrentFile != "" || snapshot.CurrentFileIndex != 0 {
		t.Fatalf("case-wide progress retained current file: %#v", snapshot)
	}
}

func TestCaseHostRejectsAmbiguousMultiFileSourceNames(t *testing.T) {
	tests := []struct {
		name  string
		files []setupUpload
	}{
		{
			name: "duplicate basenames",
			files: []setupUpload{
				{name: "host.jsonl", content: setupTestAuditTrailLine + "\n"},
				{name: "host.jsonl", content: setupTestAuditTrailLine + "\n"},
			},
		},
		{
			name: "plain and gzip pair",
			files: []setupUpload{
				{name: "host.jsonl", content: setupTestAuditTrailLine + "\n"},
				{name: "host.jsonl.gz", content: "compressed placeholder"},
			},
		},
		{
			name: "case-only difference",
			files: []setupUpload{
				{name: "HOST.jsonl", content: setupTestAuditTrailLine + "\n"},
				{name: "host.JSONL", content: setupTestAuditTrailLine + "\n"},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host, handler := newSetupTestHost(t)
			response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, "ambiguous", test.files, true))
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "same logical source") {
				t.Fatalf("status = %d body=%q, want 400 logical-source collision", response.Code, response.Body.String())
			}
			if host.hasActiveImport() {
				t.Fatal("rejected upload created an import job")
			}
			waitForUploadStagingCleanup(t, host.casesDir)
		})
	}
}

func TestCaseHostRejectsEmptyMemberOfMultiFileImport(t *testing.T) {
	host, handler := newSetupTestHost(t)
	response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, "empty-member", []setupUpload{
		{name: "host-a.jsonl", content: setupTestAuditTrailLine + "\n"},
		{name: "host-b.jsonl", content: ""},
	}, true))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "host-b.jsonl") ||
		!strings.Contains(response.Body.String(), "empty") {
		t.Fatalf("status = %d body=%q, want named empty-source error", response.Code, response.Body.String())
	}
	if host.hasActiveImport() {
		t.Fatal("empty source member created an import job")
	}
	waitForUploadStagingCleanup(t, host.casesDir)
}

func TestCaseHostBoundsMultiFileImportCount(t *testing.T) {
	host, handler := newSetupTestHost(t)
	files := make([]setupUpload, maxSetupImportFiles+1)
	for index := range files {
		files[index] = setupUpload{name: fmt.Sprintf("host-%03d.jsonl", index), content: "{}\n"}
	}
	response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, "too-many", files, true))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), fmt.Sprintf("at most %d", maxSetupImportFiles)) {
		t.Fatalf("status = %d body=%q, want bounded-file-count error", response.Code, response.Body.String())
	}
	if host.hasActiveImport() {
		t.Fatal("over-limit upload created an import job")
	}
	waitForUploadStagingCleanup(t, host.casesDir)
}

func TestCaseHostMultiFileFailureIsAtomicAndHidesUploadPath(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "broken-multi-upload"
	response := serveSetupRequest(handler, newMultipartImportRequestWithFiles(t, caseName, []setupUpload{
		{name: "host-a.jsonl", content: setupTestAuditTrailLine + "\n"},
		{name: "host-b.jsonl.gz", content: "not gzip data"},
	}, true))
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	failed := waitForSetupImport(t, handler, accepted.ID)
	if failed.Status != "failed" || failed.Error == "" {
		t.Fatalf("terminal import = %#v, want failed status", failed)
	}
	if strings.Contains(failed.Error, ".uploads") || strings.Contains(failed.Error, host.casesDir) {
		t.Fatalf("public import error exposed staging path: %q", failed.Error)
	}
	if !strings.Contains(failed.Error, "host-b.jsonl.gz") {
		t.Fatalf("public import error = %q, want uploaded filename", failed.Error)
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, caseName)); !os.IsNotExist(err) {
		t.Fatalf("failed multi-file import published partial case: err=%v", err)
	}
	waitForUploadStagingCleanup(t, host.casesDir)
}

func TestCaseHostCloseCaseTransitionsToSetupAndPreservesCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "case-to-close"

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("import status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)
	completed := waitForSetupImport(t, handler, accepted.ID)
	if completed.Status != "completed" {
		t.Fatalf("terminal import = %#v, want completed", completed)
	}

	unauthorized := serveSetupRequest(handler, httptest.NewRequest(http.MethodPost, "/api/case/close", nil))
	if unauthorized.Code != http.StatusForbidden {
		t.Fatalf("close without header status = %d, want 403; body=%s", unauthorized.Code, unauthorized.Body.String())
	}
	readyResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var readyState serverAppState
	decodeSetupResponse(t, readyResponse, &readyState)
	if readyState.Mode != "ready" || readyState.ActiveCase == nil || readyState.ActiveCase.Name != caseName {
		t.Fatalf("state after rejected close = %#v, want ready case %q", readyState, caseName)
	}

	closeRequest := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	closeRequest.Header.Set(setupRequestHeader, "1")
	closeRequest.Header.Set("If-Match", fmt.Sprintf("%q", readyState.MCP.CaseActivationID))
	closedResponse := serveSetupRequest(handler, closeRequest)
	if closedResponse.Code != http.StatusOK {
		t.Fatalf("close status = %d, want 200; body=%s", closedResponse.Code, closedResponse.Body.String())
	}
	var closedState serverAppState
	decodeSetupResponse(t, closedResponse, &closedState)
	if closedState.Mode != "setup" || closedState.ActiveCase != nil || closedState.ActiveImport != nil {
		t.Fatalf("close response = %#v, want clean setup state", closedState)
	}
	if strings.TrimSpace(closedResponse.Body.String()) != `{"mode":"setup","ingestion":{"enabled":false,"accepting":false},"mcp":{"enabled":false,"available":false,"endpoint":"","transport":"streamable_http","local_only":true,"authentication":"none","server_name":"thor-lens","version":"0.7","tool_count":47,"resource_count":1,"active_case":"","binding_mode":"manual","status_reason":"deactivated","active_requests":0,"active_agent_runs":0}}` {
		t.Fatalf("close response body = %q, want exact setup contract", closedResponse.Body.String())
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "setup" || state.ActiveCase != nil || state.ActiveImport != nil {
		t.Fatalf("app state after close = %#v, want clean setup state", state)
	}

	metaResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if metaResponse.Code != http.StatusConflict || !strings.Contains(metaResponse.Body.String(), "no case is active") {
		t.Fatalf("meta after close status = %d, want 409 no-active-case; body=%s", metaResponse.Code, metaResponse.Body.String())
	}

	caseDir := filepath.Join(host.casesDir, caseName)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("closed case was not preserved: %v", err)
	}
	if meta.CaseName != caseName || meta.TimelineRows != 1 {
		t.Fatalf("preserved metadata = %#v, want closed case data", meta)
	}
}

func TestCaseHostCloseCaseIsIdempotentWithoutActiveCase(t *testing.T) {
	host, handler := newSetupTestHost(t)

	jobID := "still-importing"
	host.jobsMu.Lock()
	host.jobs[jobID] = &importJobState{job: importJobDTO{
		ID:       jobID,
		Status:   "importing",
		Phase:    "reading",
		CaseName: "pending-case",
	}}
	host.activeImportID = jobID
	host.jobsMu.Unlock()

	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var state serverAppState
	decodeSetupResponse(t, response, &state)
	if state.Mode != "setup" || state.ActiveCase != nil {
		t.Fatalf("state = %#v, want setup without a case", state)
	}
	if state.ActiveImport == nil || state.ActiveImport.ID != jobID || state.ActiveImport.Status != "importing" {
		t.Fatalf("active import = %#v, want in-progress import preserved", state.ActiveImport)
	}
}

func TestCaseHostCloseCaseRejectsStaleActivationWithoutChangingCurrentCase(t *testing.T) {
	runtime := &caseRuntime{
		caseDir:      "/cases/replacement-case",
		meta:         &timeline.CaseMeta{CaseName: "replacement-case"},
		activationID: "current-activation",
	}
	host := &caseHost{
		cfg:         Config{Port: 8080, MCPPort: -1, IngestListen: "127.0.0.1:9443"},
		serviceCase: serviceCase{runtime: runtime},
	}

	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	request.Header.Set("If-Match", `"stale-activation"`)
	response := httptest.NewRecorder()
	host.handleCloseCase(response, request)

	if response.Code != http.StatusPreconditionFailed {
		t.Fatalf("status = %d, want 412; body=%s", response.Code, response.Body.String())
	}
	// The setup page shows this body in the close dialog.
	if body := response.Body.String(); !strings.Contains(body, "the current case changed after confirmation; refresh the service state and confirm again") {
		t.Errorf("body = %s, want it to say that the current case changed", body)
	}
	host.runtimeMu.RLock()
	stillActive := host.runtime
	host.runtimeMu.RUnlock()
	if stillActive != runtime {
		t.Fatalf("stale close changed active runtime: got %#v, want %#v", stillActive, runtime)
	}
	if host.wasDeactivated() {
		t.Fatal("stale close suppressed receiver auto-activation")
	}
}

func TestCaseHostCloseCaseRequiresCurrentActivationIdentity(t *testing.T) {
	runtime := &caseRuntime{
		caseDir:      "/cases/current-case",
		meta:         &timeline.CaseMeta{CaseName: "current-case"},
		activationID: "current-activation",
	}
	host := &caseHost{cfg: Config{Port: 8080, MCPPort: -1}, serviceCase: serviceCase{runtime: runtime}}

	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := httptest.NewRecorder()
	host.handleCloseCase(response, request)

	if response.Code != http.StatusPreconditionRequired {
		t.Fatalf("status = %d, want 428; body=%s", response.Code, response.Body.String())
	}
	if body := response.Body.String(); !strings.Contains(body, "closing a case requires its current activation identity; refresh the service state and confirm again") {
		t.Errorf("body = %s, want it to ask for the activation identity of the case to close", body)
	}
	if host.runtime != runtime {
		t.Fatal("close without activation identity changed the active runtime")
	}
}

func TestCaseHostEmptyCloseDoesNotSuppressFutureReceiverActivation(t *testing.T) {
	host := &caseHost{
		cfg: Config{Port: 8080, MCPPort: -1, IngestListen: "127.0.0.1:9443"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/case/close", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := httptest.NewRecorder()
	host.handleCloseCase(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	if host.wasDeactivated() {
		t.Fatal("idempotent close without an active case suppressed receiver auto-activation")
	}
}

func TestCaseHostFailedImportDoesNotPublishCase(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "broken-upload"

	request := newMultipartImportRequest(t, caseName, "broken.jsonl.gz", "not gzip data", true)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", response.Code, response.Body.String())
	}
	var accepted importJobDTO
	decodeSetupResponse(t, response, &accepted)

	failed := waitForSetupImport(t, handler, accepted.ID)
	if failed.Status != "failed" || failed.Phase != "failed" || failed.Error == "" {
		t.Fatalf("terminal import = %#v, want failed status with error", failed)
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, caseName)); !os.IsNotExist(err) {
		t.Fatalf("failed import published case: err=%v", err)
	}

	stateResponse := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	var state serverAppState
	decodeSetupResponse(t, stateResponse, &state)
	if state.Mode != "setup" || state.ActiveCase != nil {
		t.Fatalf("app state after failed import = %#v, want setup without case", state)
	}
}

func TestCaseHostRejectsImportNameCollision(t *testing.T) {
	host, handler := newSetupTestHost(t)
	const caseName = "existing-case"
	if err := os.Mkdir(filepath.Join(host.casesDir, caseName), 0o755); err != nil {
		t.Fatalf("create existing case directory: %v", err)
	}

	request := newMultipartImportRequest(
		t,
		caseName,
		"tiny-audit.jsonl",
		setupTestAuditTrailLine+"\n",
		true,
	)
	response := serveSetupRequest(handler, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "already exists") {
		t.Fatalf("body = %q, want case collision error", response.Body.String())
	}
}

func TestCaseHostDiagnosticsPreviewSupportsVeryLargeInputLines(t *testing.T) {
	host, handler := newSetupTestHost(t)
	caseDir := filepath.Join(host.casesDir, "large-diagnostic")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatalf("create case directory: %v", err)
	}
	report, err := os.Create(filepath.Join(caseDir, "import_diagnostics.jsonl"))
	if err != nil {
		t.Fatalf("create diagnostic report: %v", err)
	}
	record := map[string]any{
		"source_file": "large.jsonl",
		"format":      "audit_trail",
		"line":        1,
		"kind":        "malformed_json",
		"error":       "invalid JSON",
		"preserved":   true,
		"fallback":    true,
		"raw_sha256":  "test-sha",
		"raw_line":    strings.Repeat("x", (33<<20)+1),
	}
	if err := json.NewEncoder(report).Encode(record); err != nil {
		_ = report.Close()
		t.Fatalf("write diagnostic report: %v", err)
	}
	if err := report.Close(); err != nil {
		t.Fatalf("close diagnostic report: %v", err)
	}

	jobID := "large-diagnostic-job"
	host.jobsMu.Lock()
	host.jobs[jobID] = &importJobState{
		job: importJobDTO{
			ID:          jobID,
			Status:      "completed",
			Phase:       "completed",
			Diagnostics: 1,
		},
		caseDir: caseDir,
	}
	host.jobsMu.Unlock()

	response := serveSetupRequest(
		handler,
		httptest.NewRequest(http.MethodGet, "/api/imports/"+jobID+"/diagnostics?limit=1", nil),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var diagnostics importDiagnosticsResponse
	decodeSetupResponse(t, response, &diagnostics)
	if len(diagnostics.Items) != 1 || !diagnostics.Items[0].RawTruncated {
		t.Fatalf("diagnostics = %#v, want one truncated preview", diagnostics)
	}
	if len(diagnostics.Items[0].RawLine) != maxRawDiagnosticPreview {
		t.Fatalf("raw preview length = %d, want %d", len(diagnostics.Items[0].RawLine), maxRawDiagnosticPreview)
	}
}

func newSetupTestHost(t *testing.T) (*caseHost, http.Handler) {
	t.Helper()
	host, err := newCaseHost(Config{
		CasesDir:    filepath.Join(t.TempDir(), "cases"),
		Port:        8080,
		MCPPort:     0,
		ScenarioDir: filepath.Join(t.TempDir(), "scenarios"),
	})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)

	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return host, mux
}

func serveSetupRequest(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func decodeSetupResponse(t *testing.T, response *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
		t.Fatalf("decode response %q: %v", response.Body.String(), err)
	}
}

func writeListedCase(t *testing.T, casesDir, name string, meta *timeline.CaseMeta) {
	t.Helper()
	caseDir := filepath.Join(casesDir, name)
	if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0o755); err != nil {
		t.Fatalf("create case fixture %q: %v", name, err)
	}
	if err := meta.Save(caseDir); err != nil {
		t.Fatalf("save case fixture %q: %v", name, err)
	}
}

func newMultipartImportRequest(
	t *testing.T,
	caseName string,
	fileName string,
	content string,
	withSetupHeader bool,
) *http.Request {
	t.Helper()
	return newMultipartImportRequestWithFiles(t, caseName, []setupUpload{{
		name:    fileName,
		content: content,
	}}, withSetupHeader)
}

type setupUpload struct {
	name    string
	content string
}

func newMultipartImportRequestWithFiles(
	t *testing.T,
	caseName string,
	files []setupUpload,
	withSetupHeader bool,
) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("case_name", caseName); err != nil {
		t.Fatalf("write case_name field: %v", err)
	}
	if err := writer.WriteField("log_timezone", "UTC"); err != nil {
		t.Fatalf("write log_timezone field: %v", err)
	}
	for _, upload := range files {
		file, err := writer.CreateFormFile("file", upload.name)
		if err != nil {
			t.Fatalf("create file field %q: %v", upload.name, err)
		}
		if _, err := file.Write([]byte(upload.content)); err != nil {
			t.Fatalf("write file field %q: %v", upload.name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/imports", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	if withSetupHeader {
		request.Header.Set(setupRequestHeader, "1")
	}
	return request
}

func newRemoveCaseRequest(t *testing.T, host *caseHost, caseName string, withSetupHeader bool) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodDelete, "/api/cases/"+url.PathEscape(caseName), nil)
	if withSetupHeader {
		request.Header.Set(setupRequestHeader, "1")
	}
	caseDir, pathErr := host.caseDirForName(caseName)
	if pathErr == nil {
		if info, statErr := os.Lstat(caseDir); statErr == nil {
			token, tokenErr := host.issueCaseRemovalToken(caseName, info)
			if tokenErr != nil {
				t.Fatalf("issue case removal token: %v", tokenErr)
			}
			request.Header.Set("If-Match", fmt.Sprintf("%q", token))
		}
	}
	return request
}

func waitForUploadStagingCleanup(t *testing.T, casesDir string) {
	t.Helper()
	uploadRoot := filepath.Join(casesDir, ".uploads")
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(uploadRoot)
		if os.IsNotExist(err) || (err == nil && len(entries) == 0) {
			return
		}
		if err != nil {
			t.Fatalf("read upload staging directory: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	entries, err := os.ReadDir(uploadRoot)
	t.Fatalf("upload staging was not cleaned: entries=%v err=%v", entries, err)
}

func waitForSetupImport(t *testing.T, handler http.Handler, jobID string) importJobDTO {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		response := serveSetupRequest(
			handler,
			httptest.NewRequest(http.MethodGet, "/api/imports/"+jobID, nil),
		)
		if response.Code != http.StatusOK {
			t.Fatalf("poll import status = %d, want 200; body=%s", response.Code, response.Body.String())
		}
		var job importJobDTO
		decodeSetupResponse(t, response, &job)
		switch job.Status {
		case "completed", "failed", "cancelled":
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("import job %q did not complete within %s", jobID, testWaitTimeout)
	return importJobDTO{}
}
