package evaluation

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// newCaseDir returns a directory that is a case to evaluate: it has meta.json.
func newCaseDir(t *testing.T) string {
	t.Helper()
	caseDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(caseDir, "meta.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return caseDir
}

// ObserveRun scores every current annotation of a run, also when the run
// recorded more than the 10,000 provenance records one read returns.
func TestObserveRunReadsEveryRecordOfALargeRun(t *testing.T) {
	const events = 10_001
	caseDir := newCaseDir(t)
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 8, 23, 3, 0, 0, 0, time.UTC)
	for i := range events {
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("event-%05d", i), ObjectID: fmt.Sprintf("object-%05d", i),
			Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED", TimeBasis: timeline.TimeBasisOccurrence, ObjectType: "file",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	provenance := storage.AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	for i := range events {
		if err := annotations.AddTagWithProvenance(fmt.Sprintf("event-%05d", i), "suspicious", provenance); err != nil {
			t.Fatalf("AddTagWithProvenance(%d) error = %v", i, err)
		}
	}
	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}

	observations, err := ObserveRun(caseDir, "run-1")
	if err != nil {
		t.Fatalf("ObserveRun() error = %v", err)
	}
	if len(observations) != events {
		t.Fatalf("ObserveRun() observed %d objects, want all %d", len(observations), events)
	}
}

// ObserveRun evaluates a run of a case. A directory without meta.json is not a
// case, and is left as it is; a run the case has neither a record nor any
// annotation provenance of is not one of its runs. Before, both evaluated as a
// run that annotated nothing.
func TestObserveRunNeedsACaseAndOneOfItsRuns(t *testing.T) {
	notACase := t.TempDir()
	if _, err := ObserveRun(notACase, "run-1"); err == nil || !strings.Contains(err.Error(), "is not a THOR Lens case") {
		t.Errorf("ObserveRun(directory without meta.json) error = %v, want one saying it is not a case", err)
	}
	if entries, err := os.ReadDir(notACase); err != nil || len(entries) != 0 {
		t.Errorf("the directory now holds %v (err %v), want nothing", entries, err)
	}

	caseDir := newCaseDir(t)
	if _, err := ObserveRun(caseDir, "run-unknown"); err == nil ||
		err.Error() != "agent run run-unknown not found in case "+caseDir+": it has no run record and no annotations" {
		t.Errorf("ObserveRun(unknown run) error = %v, want one saying the run is not found", err)
	}
	if _, err := os.Stat(filepath.Join(caseDir, "agent_status.sqlite")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("looking for the run created the run store: %v", err)
	}

	// A run of the server that annotated nothing has a record.
	runs, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.CreateRunWithScenarioID("run-recorded", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := runs.Close(); err != nil {
		t.Fatal(err)
	}
	// A CLI run has no record; the analyst removed the one tag it added.
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddTagWithProvenance("event-1", "noise", storage.AnnotationProvenance{RunID: "run-cli", ScenarioID: "scenario-1"}); err != nil {
		t.Fatal(err)
	}
	if err := annotations.DeleteTagWithCategory("event-1", "noise", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}
	for _, runID := range []string{"run-recorded", "run-cli"} {
		if observations, err := ObserveRun(caseDir, runID); err != nil || len(observations) != 0 {
			t.Errorf("ObserveRun(%s) = %v, %v; want no observations and no error", runID, observations, err)
		}
	}
}
