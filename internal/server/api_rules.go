package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The Rules view: a case from the side of THOR's rules. Its routes read; a
// rule is muted through /api/muted-reasons.

// ruleDTO is one rule of the Rules view.
type ruleDTO struct {
	storage.RuleSummary
	// Muted holds the entries of the list of muted reasons for this rule:
	// the one of the whole case (no host) and those of single hosts.
	Muted []storage.MutedReason `json:"muted"`
}

// rulesResponse lists the rules of a case for the Rules view.
type rulesResponse struct {
	// Rules holds every rule that gave an object a score, the one that
	// matched most objects first, then every muted rule that matched nothing
	// here, with no objects.
	Rules     []ruleDTO `json:"rules"`
	Truncated bool      `json:"truncated"`
	// Objects counts the objects THOR scored with a rule, and Scored those
	// that have a score with the muted rules left out.
	Objects int64              `json:"objects"`
	Scored  int64              `json:"scored"`
	Hosts   []storage.RuleHost `json:"hosts"`
	// Paused reports that the case shows THOR's own scores while it keeps
	// the list of muted rules.
	Paused bool `json:"paused"`
}

// HandleRules lists the rules and heuristics that gave objects of the case a
// score, with the entries of the list of muted reasons for each; with host,
// the objects of that host alone.
func (h *APIHandler) HandleRules(w http.ResponseWriter, r *http.Request) {
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	listed, err := h.query.ListRulesContext(r.Context(), host)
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
	paused, err := h.annotations.MutedReasonsPaused()
	if err != nil {
		writeInternalError(w, r, "Failed to load the muted reasons", err)
		return
	}
	entries := make(map[string][]storage.MutedReason, len(muted))
	for _, reason := range muted {
		key := storage.ReasonKey(reason.Kind, reason.Name)
		entries[key] = append(entries[key], reason)
	}
	response := &rulesResponse{
		Rules:     make([]ruleDTO, 0, len(listed.Rules)),
		Truncated: listed.Truncated,
		Objects:   listed.Objects,
		Scored:    listed.Scored,
		Hosts:     listed.Hosts,
		Paused:    paused,
	}
	for _, rule := range listed.Rules {
		key := storage.ReasonKey(rule.Kind, rule.Name)
		response.Rules = append(response.Rules, ruleDTO{RuleSummary: rule, Muted: orEmpty(entries[key])})
		delete(entries, key)
	}
	// A muted rule that matched nothing here, such as one muted on another
	// host, is listed too, so that it can be let count again. The list holds
	// the newest first.
	for _, reason := range muted {
		key := storage.ReasonKey(reason.Kind, reason.Name)
		if listed.Truncated || entries[key] == nil {
			continue
		}
		response.Rules = append(response.Rules, ruleDTO{
			RuleSummary: storage.RuleSummary{Kind: reason.Kind, Name: reason.Name},
			Muted:       entries[key],
		})
		delete(entries, key)
	}
	writeJSON(w, response)
}

func orEmpty(reasons []storage.MutedReason) []storage.MutedReason {
	if reasons == nil {
		return []storage.MutedReason{}
	}
	return reasons
}

// ruleFromQuery reads the rule a request names by kind and name. On failure
// it writes the error response and reports false.
func ruleFromQuery(w http.ResponseWriter, r *http.Request) (storage.RuleRef, bool) {
	query := r.URL.Query()
	kind, name, _, err := storage.NormalizeMutedReason(query.Get("kind"), query.Get("name"), "")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return storage.RuleRef{}, false
	}
	return storage.RuleRef{Kind: kind, Name: name}, true
}

// HandleRuleObjects returns a page of the objects a rule matched, one row
// per object and host; with host, that host's alone.
func (h *APIHandler) HandleRuleObjects(w http.ResponseWriter, r *http.Request) {
	rule, ok := ruleFromQuery(w, r)
	if !ok {
		return
	}
	order := r.URL.Query().Get("order")
	if !storage.ValidRuleObjectOrder(order) {
		writeError(w, http.StatusBadRequest, "order must be score, entity, host, first_seen, last_seen or rules")
		return
	}
	offset, err := parseIntQuery(r, "offset", 0, 0, 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := parseIntQuery(r, "limit", 200, 1, 500)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := h.query.ListRuleObjectsContext(r.Context(), rule, r.URL.Query().Get("host"), order, offset, limit)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to list the objects of the rule", err)
		return
	}
	writeJSON(w, page)
}

// HandleRuleDetail returns what the Rules view says about one rule: what
// muting it would do (in the whole case, or on mute_host), where its objects
// are, which other rules matched them, and what the rule says about itself.
// With host it looks at that host's objects alone.
func (h *APIHandler) HandleRuleDetail(w http.ResponseWriter, r *http.Request) {
	rule, ok := ruleFromQuery(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	detail, err := h.query.GetRuleDetailContext(r.Context(), rule, query.Get("host"), query.Get("mute_host"))
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "The rule matched no object here")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to read the rule", err)
		}
		return
	}
	writeJSON(w, detail)
}
