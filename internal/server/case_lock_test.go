package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newCaseLockTestHost returns a service like the one a THOR Lens process runs
// for the cases directory that contains caseDir.
func newCaseLockTestHost(t *testing.T, caseDir string) *caseHost {
	t.Helper()
	host, err := newCaseHost(Config{
		CasesDir:    filepath.Dir(caseDir),
		Port:        8080,
		MCPPort:     0,
		ScenarioDir: filepath.Join(filepath.Dir(caseDir), "scenarios"),
	})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	return host
}

// openCaseWithRunInFlight activates the case on a new service and leaves one
// agent run "running" in it, as a live service does while a worker is active.
// The service first reconciles run-live, the run that a process which is gone
// left behind.
func openCaseWithRunInFlight(t *testing.T, caseDir string) *caseHost {
	t.Helper()
	host := newCaseLockTestHost(t, caseDir)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	if got := runStatus(t, caseDir, "run-live"); got != "cancelled" {
		t.Fatalf("run-live status after the first open = %q, want cancelled", got)
	}
	if host.runtime.agentService == nil {
		t.Fatal("the service has no agent service")
	}
	store := host.runtime.agentService.statusStore
	if err := store.CreateRun("run-first", "scenario", "scenarios/first.yaml", false); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := store.UpdateRunStatus("run-first", "running", ""); err != nil {
		t.Fatalf("mark run running: %v", err)
	}
	return host
}

// TestSecondProcessCannotOpenCase opens one case directory from two services.
// Two hosts in one process stand in for two processes: the case lock conflicts
// between open files, so it behaves the same way across processes (the filelock
// package covers that with a real child process).
func TestSecondProcessCannotOpenCase(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	first := openCaseWithRunInFlight(t, caseDir)
	second := newCaseLockTestHost(t, caseDir)

	opened := make(chan error, 1)
	go func() { opened <- second.activateCase(caseDir) }()
	var err error
	select {
	case err = <-opened:
	case <-time.After(testWaitTimeout):
		t.Fatal("the second activateCase() blocked instead of failing")
	}

	if err == nil || !strings.Contains(err.Error(), "case bind-order is already open by another THOR Lens process") {
		t.Errorf("second activateCase() error = %v, want it to say the case is open in another process", err)
	}
	if second.runtime != nil {
		t.Error("the refused open left a runtime behind")
	}
	if got := runStatus(t, caseDir, "run-first"); got != "running" {
		t.Errorf("run-first status = %q, want running: the second open reconciled the first service's run", got)
	}

	// The first service keeps serving the case.
	response := httptest.NewRecorder()
	first.handleCaseAPI(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusOK {
		t.Errorf("first service GET /api/meta = %d, want 200; body=%s", response.Code, response.Body.String())
	}
}

func TestActivateCaseRouteReportsACaseThatIsOpenElsewhere(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	openCaseWithRunInFlight(t, caseDir)
	second := newCaseLockTestHost(t, caseDir)
	mux := http.NewServeMux()
	second.registerRoutes(mux)

	request := httptest.NewRequest(http.MethodPost, "/api/cases/bind-order/activate", nil)
	request.Header.Set(setupRequestHeader, "1")
	response := serveSetupRequest(mux, request)

	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "already open by another THOR Lens process; stop that process or close the case there") {
		t.Errorf("activate status = %d, body = %s; want 409 naming the other process and how to close the case there", response.Code, response.Body.String())
	}
	if second.runtime != nil {
		t.Error("the refused activation left a runtime behind")
	}
}
