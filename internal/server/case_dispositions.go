package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// maxCaseDispositionPoints bounds one POST /api/case-dispositions: the events
// it names and the timeline points it decides. The decisions are written in
// one annotations transaction, which holds the write lock that agent
// annotations and other decisions wait for. The Case view selects at most 500
// items, whose records have at most five points each in the review case, and
// its Undo names each point of a decision.
const maxCaseDispositionPoints = 5000

const (
	// caseDispositionScopeRecord decides every timeline point of the source
	// record of each named event, loaded in the Case view or not.
	caseDispositionScopeRecord = "record"
	// caseDispositionScopeEvent decides the named events only: Undo returns
	// each point of a decision to the decision it had before.
	caseDispositionScopeEvent = "event"
)

// caseDispositionGroup is one decision of a batch and the events it covers.
type caseDispositionGroup struct {
	Disposition string   `json:"disposition"`
	Reason      string   `json:"reason,omitempty"`
	Note        string   `json:"note,omitempty"`
	EventIDs    []string `json:"event_ids"`
}

// caseDispositionPoint is one timeline point a batch decided and the decision
// it had before, null when it never had one.
type caseDispositionPoint struct {
	EventID  string                   `json:"event_id"`
	Previous *storage.CaseDisposition `json:"previous"`
	Changed  bool                     `json:"changed"`
}

// caseDispositionResult lists the points that a decision on one named event
// covered.
type caseDispositionResult struct {
	EventID string                 `json:"event_id"`
	Points  []caseDispositionPoint `json:"points"`
}

// caseDecisionFailure is why a batch was refused or failed; nothing of it was
// written.
type caseDecisionFailure struct {
	status  int
	message string
	// missing names the events the timeline does not have (404).
	missing []string
	// err is the cause of a 500.
	err error
}

func refusedCaseDecision(format string, args ...any) *caseDecisionFailure {
	return &caseDecisionFailure{status: http.StatusBadRequest, message: fmt.Sprintf(format, args...)}
}

// write answers the failure; a 500 says failure in the analyst's words.
func (f *caseDecisionFailure) write(w http.ResponseWriter, r *http.Request, failure string) {
	switch {
	case f.err != nil:
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, failure, f.err)
	case f.missing != nil:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_ = json.NewEncoder(w).Encode(struct {
			Error   string   `json:"error"`
			Missing []string `json:"missing_event_ids"`
		}{f.message, f.missing})
	default:
		writeError(w, f.status, f.message)
	}
}

// HandleSetCaseDispositions records the analyst's decisions on several Case
// items in one request: the Case view's verdicts, bulk verdicts, restores and
// their Undo. Each decision names a disposition (dismissed or confirmed with
// its reason and optional note, or active to end the current decision) and the
// events it covers. By default a decision covers every timeline point of each
// event's source record; scope "event" covers the named events only.
//
// The batch is decided whole or not at all, in one transaction: a malformed
// request answers 400, an event the timeline does not have 404 with the
// missing IDs, and neither writes anything. The answer lists, for each named
// event in request order, the points decided and the decision each had
// before, which Undo returns them to.
func (h *APIHandler) HandleSetCaseDispositions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Decisions []caseDispositionGroup `json:"decisions"`
		Scope     string                 `json:"scope,omitempty"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = caseDispositionScopeRecord
	}
	if scope != caseDispositionScopeRecord && scope != caseDispositionScopeEvent {
		writeError(w, http.StatusBadRequest, "scope must be record or event")
		return
	}
	results, failure := h.decideCaseEvents(r.Context(), req.Decisions, scope == caseDispositionScopeRecord)
	if failure != nil {
		failure.write(w, r, "Failed to save the case decisions")
		return
	}
	// Two named events of one record list the same points.
	changed := make(map[string]bool)
	for _, result := range results {
		for _, point := range result.Points {
			if point.Changed {
				changed[point.EventID] = true
			}
		}
	}
	writeJSON(w, struct {
		Results []caseDispositionResult `json:"results"`
		Changed int                     `json:"changed"`
	}{results, len(changed)})
}

// decideCaseEvents validates groups and records them in one transaction, for
// each named event its whole source record when wholeRecords is set. It
// returns one result per distinct named event, in request order.
func (h *APIHandler) decideCaseEvents(
	ctx context.Context,
	groups []caseDispositionGroup,
	wholeRecords bool,
) ([]caseDispositionResult, *caseDecisionFailure) {
	count := 0
	for _, group := range groups {
		count += len(group.EventIDs)
	}
	if count == 0 || count > maxCaseDispositionPoints {
		return nil, refusedCaseDecision("decisions must name between 1 and %d events", maxCaseDispositionPoints)
	}
	// The decision of each named event, by its index in groups.
	groupOf := make(map[string]int, count)
	named := make([]string, 0, count)
	for i := range groups {
		groups[i].Disposition = strings.TrimSpace(groups[i].Disposition)
		group := groups[i]
		if err := storage.ValidateCaseEventDecision(group.Disposition, group.Reason, group.Note); err != nil {
			return nil, refusedCaseDecision("decisions[%d]: %v", i, err)
		}
		for j, eventID := range group.EventIDs {
			if !apiEventIDPattern.MatchString(eventID) {
				return nil, refusedCaseDecision("decisions[%d].event_ids[%d]: invalid event ID", i, j)
			}
			if other, seen := groupOf[eventID]; seen {
				if other != i {
					return nil, refusedCaseDecision("event %s is in two decisions", eventID)
				}
				continue
			}
			groupOf[eventID] = i
			named = append(named, eventID)
		}
	}

	var points map[string][]string
	var err error
	if wholeRecords {
		points, err = h.query.SourceRecordPointsContext(ctx, named)
	} else {
		var existing []string
		existing, err = h.query.ExistingEventIDsContext(ctx, named)
		points = make(map[string][]string, len(existing))
		for _, eventID := range existing {
			points[eventID] = []string{eventID}
		}
	}
	if err != nil {
		return nil, &caseDecisionFailure{err: err}
	}
	var missing []string
	for _, eventID := range named {
		if len(points[eventID]) == 0 {
			missing = append(missing, eventID)
		}
	}
	if len(missing) > 0 {
		return nil, &caseDecisionFailure{
			status:  http.StatusNotFound,
			message: fmt.Sprintf("%d of %d events are not in the timeline", len(missing), len(named)),
			missing: missing,
		}
	}

	// Each point is decided once. Two decisions that cover one source record
	// are refused: neither would be the analyst's decision on all of it.
	groupOfPoint := make(map[string]int)
	var decisions []storage.CaseEventDecision
	for _, eventID := range named {
		i := groupOf[eventID]
		for _, point := range points[eventID] {
			if other, seen := groupOfPoint[point]; seen {
				if other != i {
					return nil, refusedCaseDecision("two decisions cover the source record of event %s", eventID)
				}
				continue
			}
			groupOfPoint[point] = i
			if len(decisions) == maxCaseDispositionPoints {
				return nil, refusedCaseDecision(
					"the decisions cover more than %d timeline points; decide fewer items at a time", maxCaseDispositionPoints)
			}
			decisions = append(decisions, storage.CaseEventDecision{
				EventID: point,
				Status:  groups[i].Disposition,
				Reason:  groups[i].Reason,
				Note:    groups[i].Note,
			})
		}
	}
	changes, err := h.annotations.DecideCaseEvents(decisions)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidCaseDispositionReason) || errors.Is(err, storage.ErrInvalidCaseDispositionNote) {
			return nil, refusedCaseDecision("%v", err)
		}
		return nil, &caseDecisionFailure{err: err}
	}
	changeOf := make(map[string]storage.CaseDecisionChange, len(changes))
	for _, change := range changes {
		changeOf[change.EventID] = change
	}
	results := make([]caseDispositionResult, len(named))
	for i, eventID := range named {
		result := caseDispositionResult{EventID: eventID, Points: make([]caseDispositionPoint, len(points[eventID]))}
		for j, point := range points[eventID] {
			change := changeOf[point]
			result.Points[j] = caseDispositionPoint{EventID: point, Previous: change.Previous, Changed: change.Changed}
		}
		results[i] = result
	}
	return results, nil
}
