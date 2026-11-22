package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// The built-in event investigation names no search of its own; only THOR
// Lens, which has the event, can start it.
func TestRunRefusesAScenarioThatStartsFromAnEvent(t *testing.T) {
	previous := runScenario
	t.Cleanup(func() { runScenario = previous })
	runScenario = filepath.Join("..", "..", "..", "scenarios", "built-in", "event-investigation.yaml")

	_, err := loadRunScenario()
	if err == nil || !strings.Contains(err.Error(), "starts from an event") {
		t.Fatalf("loadRunScenario() error = %v, want a refusal that names the event", err)
	}
}
