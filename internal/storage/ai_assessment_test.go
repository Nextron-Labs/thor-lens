package storage

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
)

func validAIAssessment(eventID, runID, scenarioID string, assessedAt time.Time) AIAssessment {
	return AIAssessment{
		EventID:          eventID,
		RunID:            runID,
		ScenarioID:       scenarioID,
		ScenarioVersion:  "2",
		Verdict:          AIAssessmentVerdictBenign,
		Confidence:       0.92,
		Summary:          "Known security tooling explains this finding.",
		EvidenceEventIDs: []string{eventID, "support-1"},
		Provider:         "openrouter",
		Model:            "provider/model",
		WorkerVersion:    "2026.8.27",
		UpdatedAt:        assessedAt,
	}
}

func TestAIAssessmentUpsertPreservesRunHistoryAndReturnsEffectiveLatest(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Date(2026, 8, 27, 12, 0, 0, 123, time.UTC)
	first := validAIAssessment("event-1", "run-1", "scenario-a", base)
	first.EvidenceEventIDs = []string{" event-1 ", "support-1", "support-1"}
	storedFirst, err := store.UpsertAIAssessment(first)
	if err != nil {
		t.Fatalf("UpsertAIAssessment(first) error = %v", err)
	}
	if storedFirst.ID == 0 || storedFirst.SchemaVersion != AIAssessmentSchemaVersion {
		t.Fatalf("stored first assessment = %#v", storedFirst)
	}
	if !storedFirst.CreatedAt.Equal(base) || !storedFirst.UpdatedAt.Equal(base) {
		t.Fatalf("stored timestamps = %v / %v, want %v", storedFirst.CreatedAt, storedFirst.UpdatedAt, base)
	}
	if !reflect.DeepEqual(storedFirst.EvidenceEventIDs, []string{"event-1", "support-1"}) {
		t.Fatalf("normalized evidence = %#v", storedFirst.EvidenceEventIDs)
	}

	revision := first
	revision.Verdict = AIAssessmentVerdictSuspicious
	revision.Confidence = 0.71
	revision.Summary = "Unexpected execution makes the finding suspicious."
	revision.EvidenceEventIDs = []string{"support-2"}
	revision.UpdatedAt = base.Add(time.Second)
	storedRevision, err := store.UpsertAIAssessment(revision)
	if err != nil {
		t.Fatalf("UpsertAIAssessment(revision) error = %v", err)
	}
	if storedRevision.ID != storedFirst.ID {
		t.Fatalf("revision ID = %d, want stable ID %d", storedRevision.ID, storedFirst.ID)
	}
	if !storedRevision.CreatedAt.Equal(base) || !storedRevision.UpdatedAt.Equal(revision.UpdatedAt) {
		t.Fatalf("revision timestamps = %v / %v", storedRevision.CreatedAt, storedRevision.UpdatedAt)
	}
	if !reflect.DeepEqual(storedRevision.EvidenceEventIDs, []string{"support-2"}) {
		t.Fatalf("replacement evidence = %#v", storedRevision.EvidenceEventIDs)
	}

	secondRun := validAIAssessment("event-1", "run-2", "scenario-a", base.Add(2*time.Second))
	secondRun.Verdict = AIAssessmentVerdictMalicious
	secondRun.Confidence = 0.99
	secondRun.Summary = "Concrete malicious execution was confirmed."
	secondRun.EvidenceEventIDs = []string{"support-3"}
	if _, err := store.UpsertAIAssessment(secondRun); err != nil {
		t.Fatalf("UpsertAIAssessment(second run) error = %v", err)
	}

	otherScenario := validAIAssessment("event-1", "run-3", "scenario-b", base.Add(3*time.Second))
	otherScenario.Verdict = AIAssessmentVerdictUnknown
	otherScenario.Confidence = 0.35
	otherScenario.Summary = "The available evidence is inconclusive."
	if _, err := store.UpsertAIAssessment(otherScenario); err != nil {
		t.Fatalf("UpsertAIAssessment(other scenario) error = %v", err)
	}

	dryRun := validAIAssessment("event-1", "run-dry", "scenario-a", base.Add(4*time.Second))
	dryRun.DryRun = true
	dryRun.Summary = "Dry-run conclusion must not become effective."
	if _, err := store.UpsertAIAssessment(dryRun); err != nil {
		t.Fatalf("UpsertAIAssessment(dry run) error = %v", err)
	}
	dryOnly := validAIAssessment("event-dry", "run-dry-only", "scenario-a", base.Add(5*time.Second))
	dryOnly.DryRun = true
	if _, err := store.UpsertAIAssessment(dryOnly); err != nil {
		t.Fatalf("UpsertAIAssessment(dry-only event) error = %v", err)
	}

	var historyCount int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM ai_assessments WHERE event_id = ?", "event-1",
	).Scan(&historyCount); err != nil {
		t.Fatal(err)
	}
	if historyCount != 4 {
		t.Fatalf("event history rows = %d, want four runs and no duplicate revision", historyCount)
	}

	effective, err := store.GetEffectiveAIAssessmentsBatch([]string{"event-1", "", "event-1", "missing"})
	if err != nil {
		t.Fatalf("GetEffectiveAIAssessmentsBatch() error = %v", err)
	}
	if len(effective) != 1 || len(effective["event-1"]) != 2 {
		t.Fatalf("effective assessments = %#v", effective)
	}
	if got := effective["event-1"][0]; got.ScenarioID != "scenario-a" || got.RunID != "run-2" ||
		got.Verdict != AIAssessmentVerdictMalicious || !reflect.DeepEqual(got.EvidenceEventIDs, []string{"support-3"}) {
		t.Fatalf("effective scenario-a assessment = %#v", got)
	}
	if got := effective["event-1"][1]; got.ScenarioID != "scenario-b" || got.RunID != "run-3" {
		t.Fatalf("effective scenario-b assessment = %#v", got)
	}

	eventIDs, err := store.GetAIAssessedEventIDs()
	if err != nil {
		t.Fatalf("GetAIAssessedEventIDs() error = %v", err)
	}
	if !reflect.DeepEqual(eventIDs, []string{"event-1"}) {
		t.Fatalf("assessed event IDs = %#v, want only non-dry-run event", eventIDs)
	}
}

func TestAIAssessmentWriteOutcomeUsesVerdictAndReviewThreshold(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Date(2026, 8, 28, 8, 0, 0, 0, time.UTC)
	first := validAIAssessment("event-1", "run-1", "scenario-a", base)
	_, outcome, err := store.UpsertAIAssessmentWithOutcome(first)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Recorded || !outcome.FirstAssessment || !outcome.MaterialChange {
		t.Fatalf("first outcome = %#v, want recorded first material assessment", outcome)
	}

	corroboration := validAIAssessment("event-1", "run-2", "scenario-b", base.Add(time.Second))
	corroboration.Summary = "A differently worded but equivalent conclusion."
	_, outcome, err = store.UpsertAIAssessmentWithOutcome(corroboration)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Recorded || outcome.FirstAssessment || outcome.MaterialChange {
		t.Fatalf("corroborating outcome = %#v, want recorded non-material assessment", outcome)
	}

	thresholdConflict := validAIAssessment("event-1", "run-3", "scenario-c", base.Add(2*time.Second))
	thresholdConflict.Confidence = 0.69
	_, outcome, err = store.UpsertAIAssessmentWithOutcome(thresholdConflict)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.MaterialChange {
		t.Fatalf("new confidence-band outcome = %#v, want material change", outcome)
	}

	sameScenarioSameBand := validAIAssessment("event-1", "run-4", "scenario-a", base.Add(3*time.Second))
	sameScenarioSameBand.Confidence = 0.75
	_, outcome, err = store.UpsertAIAssessmentWithOutcome(sameScenarioSameBand)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.MaterialChange {
		t.Fatalf("same scenario/same decision band outcome = %#v, want corroboration", outcome)
	}

	verdictChange := validAIAssessment("event-1", "run-5", "scenario-a", base.Add(4*time.Second))
	verdictChange.Verdict = AIAssessmentVerdictSuspicious
	verdictChange.Summary = "The effective scenario conclusion changed."
	_, outcome, err = store.UpsertAIAssessmentWithOutcome(verdictChange)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.MaterialChange || outcome.PreviousVerdict != AIAssessmentVerdictBenign || outcome.PreviousConfidence != 0.75 {
		t.Fatalf("verdict-change outcome = %#v", outcome)
	}

	sameRunRetry := verdictChange
	sameRunRetry.Summary = "Same decision, retry with refreshed evidence."
	sameRunRetry.EvidenceEventIDs = []string{"retry-evidence"}
	sameRunRetry.UpdatedAt = base.Add(5 * time.Second)
	_, outcome, err = store.UpsertAIAssessmentWithOutcome(sameRunRetry)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Recorded || !outcome.SameRunRevision || outcome.MaterialChange {
		t.Fatalf("same-run revision outcome = %#v, want recorded non-material retry", outcome)
	}
}

func TestAIAssessmentOlderRetryCannotReplaceConclusionOrEvidence(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Date(2026, 8, 28, 8, 0, 0, 0, time.UTC)
	newer := validAIAssessment("event-1", "run-1", "scenario-a", base.Add(2*time.Second))
	newer.Verdict = AIAssessmentVerdictSuspicious
	newer.Summary = "Newer conclusion"
	newer.EvidenceEventIDs = []string{"new-evidence"}
	if _, _, err := store.UpsertAIAssessmentWithOutcome(newer); err != nil {
		t.Fatal(err)
	}

	older := newer
	older.Verdict = AIAssessmentVerdictMalicious
	older.Summary = "Delayed older retry"
	older.EvidenceEventIDs = []string{"old-evidence"}
	older.UpdatedAt = base.Add(time.Second)
	stored, outcome, err := store.UpsertAIAssessmentWithOutcome(older)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Recorded || outcome.MaterialChange || !outcome.SameRunRevision {
		t.Fatalf("stale retry outcome = %#v, want ignored non-material write", outcome)
	}
	if stored.Verdict != newer.Verdict || stored.Summary != newer.Summary ||
		!reflect.DeepEqual(stored.EvidenceEventIDs, []string{"new-evidence"}) {
		t.Fatalf("stored assessment after stale retry = %#v, want newer row and evidence", stored)
	}
}

func TestAIAssessmentValidation(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := validAIAssessment("event-1", "run-1", "scenario-1", time.Time{})
	tests := []struct {
		name   string
		mutate func(*AIAssessment)
	}{
		{"missing event", func(a *AIAssessment) { a.EventID = " " }},
		{"missing run", func(a *AIAssessment) { a.RunID = "" }},
		{"missing scenario", func(a *AIAssessment) { a.ScenarioID = "" }},
		{"uppercase verdict", func(a *AIAssessment) { a.Verdict = "BENIGN" }},
		{"legacy verdict", func(a *AIAssessment) { a.Verdict = "false_positive" }},
		{"nan confidence", func(a *AIAssessment) { a.Confidence = math.NaN() }},
		{"positive infinity", func(a *AIAssessment) { a.Confidence = math.Inf(1) }},
		{"negative infinity", func(a *AIAssessment) { a.Confidence = math.Inf(-1) }},
		{"negative confidence", func(a *AIAssessment) { a.Confidence = -0.01 }},
		{"excess confidence", func(a *AIAssessment) { a.Confidence = 1.01 }},
		{"missing summary", func(a *AIAssessment) { a.Summary = "  " }},
		{"negative schema version", func(a *AIAssessment) { a.SchemaVersion = -1 }},
		{"empty evidence ID", func(a *AIAssessment) { a.EvidenceEventIDs = []string{"support", " "} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assessment := base
			assessment.EvidenceEventIDs = append([]string(nil), base.EvidenceEventIDs...)
			test.mutate(&assessment)
			if _, err := store.UpsertAIAssessment(assessment); err == nil {
				t.Fatalf("UpsertAIAssessment(%s) unexpectedly succeeded", test.name)
			}
		})
	}

	var count int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM ai_assessments").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("invalid assessments persisted %d rows", count)
	}
	for index, confidence := range []float64{0, 1} {
		assessment := base
		assessment.EventID = "boundary-event-" + string(rune('a'+index))
		assessment.RunID = "boundary-run-" + string(rune('a'+index))
		assessment.Confidence = confidence
		if _, err := store.UpsertAIAssessment(assessment); err != nil {
			t.Fatalf("boundary confidence %v rejected: %v", confidence, err)
		}
	}
}

func TestAIAssessmentUpsertBlockedByHumanDismissal(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.DismissCaseEvent(
		"event-1", CaseDispositionReasonBenignExpected, "Analyst confirmed expected activity.",
	); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	assessment := validAIAssessment("event-1", "run-1", "scenario-1", time.Time{})
	if _, err := store.UpsertAIAssessment(assessment); !errors.Is(err, ErrHumanDispositionBlocksAgent) {
		t.Fatalf("UpsertAIAssessment() error = %v, want ErrHumanDispositionBlocksAgent", err)
	}
	var count int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM ai_assessments").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("dismissed event persisted %d assessments", count)
	}
}

func TestRevertAgentAnnotationsRevertsAssessmentsAndFallsBack(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	first := validAIAssessment("event-1", "run-1", "scenario-1", base)
	first.Verdict = AIAssessmentVerdictBenign
	second := validAIAssessment("event-1", "run-2", "scenario-1", base.Add(time.Second))
	second.Verdict = AIAssessmentVerdictMalicious
	second.Summary = "A later run found malicious evidence."
	secondEvent := validAIAssessment("event-2", "run-2", "scenario-1", base.Add(2*time.Second))
	for _, assessment := range []AIAssessment{first, second, secondEvent} {
		if _, err := store.UpsertAIAssessment(assessment); err != nil {
			t.Fatalf("UpsertAIAssessment(%s/%s) error = %v", assessment.EventID, assessment.RunID, err)
		}
	}

	result, err := store.RevertAgentAnnotations("run-2")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-2) error = %v", err)
	}
	if result.AssessmentsReverted != 2 {
		t.Fatalf("run-2 revert result = %#v, want two assessments", result)
	}
	effective, err := store.GetEffectiveAIAssessmentsBatch([]string{"event-1", "event-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(effective["event-1"]) != 1 || effective["event-1"][0].RunID != "run-1" {
		t.Fatalf("event-1 fallback assessment = %#v", effective["event-1"])
	}
	if len(effective["event-2"]) != 0 {
		t.Fatalf("event-2 retained reverted assessment = %#v", effective["event-2"])
	}

	secondResult, err := store.RevertAgentAnnotations("run-2")
	if err != nil {
		t.Fatal(err)
	}
	if secondResult.AssessmentsReverted != 0 {
		t.Fatalf("second revert result = %#v, want idempotent zero count", secondResult)
	}
	firstResult, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatal(err)
	}
	if firstResult.AssessmentsReverted != 1 {
		t.Fatalf("run-1 revert result = %#v", firstResult)
	}
	eventIDs, err := store.GetAIAssessedEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(eventIDs) != 0 {
		t.Fatalf("assessed event IDs after reverts = %#v", eventIDs)
	}
}

// A run that assesses an event again after its assessments were reverted
// records a new conclusion, as a tag or comment it adds again is a new
// annotation: the row is no longer reverted. A delayed retry older than the
// reverted conclusion changes nothing.
func TestAIAssessmentWriteAfterRevertRecordsANewConclusion(t *testing.T) {
	store := openAnnotationsStore(t)
	base := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	if _, err := store.UpsertAIAssessment(validAIAssessment("event-1", "run-1", "scenario-1", base)); err != nil {
		t.Fatalf("UpsertAIAssessment() error = %v", err)
	}
	if _, err := store.RevertAgentAnnotations("run-1"); err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}

	older := validAIAssessment("event-1", "run-1", "scenario-1", base.Add(-time.Second))
	older.Summary = "Delayed older retry"
	stored, outcome, err := store.UpsertAIAssessmentWithOutcome(older)
	if err != nil {
		t.Fatalf("UpsertAIAssessmentWithOutcome(older) error = %v", err)
	}
	if outcome.Recorded || stored.RevertedAt == nil || stored.Summary == older.Summary {
		t.Fatalf("older retry after the revert: outcome %+v, reverted_at %v, summary %q; want it ignored and the row still reverted",
			outcome, stored.RevertedAt, stored.Summary)
	}

	newer := validAIAssessment("event-1", "run-1", "scenario-1", base.Add(time.Second))
	newer.Verdict = AIAssessmentVerdictMalicious
	newer.Summary = "Newer conclusion"
	stored, outcome, err = store.UpsertAIAssessmentWithOutcome(newer)
	if err != nil {
		t.Fatalf("UpsertAIAssessmentWithOutcome(newer) error = %v", err)
	}
	if !outcome.Recorded || stored.RevertedAt != nil || stored.Summary != newer.Summary {
		t.Fatalf("newer write after the revert: outcome %+v, reverted_at %v, summary %q; want it recorded and not reverted",
			outcome, stored.RevertedAt, stored.Summary)
	}
	effective, err := store.GetEffectiveAIAssessmentsBatch([]string{"event-1"})
	if err != nil {
		t.Fatalf("GetEffectiveAIAssessmentsBatch() error = %v", err)
	}
	if got := effective["event-1"]; len(got) != 1 || got[0].Summary != newer.Summary {
		t.Fatalf("effective assessments of event-1 = %+v, want the newer conclusion", got)
	}

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil || result.AssessmentsReverted != 1 {
		t.Fatalf("second RevertAgentAnnotations() = %+v, %v; want the new conclusion reverted", result, err)
	}
}

// A reverted assessment is history: neither its event nor its evidence keeps
// a scan from being removed.
func TestReferencedEventIDsLeaveOutRevertedAIAssessmentAndEvidence(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	assessment := validAIAssessment("event-1", "run-1", "scenario-1", time.Time{})
	assessment.EvidenceEventIDs = []string{"event-1", "evidence-1", "evidence-2"}
	if _, err := store.UpsertAIAssessment(assessment); err != nil {
		t.Fatalf("UpsertAIAssessment() error = %v", err)
	}
	if _, err := store.RevertAgentAnnotations("run-1"); err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}

	references, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatalf("ReferencedEventIDs() error = %v", err)
	}
	if len(references) != 0 {
		t.Fatalf("references = %#v, want none for a reverted assessment", references)
	}
}
