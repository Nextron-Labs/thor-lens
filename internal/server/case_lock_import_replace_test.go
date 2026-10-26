package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
)

// `thorlens import --replace` renames the previous case away. A service that
// has the case open would go on with the evidence of the new case and the
// annotation stores of the old one, so the import has to refuse a case that a
// service has open, before it imports anything. It sees that through the case
// lock the service holds (lockCase).
func TestImportReplaceRefusesCaseOpenInService(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	caseDir := filepath.Join(dir, "cases", "demo")
	cfg := importer.Config{
		LogPaths: []string{logPath}, CaseName: "demo", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}
	if _, err := importer.Run(cfg); err != nil {
		t.Fatalf("first import: %v", err)
	}
	host := newCaseLockTestHost(t, caseDir)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}

	cfg.Replace = true
	_, err := importer.Run(cfg)
	if err == nil || !strings.Contains(err.Error(), "open in another THOR Lens process") {
		t.Fatalf("import --replace of the open case: error = %v, want it to say the case is open in another THOR Lens process", err)
	}
	kept, globErr := filepath.Glob(filepath.Join(filepath.Dir(caseDir), ".replaced-demo-*"))
	if globErr != nil || len(kept) != 0 {
		t.Fatalf("the refused replacement moved the open case away: kept = %v, error %v", kept, globErr)
	}

	// Closed in the service, the case can be replaced.
	if !host.deactivateCase(false) {
		t.Fatal("deactivateCase() found no open case")
	}
	if _, err := importer.Run(cfg); err != nil {
		t.Fatalf("import --replace after the service closed the case: %v", err)
	}
}
