package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// makeLockFileUnusable puts a directory where the lock file belongs, so that
// opening the lock file fails on every platform. It stands in for the file
// systems that cannot take the lock: FAT and exFAT volumes on Linux that reject
// chmod, network shares without a lock manager.
func makeLockFileUnusable(t *testing.T, caseDir string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(caseDir, caseLockFileName), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestCaseOpensWithoutTheLockWhenTheLockCannotBeTaken pins that the lock guards
// against a second process but never stops an open that would otherwise work.
func TestCaseOpensWithoutTheLockWhenTheLockCannotBeTaken(t *testing.T) {
	caseDir := newCaseWithRunningRun(t)
	makeLockFileUnusable(t, caseDir)
	// Capture before the host exists so that the host is closed first on cleanup.
	logs := captureLog(t)
	host := newCaseLockTestHost(t, caseDir)

	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v, want the case to open without its lock", err)
	}
	if host.runtime == nil {
		t.Fatal("the case was not activated")
	}
	if host.runtime.lock != nil {
		t.Fatal("the runtime holds a lock that could not have been taken")
	}
	response := httptest.NewRecorder()
	host.handleCaseAPI(response, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/meta = %d, want 200; body=%s", response.Code, response.Body.String())
	}

	// Closing without a lock must work too. Read the log afterwards: the host
	// has stopped everything that could still write to it.
	host.Close()
	for _, want := range []string{
		`"level":"warn"`,
		`"case":"bind-order"`,
		caseLockFileName,
		"another THOR Lens process opening this case will not be detected",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, logs.String())
		}
	}
}

// TestFailedActivationWithoutALockFailsCleanly covers the error path of
// activateCase when there is no lock to release: it must not trip over the nil.
func TestFailedActivationWithoutALockFailsCleanly(t *testing.T) {
	caseDir := filepath.Join(t.TempDir(), "broken")
	if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeLockFileUnusable(t, caseDir)
	captureLog(t)
	host := newCaseLockTestHost(t, caseDir)

	err := host.activateCase(caseDir)

	if err == nil || !strings.Contains(err.Error(), "load case metadata") {
		t.Fatalf("activateCase() error = %v, want the metadata error", err)
	}
	if host.runtime != nil {
		t.Fatal("a failed activation left a runtime behind")
	}
}

// TestLockCaseOutcomes lists what lockCase returns, and when it warns, for each
// situation it can meet.
func TestLockCaseOutcomes(t *testing.T) {
	tests := []struct {
		name              string
		setup             func(t *testing.T, caseDir string)
		wantLock          bool
		wantOpenElsewhere bool
		wantWarning       bool
	}{
		{name: "a case", wantLock: true},
		{
			name: "not a case",
			setup: func(t *testing.T, caseDir string) {
				if err := os.Remove(filepath.Join(caseDir, "meta.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{name: "the lock file cannot be opened", setup: makeLockFileUnusable, wantWarning: true},
		{
			name: "another owner holds the lock",
			setup: func(t *testing.T, caseDir string) {
				holder, err := filelock.Acquire(filepath.Join(caseDir, caseLockFileName))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = holder.Close() })
			},
			wantOpenElsewhere: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			caseDir := newCaseWithRunningRun(t)
			if test.setup != nil {
				test.setup(t, caseDir)
			}
			logs := captureLog(t)

			lock, err := lockCase(caseDir)
			if lock != nil {
				t.Cleanup(func() { _ = lock.Close() })
			}

			var openElsewhere *caseOpenElsewhereError
			switch {
			case test.wantOpenElsewhere:
				if !errors.As(err, &openElsewhere) {
					t.Errorf("lockCase() error = %v, want the case-open-elsewhere error", err)
				}
			case err != nil:
				t.Errorf("lockCase() error = %v, want none", err)
			}
			if (lock != nil) != test.wantLock {
				t.Errorf("lockCase() returned a lock = %v, want %v", lock != nil, test.wantLock)
			}
			if warned := strings.Contains(logs.String(), `"level":"warn"`); warned != test.wantWarning {
				t.Errorf("lockCase() logged a warning = %v, want %v; log: %s", warned, test.wantWarning, logs.String())
			}
		})
	}
}
