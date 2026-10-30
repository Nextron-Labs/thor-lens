package status

import "testing"

// CancelActiveRun settles an active run and its unfinished steps as cancelled
// with the message, leaves finished steps alone, and changes nothing the
// second time.
func TestCancelActiveRunSettlesTheRunAndItsUnfinishedSteps(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.CreateRunWithLimits("run-1", "scenario", "Scenario", "scenario.yaml", false, AgentRunLimits{}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-1", "running", ""); err != nil {
		t.Fatal(err)
	}
	for index, name := range []string{"done", "running", "pending"} {
		if err := store.AddStep("run-1", index, name, "mission"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpdateStepStatus("run-1", 0, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStepStatus("run-1", 1, "running", ""); err != nil {
		t.Fatal(err)
	}

	const message = "Stopped by user"
	cancelled, err := store.CancelActiveRun("run-1", message)
	if err != nil || !cancelled {
		t.Fatalf("CancelActiveRun() = %v, %v; want true", cancelled, err)
	}

	run, err := store.GetRun("run-1")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "cancelled" || run.ErrorMessage != message || run.CompletedAt == nil {
		t.Fatalf("run = status %q, message %q, completed at %v; want cancelled with the message and a completion time",
			run.Status, run.ErrorMessage, run.CompletedAt)
	}
	steps, err := store.GetRunSteps("run-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ status, message string }{{"completed", ""}, {"cancelled", message}, {"cancelled", message}}
	if len(steps) != len(want) {
		t.Fatalf("steps = %#v, want %d", steps, len(want))
	}
	for index, step := range steps {
		if step.Status != want[index].status || step.ErrorMessage != want[index].message || step.CompletedAt == nil {
			t.Errorf("step %d = status %q, message %q, completed at %v; want %q, %q and a completion time",
				index, step.Status, step.ErrorMessage, step.CompletedAt, want[index].status, want[index].message)
		}
	}

	again, err := store.CancelActiveRun("run-1", "second stop")
	if err != nil || again {
		t.Fatalf("second CancelActiveRun() = %v, %v; want false", again, err)
	}
	if run, err := store.GetRun("run-1"); err != nil || run.ErrorMessage != message {
		t.Fatalf("second cancellation changed the run: %#v (err %v)", run, err)
	}
	if _, err := store.CancelActiveRun("missing", message); err != nil {
		t.Fatalf("CancelActiveRun() of an unknown run error = %v, want false without an error", err)
	}
}
