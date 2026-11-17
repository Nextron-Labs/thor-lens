package server

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Seeding writes the missing built-ins once; a second start writes nothing.
func TestSeedBuiltInScenariosWritesEachMissingFileOnce(t *testing.T) {
	scenarioDir := filepath.Join(t.TempDir(), "scenarios")
	written, err := seedBuiltInScenarios(scenarioDir)
	if err != nil || written != len(repositoryBuiltInScenarios) {
		t.Fatalf("seedBuiltInScenarios() = %d, %v; want %d, nil", written, err, len(repositoryBuiltInScenarios))
	}
	if written, err := seedBuiltInScenarios(scenarioDir); err != nil || written != 0 {
		t.Fatalf("second seedBuiltInScenarios() = %d, %v; want 0, nil", written, err)
	}
}

// A scenario directory that cannot be written is reported and left as it is;
// the service starts all the same (see run).
func TestSeedBuiltInScenariosReportsADirectoryItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not make a Windows directory read-only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	scenarioDir := t.TempDir()
	if err := os.Chmod(scenarioDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(scenarioDir, 0o755) })

	written, err := seedBuiltInScenarios(scenarioDir)
	if err == nil || written != 0 {
		t.Fatalf("seedBuiltInScenarios() = %d, %v; want 0 and an error", written, err)
	}
	if entries, readErr := os.ReadDir(scenarioDir); readErr != nil || len(entries) != 0 {
		t.Fatalf("the read-only directory has %d entries (read error %v), want none", len(entries), readErr)
	}
}
