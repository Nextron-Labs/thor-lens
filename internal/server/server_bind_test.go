package server

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/importer"
)

// TestRunBindsBeforeActivatingCase pins the start-up order: a port that cannot
// be bound must fail the start before any case state is touched. Opening a case
// reconciles its pending and running agent runs as "interrupted by the previous
// service process", so a second instance that opened the case first and failed
// to bind afterwards used to mark the first instance's live runs cancelled.
func TestRunBindsBeforeActivatingCase(t *testing.T) {
	t.Run("web port in use", func(t *testing.T) {
		caseDir := newCaseWithRunningRun(t)
		port := occupyLoopbackPort(t)

		err := runUntilDone(t, Config{
			CaseDir: caseDir, CasesDir: filepath.Dir(caseDir), Port: port, MCPPort: -1,
			ScenarioDir: filepath.Join(filepath.Dir(caseDir), "scenarios"),
		})

		requireAddressInUse(t, err, port)
		requireCaseNotOpened(t, caseDir)
	})

	t.Run("separate MCP port in use", func(t *testing.T) {
		caseDir := newCaseWithRunningRun(t)
		mcpPort := occupyLoopbackPort(t)
		webPort := freeLoopbackPort(t) // cannot be mcpPort: that one is held

		err := runUntilDone(t, Config{
			CaseDir: caseDir, CasesDir: filepath.Dir(caseDir), Port: webPort, MCPPort: mcpPort,
			ScenarioDir: filepath.Join(filepath.Dir(caseDir), "scenarios"),
		})

		requireAddressInUse(t, err, mcpPort)
		requireCaseNotOpened(t, caseDir)
		// The web listener was bound before the MCP one failed. It must not leak.
		listener, listenErr := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", webPort))
		if listenErr != nil {
			t.Fatalf("web port %d was left bound after the start failed: %v", webPort, listenErr)
		}
		_ = listener.Close()
	})

	t.Run("launcher mode creates nothing", func(t *testing.T) {
		casesDir := filepath.Join(t.TempDir(), "cases")
		port := occupyLoopbackPort(t)

		err := runUntilDone(t, Config{CasesDir: casesDir, Port: port, MCPPort: 0})

		requireAddressInUse(t, err, port)
		if _, statErr := os.Stat(casesDir); !os.IsNotExist(statErr) {
			t.Fatalf("a start that could not bind created the cases directory: stat error = %v", statErr)
		}
	})
}

// newCaseWithRunningRun imports a real case and leaves one agent run "running"
// in its status database, the state a live service leaves behind while a worker
// is active.
func newCaseWithRunningRun(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	logPath := filepath.Join(root, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caseDir := filepath.Join(root, "bind-order")
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "bind-order", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import case: %v", err)
	}
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("open status store: %v", err)
	}
	defer store.Close()
	if err := store.CreateRun("run-live", "scenario", "scenarios/live.yaml", false); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := store.UpdateRunStatus("run-live", "running", ""); err != nil {
		t.Fatalf("mark run running: %v", err)
	}
	return caseDir
}

// runStatus reads the persisted status of an agent run straight from the case
// directory, independent of any service that may have the case open.
func runStatus(t *testing.T, caseDir, runID string) string {
	t.Helper()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("open status store: %v", err)
	}
	defer store.Close()
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("read run %s: %v", runID, err)
	}
	return run.Status
}

// requireCaseNotOpened fails if anything opened the case: the live run was
// reconciled, or the annotation store of an imported case (which the import
// itself does not create) was.
func requireCaseNotOpened(t *testing.T, caseDir string) {
	t.Helper()
	if got := runStatus(t, caseDir, "run-live"); got != "running" {
		t.Errorf("run-live status = %q, want %q: the failed start reconciled another instance's run", got, "running")
	}
	if _, err := os.Stat(filepath.Join(caseDir, "annotations.sqlite")); !os.IsNotExist(err) {
		t.Errorf("the failed start opened the case: annotations.sqlite stat error = %v", err)
	}
}

func requireAddressInUse(t *testing.T, err error, port int) {
	t.Helper()
	address := fmt.Sprintf("127.0.0.1:%d", port)
	if err == nil || !strings.Contains(err.Error(), address) || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("run() error = %v, want it to name %s as already in use", err, address)
	}
}

// runUntilDone runs the service and bounds a run that wrongly starts serving.
func runUntilDone(t *testing.T, cfg Config) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return run(ctx, cfg)
}

// occupyLoopbackPort binds a loopback port for the rest of the test.
func occupyLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}

// freeLoopbackPort returns a loopback port that was free a moment ago.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}
