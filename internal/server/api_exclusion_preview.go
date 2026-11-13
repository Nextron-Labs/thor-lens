package server

import (
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// exclusionMatchesResponse names the timeline rows that an exclusion pattern,
// or the saved filters together, hide over the whole case, regardless of any
// other filter: the counts add_exclusion_filter reports to MCP clients.
type exclusionMatchesResponse struct {
	Pattern        string   `json:"pattern,omitempty"`
	HiddenEvents   int64    `json:"hidden_events"`
	TotalEvents    int64    `json:"total_events"`
	HiddenMaxScore *float64 `json:"hidden_max_score"`
	CountBasis     string   `json:"count_basis"`
}

func writeExclusionMatches(w http.ResponseWriter, pattern string, matches *storage.ExclusionMatches) {
	writeJSON(w, exclusionMatchesResponse{
		Pattern:        pattern,
		HiddenEvents:   matches.HiddenRows,
		TotalEvents:    matches.TotalRows,
		HiddenMaxScore: matches.MaxHiddenScore,
		CountBasis:     "timeline_rows",
	})
}

// HandlePreviewExclusionFilter counts the rows that the pattern parameter
// would hide as an exclusion filter, without saving it: the web UI asks with
// these counts before it saves one.
func (h *APIHandler) HandlePreviewExclusionFilter(w http.ResponseWriter, r *http.Request) {
	pattern, err := storage.NormalizeExclusionPattern(r.URL.Query().Get("pattern"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	matches, err := h.query.CountExclusionMatchesContext(r.Context(), pattern)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeInternalError(w, r, "Failed to count the rows the pattern hides", err)
		return
	}
	writeExclusionMatches(w, pattern, matches)
}

// HandleExclusionFiltersHidden counts the rows that the saved exclusion
// filters hide together, for the scope bar of the web UI.
func (h *APIHandler) HandleExclusionFiltersHidden(w http.ResponseWriter, r *http.Request) {
	patterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		writeInternalError(w, r, "Failed to load exclusion filters", err)
		return
	}
	matches, err := h.query.CountExclusionSetMatchesContext(r.Context(), patterns)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeInternalError(w, r, "Failed to count the rows the exclusion filters hide", err)
		return
	}
	writeExclusionMatches(w, "", matches)
}
