package evaluation

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// ObserveRun scores every current annotation of a run, also when the run
// recorded more than the 10,000 provenance records one read returns.
func TestObserveRunReadsEveryRecordOfALargeRun(t *testing.T) {
	const events = 10_001
	caseDir := t.TempDir()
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
