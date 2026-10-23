package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// runImport imports with a context derived from the command's context, which
// SIGINT and SIGTERM also cancel. A cancelled import must neither create the
// case nor leave its staging behind.
func TestRunImportStopsWhenItsContextIsCancelled(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(replaceTestAuditLine+"\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	importLogPaths = []string{logPath}
	importLogDir = ""
	importCase = "demo"
	importCasesDir = casesDir
	importWorkers = 1
	importLogTimezone = "UTC"
	importReplace = false
	importDiscardPrevious = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	importCmd.SetContext(ctx)
	t.Cleanup(func() { importCmd.SetContext(context.Background()) })

	_, _, err := runImportCommand(t)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runImport() error = %v, want the import cancelled", err)
	}
	for _, pattern := range []string{"demo", ".demo.import-*"} {
		matches, globErr := filepath.Glob(filepath.Join(casesDir, pattern))
		if globErr != nil {
			t.Fatalf("glob %s: %v", pattern, globErr)
		}
		if len(matches) != 0 {
			t.Errorf("a cancelled import left %v", matches)
		}
	}
}
