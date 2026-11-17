package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// agentRunOutcomesMax is the most runs one outcomes request names.
const agentRunOutcomesMax = 100

// agentRunOutcomesAnswer is the answer of GET /api/agents/run-outcomes.
type agentRunOutcomesAnswer struct {
	// Outcomes holds one outcome per run with a record, in the order the
	// request named them.
	Outcomes []*agentRunOutcome `json:"outcomes"`
	// NotFound names the runs without a record.
	NotFound []string `json:"not_found"`
}

// HandleGetAgentRunOutcomes answers what several agent runs left in the
// case, each as GET /api/agents/runs/{run_id}/outcome would, from one query
// of their events. run_id names a run and repeats, at most
// agentRunOutcomesMax times; a run named twice is answered once.
func (h *APIHandler) HandleGetAgentRunOutcomes(w http.ResponseWriter, r *http.Request) {
	if h.annotations == nil {
		writeError(w, http.StatusServiceUnavailable, "Annotations store not available")
		return
	}
	named := r.URL.Query()["run_id"]
	if len(named) > agentRunOutcomesMax {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("name at most %d runs per request", agentRunOutcomesMax))
		return
	}
	answer := agentRunOutcomesAnswer{Outcomes: []*agentRunOutcome{}, NotFound: []string{}}
	runIDs := make([]string, 0, len(named))
	seen := make(map[string]bool, len(named))
	for _, runID := range named {
		runID = strings.TrimSpace(runID)
		if runID == "" || seen[runID] {
			continue
		}
		seen[runID] = true
		if _, err := h.agentService.GetRunStatus(runID); err != nil {
			if errors.Is(err, status.ErrRunNotFound) {
				answer.NotFound = append(answer.NotFound, runID)
				continue
			}
			writeAgentError(w, r, "Failed to load agent run", err)
			return
		}
		runIDs = append(runIDs, runID)
	}
	if len(seen) == 0 {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}
	if len(runIDs) > 0 {
		outcomes, err := h.agentRunOutcomes(r.Context(), runIDs)
		if err != nil {
			if requestCancelled(w, r) {
				return
			}
			writeInternalError(w, r, "Failed to load agent run outcomes", err)
			return
		}
		answer.Outcomes = outcomes
	}
	writeJSON(w, answer)
}
