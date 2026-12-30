package server

import (
	"context"
	"net/http"
	"strconv"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// maxListedReasonRules bounds the rules one answer of GET /api/reason-rules
// lists; the muted ones are listed whatever their place.
const maxListedReasonRules = 500

// applyMutedReasons gives the query engine the muted reasons of the case as
// its annotations hold them: none while the list is paused. It is a
// publication, so it must run outside a query-generation lease.
func applyMutedReasons(ctx context.Context, query *storage.DuckDBEngine, annotations *storage.AnnotationsStore) error {
	reasons, err := annotations.GetMutedReasons()
	if err != nil {
		return err
	}
	paused, err := annotations.MutedReasonsPaused()
	if err != nil {
		return err
	}
	if paused {
		reasons = nil
	}
	_, err = query.SetMutedReasons(ctx, reasons)
	return err
}

// mutedReasonsResponse is the list of muted reasons of a case.
type mutedReasonsResponse struct {
	Reasons []storage.MutedReason `json:"reasons"`
	// Paused reports that the case shows THOR's own scores while it keeps
	// the list.
	Paused bool `json:"paused"`
}

func (h *APIHandler) mutedReasons() (*mutedReasonsResponse, error) {
	reasons, err := h.annotations.GetMutedReasons()
	if err != nil {
		return nil, err
	}
	if reasons == nil {
		reasons = []storage.MutedReason{}
	}
	paused, err := h.annotations.MutedReasonsPaused()
	if err != nil {
		return nil, err
	}
	return &mutedReasonsResponse{Reasons: reasons, Paused: paused}, nil
}

// HandleGetMutedReasons returns the reasons the case leaves out of its
// scores.
func (h *APIHandler) HandleGetMutedReasons(w http.ResponseWriter, r *http.Request) {
	listed, err := h.mutedReasons()
	if err != nil {
		writeInternalError(w, r, "Failed to load the muted reasons", err)
		return
	}
	writeJSON(w, listed)
}

// changeMutedReasons runs one change of the list and gives the query engine
// the new list, one change at a time. The scores of the case change with it,
// so it is a publication and its routes are outside the request-wide lease
// (newCaseAPIHandler). A client that leaves does not stop it halfway.
func (h *APIHandler) changeMutedReasons(w http.ResponseWriter, r *http.Request, change func() (status int, message string, err error)) {
	h.mutedReasonsMu.Lock()
	defer h.mutedReasonsMu.Unlock()
	if status, message, err := change(); err != nil {
		writeInternalError(w, r, "Failed to change the muted reasons", err)
		return
	} else if status != 0 {
		writeError(w, status, message)
		return
	}
	if err := applyMutedReasons(context.WithoutCancel(r.Context()), h.query, h.annotations); err != nil {
		writeInternalError(w, r, "Failed to apply the muted reasons", err)
		return
	}
	listed, err := h.mutedReasons()
	if err != nil {
		writeInternalError(w, r, "Failed to load the muted reasons", err)
		return
	}
	w.Header().Set(dataVersionHeader, strconv.FormatUint(h.query.CurrentQueryGeneration(), 10))
	writeJSON(w, listed)
}

// HandleAddMutedReason mutes a reason in the whole case, or with a host on
// that host: the events that carry it keep it, and it no longer counts
// towards their score.
func (h *APIHandler) HandleAddMutedReason(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		Host string `json:"host"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	kind, name, host, err := storage.NormalizeMutedReason(req.Kind, req.Name, req.Host)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.changeMutedReasons(w, r, func() (int, string, error) {
		_, _, err := h.annotations.AddMutedReason(kind, name, host)
		return 0, "", err
	})
}

// HandleRemoveMutedReason lets a reason count again.
func (h *APIHandler) HandleRemoveMutedReason(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	h.changeMutedReasons(w, r, func() (int, string, error) {
		removed, err := h.annotations.RemoveMutedReason(id)
		if err == nil && !removed {
			return http.StatusNotFound, "This reason is not muted", nil
		}
		return 0, "", err
	})
}

// HandleSetMutedReasonsPaused shows THOR's own scores while the list is
// kept, or applies the list again.
func (h *APIHandler) HandleSetMutedReasonsPaused(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paused *bool `json:"paused"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if req.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused is required: true or false")
		return
	}
	h.changeMutedReasons(w, r, func() (int, string, error) {
		return 0, "", h.annotations.SetMutedReasonsPaused(*req.Paused)
	})
}

// reasonRuleDTO is one rule or heuristic that gave events a score.
type reasonRuleDTO struct {
	storage.ReasonRule
	// MutedID is the ID of the rule on the list of muted reasons, and 0 for
	// a rule that counts.
	MutedID int64 `json:"muted_id,omitempty"`
}

// reasonRulesResponse lists what gave the events of the case their scores.
type reasonRulesResponse struct {
	// Rules holds the rules that reach most objects, and every muted one.
	Rules     []reasonRuleDTO `json:"rules"`
	Total     int             `json:"total"`
	Truncated bool            `json:"truncated"`
	// ThorScoredObjects is the number of objects THOR gave a score,
	// ScoredObjects the number that have one without the muted reasons, and
	// MutedMaxScore the highest score of THOR among the events without one.
	ThorScoredObjects int64   `json:"thor_scored_objects"`
	ScoredObjects     int64   `json:"scored_objects"`
	MutedMaxScore     float64 `json:"muted_max_score"`
}

// HandleReasonRules returns the rules and heuristics that gave events a
// score, the one that reaches most objects first: where the noise of a case
// comes from, and what muting takes away.
func (h *APIHandler) HandleReasonRules(w http.ResponseWriter, r *http.Request) {
	listed, err := h.query.ListReasonRulesContext(r.Context())
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to list the rules of the case", err)
		return
	}
	muted, err := h.annotations.GetMutedReasons()
	if err != nil {
		writeInternalError(w, r, "Failed to load the muted reasons", err)
		return
	}
	mutedIDs := make(map[string]int64, len(muted))
	for _, reason := range muted {
		if reason.Host == "" {
			mutedIDs[storage.ReasonKey(reason.Kind, reason.Name)] = reason.ID
		}
	}
	response := &reasonRulesResponse{
		Rules:             make([]reasonRuleDTO, 0, min(len(listed.Rules), maxListedReasonRules)),
		Total:             len(listed.Rules),
		ThorScoredObjects: listed.ThorScoredObjects,
		ScoredObjects:     listed.ScoredObjects,
		MutedMaxScore:     listed.MutedMaxScore,
	}
	for index, rule := range listed.Rules {
		mutedID := mutedIDs[storage.ReasonKey(rule.Kind, rule.Name)]
		if index >= maxListedReasonRules && mutedID == 0 {
			response.Truncated = true
			continue
		}
		response.Rules = append(response.Rules, reasonRuleDTO{ReasonRule: rule, MutedID: mutedID})
	}
	writeJSON(w, response)
}
