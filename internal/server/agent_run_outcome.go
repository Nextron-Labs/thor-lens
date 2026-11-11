package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// agentRunOutcomeTopItems is how many items a run's outcome names.
const agentRunOutcomeTopItems = 3

// agentRunVerdictRank orders a run's items for its outcome: the most severe
// verdict first, and events the run annotated without a verdict last.
var agentRunVerdictRank = map[string]int{
	storage.AIAssessmentVerdictMalicious:  0,
	storage.AIAssessmentVerdictSuspicious: 1,
	storage.AIAssessmentVerdictUnknown:    2,
	"":                                    3,
}

// agentRunOutcome is what an agent run left in the case, which its run card
// shows before the run's telemetry.
type agentRunOutcome struct {
	RunID string `json:"run_id"`
	// Verdicts counts the run's assessments that were not undone, by verdict.
	Verdicts map[string]int `json:"verdicts"`
	// AnnotatedEvents counts the events that still carry a tag, comment or
	// bookmark of the run.
	AnnotatedEvents int `json:"annotated_events"`
	// CaseEvents counts the run's timeline points in the Case view: the
	// events it assessed outside a dry run or annotated, that exist.
	CaseEvents int `json:"case_events"`
	// Decisions splits CaseEvents by the analyst's decision.
	Decisions agentRunDecisions `json:"decisions"`
	// Top names the run's most severe items that an analyst did not dismiss:
	// malicious, suspicious and unknown verdicts in that order, then events
	// the run annotated without a verdict, each by score; benign ones are
	// not listed. An item is a source record, as in the Case view.
	Top []agentRunOutcomeItem `json:"top"`
}

type agentRunDecisions struct {
	Open      int `json:"open"`
	Confirmed int `json:"confirmed"`
	Dismissed int `json:"dismissed"`
}

type agentRunOutcomeItem struct {
	EventID string  `json:"event_id"`
	Title   string  `json:"title"`
	Score   float64 `json:"score"`
	// Verdict is the run's verdict on the event; empty when the run only
	// annotated it.
	Verdict string `json:"verdict,omitempty"`
	// Confirmed is true when an analyst confirmed the event.
	Confirmed bool `json:"confirmed,omitempty"`
}

// HandleGetAgentRunOutcome answers what one agent run left in the case.
func (h *APIHandler) HandleGetAgentRunOutcome(w http.ResponseWriter, r *http.Request) {
	if h.annotations == nil {
		writeError(w, http.StatusServiceUnavailable, "Annotations store not available")
		return
	}
	runID := r.PathValue("run_id")
	if _, err := h.agentService.GetRunStatus(runID); err != nil {
		writeAgentError(w, r, "Failed to load agent run", err)
		return
	}
	outcome, err := h.agentRunOutcome(r.Context(), runID)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeInternalError(w, r, "Failed to load agent run outcome", err)
		return
	}
	writeJSON(w, outcome)
}

func (h *APIHandler) agentRunOutcome(ctx context.Context, runID string) (*agentRunOutcome, error) {
	runEvents, err := h.annotations.GetAgentRunEvents(runID)
	if err != nil {
		return nil, err
	}
	outcome := &agentRunOutcome{
		RunID: runID,
		Verdicts: map[string]int{
			storage.AIAssessmentVerdictMalicious:  0,
			storage.AIAssessmentVerdictSuspicious: 0,
			storage.AIAssessmentVerdictBenign:     0,
			storage.AIAssessmentVerdictUnknown:    0,
		},
		AnnotatedEvents: len(runEvents.AnnotatedEventIDs),
		Top:             []agentRunOutcomeItem{},
	}
	verdicts := make(map[string]string, len(runEvents.Assessments))
	for _, assessment := range runEvents.Assessments {
		outcome.Verdicts[assessment.Verdict]++
		if !assessment.DryRun {
			verdicts[assessment.EventID] = assessment.Verdict
		}
	}
	caseEventIDs := runEvents.CaseEventIDs()
	if len(caseEventIDs) == 0 {
		return outcome, nil
	}
	dispositions, err := h.annotations.GetCaseDispositions()
	if err != nil {
		return nil, fmt.Errorf("load case event dispositions: %w", err)
	}
	// One query finds the events that exist, as the Case view lists them, and
	// ranks them by score.
	result, err := h.query.GetEventsContext(ctx, storage.EventsFilter{
		EventIDs:       caseEventIDs,
		SortBy:         "score",
		SortDescending: true,
		Limit:          len(caseEventIDs),
	})
	if err != nil {
		return nil, fmt.Errorf("load the run's case events: %w", err)
	}
	seenEvents := make(map[string]bool, len(result.Events))
	candidates := make([]storage.EventRow, 0, len(result.Events))
	confirmed := make(map[string]bool)
	for _, row := range result.Events {
		if seenEvents[row.EventID] {
			continue
		}
		seenEvents[row.EventID] = true
		outcome.CaseEvents++
		switch disposition := dispositions[row.EventID]; {
		case disposition != nil && disposition.Status == storage.CaseDispositionDismissed:
			outcome.Decisions.Dismissed++
			continue
		case disposition != nil && disposition.Status == storage.CaseDispositionConfirmed:
			outcome.Decisions.Confirmed++
			confirmed[row.EventID] = true
		default:
			outcome.Decisions.Open++
		}
		if verdicts[row.EventID] != storage.AIAssessmentVerdictBenign {
			candidates = append(candidates, row)
		}
	}

	// The verdict orders the candidates, keeping the score order within one.
	sort.SliceStable(candidates, func(i, j int) bool {
		return agentRunVerdictRank[verdicts[candidates[i].EventID]] < agentRunVerdictRank[verdicts[candidates[j].EventID]]
	})
	seenRecords := make(map[string]bool)
	for _, row := range candidates {
		record := caseSourceRecordKey(row)
		if seenRecords[record] {
			continue
		}
		seenRecords[record] = true
		title := row.Title
		if title == "" {
			title = row.Entity
		}
		outcome.Top = append(outcome.Top, agentRunOutcomeItem{
			EventID:   row.EventID,
			Title:     title,
			Score:     row.Score,
			Verdict:   verdicts[row.EventID],
			Confirmed: confirmed[row.EventID],
		})
		if len(outcome.Top) == agentRunOutcomeTopItems {
			break
		}
	}
	return outcome, nil
}

// caseSourceRecordKey identifies the source record of an event as the Case
// view groups them (sourceRecordKey in web/src/components/CaseView.tsx).
func caseSourceRecordKey(row storage.EventRow) string {
	if row.ObjectID == "" {
		return "event\x00" + row.EventID
	}
	line := ""
	if row.SourceLine != 0 {
		line = strconv.FormatInt(row.SourceLine, 10)
	}
	return strings.Join([]string{"record", row.Hostname, row.SourceFile, line, row.ObjectID}, "\x00")
}
