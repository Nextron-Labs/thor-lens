package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// writeReceivedCase writes a sealed received case and the receive session the
// receiver keeps for it under .incoming. The case records sessionID, or the
// receive session's own ID when sessionID is empty.
func writeReceivedCase(t *testing.T, casesDir, name, sessionID string) (sessionDir string) {
	t.Helper()
	receiver, err := ingest.Open(ingest.Config{CasesDir: casesDir, CaseName: name, ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("open the receive session: %v", err)
	}
	if sessionID == "" {
		sessionID = receiver.Snapshot().SessionID
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("close the receive session: %v", err)
	}
	writeListedCase(t, casesDir, name, &timeline.CaseMeta{
		CaseName: name,
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: string(ingest.LifecyclePublished),
			Finalization: timeline.IngestionFinalizationMeta{Status: string(ingest.LifecyclePublished)},
		},
	})
	return filepath.Join(casesDir, ".incoming", name)
}

// requireNoRemovalLeftovers fails when a removal left a quarantined case in
// the cases directory.
func requireNoRemovalLeftovers(t *testing.T, casesDir string) {
	t.Helper()
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if isRemovalTombstoneName(entry.Name()) {
			t.Fatalf("the removal left %s behind", entry.Name())
		}
	}
}

// Deleting a received case deletes the raw records the receiver kept for it.
// Left behind, they were evidence the analyst was told is deleted, and the
// next default receiver start adopted the session and stopped listening.
func TestRemovingAReceivedCaseDeletesItsReceiveSession(t *testing.T) {
	host, handler := newSetupTestHost(t)
	sessionDir := writeReceivedCase(t, host.casesDir, "live-thor-network-2026-08-24", "")

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "live-thor-network-2026-08-24", true))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(host.casesDir, "live-thor-network-2026-08-24")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("case after the removal: stat error = %v, want it gone", err)
	}
	if _, err := os.Lstat(sessionDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("receive session after the removal: stat error = %v, want it gone", err)
	}
	requireNoRemovalLeftovers(t, host.casesDir)
}

// A receive session of the same name that recorded another session is not
// the case's: it is kept.
func TestRemovingACaseKeepsAReceiveSessionOfAnotherSession(t *testing.T) {
	host, handler := newSetupTestHost(t)
	sessionDir := writeReceivedCase(t, host.casesDir, "live-thor-network-2026-08-24", "another-session")

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "live-thor-network-2026-08-24", true))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(sessionDir, "manifest.json")); err != nil {
		t.Errorf("foreign receive session after the removal: %v, want it kept", err)
	}
}

// A receiver in another THOR Lens process that has the case's receive session
// open keeps the case and its session from being deleted.
func TestRemovingACaseRefusesWhileAnotherReceiverUsesItsSession(t *testing.T) {
	host, handler := newSetupTestHost(t)
	name := "live-thor-network-2026-08-24"
	sessionDir := writeReceivedCase(t, host.casesDir, name, "")
	// A receiver in this process stands in for another process: the session
	// lock conflicts between open files.
	receiver, err := ingest.Open(ingest.Config{CasesDir: host.casesDir, CaseName: name, ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("open the receive session: %v", err)
	}
	defer receiver.Close()

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, name, true))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "another THOR Lens process") {
		t.Fatalf("status = %d, body=%s; want 409 naming another THOR Lens process", response.Code, response.Body.String())
	}
	if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, name)); err != nil {
		t.Errorf("case after the refusal: %v, want it kept", err)
	}
	if _, err := os.Lstat(filepath.Join(sessionDir, "manifest.json")); err != nil {
		t.Errorf("receive session after the refusal: %v, want it kept", err)
	}
	requireNoRemovalLeftovers(t, host.casesDir)
}

// holdCaseLock takes the case lock as a THOR Lens service that opened the case
// holds it. A lock taken in this process conflicts with every other open of
// the lock file, so it stands in for another process (the filelock package
// covers that with a real child process).
func holdCaseLock(t *testing.T, caseDir string) {
	t.Helper()
	lock, err := filelock.Acquire(filepath.Join(caseDir, caseLockFileName))
	if err != nil {
		t.Fatalf("take the case lock: %v", err)
	}
	t.Cleanup(func() { _ = lock.Close() })
}

// Another THOR Lens process on the same cases directory has the case open:
// the case is not deleted.
func TestRemovingACaseRefusesWhileAnotherProcessHasItOpen(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "open-elsewhere", &timeline.CaseMeta{CaseName: "open-elsewhere"})
	holdCaseLock(t, filepath.Join(host.casesDir, "open-elsewhere"))

	response := serveSetupRequest(handler, newRemoveCaseRequest(t, host, "open-elsewhere", true))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "another THOR Lens process") {
		t.Fatalf("status = %d, body=%s; want 409 naming another THOR Lens process", response.Code, response.Body.String())
	}
	if _, err := timeline.LoadCaseMeta(filepath.Join(host.casesDir, "open-elsewhere")); err != nil {
		t.Errorf("case after the refusal: %v, want it kept", err)
	}
	requireNoRemovalLeftovers(t, host.casesDir)
}

func getCaseRemovalPreview(t *testing.T, handler http.Handler, name string) caseRemovalPreview {
	t.Helper()
	response := serveSetupRequest(handler, httptest.NewRequest(http.MethodGet, "/api/cases/"+name+"/removal-preview", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("removal preview status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var preview caseRemovalPreview
	decodeSetupResponse(t, response, &preview)
	return preview
}

// The delete-case dialog shows the time range, the saved work and whether the
// raw received records go too.
func TestCaseRemovalPreviewCountsTheSavedWork(t *testing.T) {
	host, handler := newSetupTestHost(t)
	name := "live-thor-network-2026-08-24"
	writeReceivedCase(t, host.casesDir, name, "")
	caseDir := filepath.Join(host.casesDir, name)
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	first, last := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC), time.Date(2026, 8, 24, 13, 0, 0, 0, time.UTC)
	meta.MinTs, meta.MaxTs = &first, &last
	if err := meta.Save(caseDir); err != nil {
		t.Fatal(err)
	}
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddTag("event-1", "lateral", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}

	preview := getCaseRemovalPreview(t, handler, name)
	if !preview.ReceiveSession || preview.OpenElsewhere || preview.SavedWork == nil ||
		*preview.SavedWork != (storage.CaseWorkCounts{Tags: 1}) ||
		preview.MinTs == nil || !preview.MinTs.Equal(first) || preview.MaxTs == nil || !preview.MaxTs.Equal(last) {
		t.Fatalf("preview = %+v (saved work %+v), want the session, one tag and the time range", preview, preview.SavedWork)
	}
}

// The saved work of a case that another process has open is not read, and
// the check leaves the case lock, and with it the case's last opened time,
// as it was.
func TestCaseRemovalPreviewDoesNotReadACaseOpenElsewhere(t *testing.T) {
	host, handler := newSetupTestHost(t)
	writeListedCase(t, host.casesDir, "open-elsewhere", &timeline.CaseMeta{CaseName: "open-elsewhere"})
	caseDir := filepath.Join(host.casesDir, "open-elsewhere")
	holdCaseLock(t, caseDir)
	lockPath := filepath.Join(caseDir, caseLockFileName)
	opened := time.Date(2026, 8, 24, 9, 0, 0, 0, time.UTC)
	if err := os.Chtimes(lockPath, opened, opened); err != nil {
		t.Fatal(err)
	}

	preview := getCaseRemovalPreview(t, handler, "open-elsewhere")
	if !preview.OpenElsewhere || preview.SavedWork != nil || preview.ReceiveSession {
		t.Fatalf("preview = %+v, want open elsewhere, without counts", preview)
	}
	if info, err := os.Stat(lockPath); err != nil || !info.ModTime().Equal(opened) {
		t.Fatalf("case lock after the preview: %v, %v; want it unchanged", info, err)
	}
	if _, err := os.Lstat(filepath.Join(caseDir, "annotations.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the preview created the annotations database: %v", err)
	}
}
