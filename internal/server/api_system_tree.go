package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// systemsResponse lists the scans of the case, each the scan of one system.
type systemsResponse struct {
	Systems []storage.SystemScan `json:"systems"`
	// Truncated reports that the case has more scans than are listed.
	Truncated bool `json:"truncated"`
}

// HandleSystems returns the scans whose trees the System view can show.
func (h *APIHandler) HandleSystems(w http.ResponseWriter, r *http.Request) {
	systems, truncated, err := h.query.ListSystemsContext(r.Context())
	if err != nil {
		if !requestCancelled(w, r) {
			writeInternalError(w, r, "Failed to list the systems of the case", err)
		}
		return
	}
	writeJSON(w, &systemsResponse{Systems: systems, Truncated: truncated})
}

// systemTreeResponse is one level of a file or registry tree, or what a
// search of that tree found.
type systemTreeResponse struct {
	Kind   string `json:"kind"`
	System string `json:"system"`
	// Path is the entry whose children nodes holds; empty for the roots and
	// for a search.
	Path   string                   `json:"path"`
	Search string                   `json:"search,omitempty"`
	Nodes  []storage.SystemTreeNode `json:"nodes"`
	// Total counts the entries; nodes holds fewer when Truncated is set.
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

// HandleSystemTree returns the entries below a path of the file or registry
// tree of a scan, or the paths that contain the search text.
func (h *APIHandler) HandleSystemTree(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	query := storage.SystemTreeQuery{
		Kind:       strings.TrimSpace(values.Get("kind")),
		ScanKey:    values.Get("system"),
		Path:       values.Get("path"),
		Search:     strings.TrimSpace(values.Get("q")),
		ScoredOnly: values.Get("scored") == "1",
		// Of a file tree: the paths other objects name without a file or an
		// MFT entry in the log.
		ReferencedOnly: values.Get("referenced") == "1",
	}
	if query.ScanKey == "" {
		writeError(w, http.StatusBadRequest, "system is required: a key from GET /api/systems")
		return
	}
	level, err := h.query.GetSystemTreeLevelContext(r.Context(), query)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrSystemTreeKind):
			writeError(w, http.StatusBadRequest, "kind must be files or registry")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to load the tree", err)
		}
		return
	}
	response := &systemTreeResponse{
		Kind:      query.Kind,
		System:    query.ScanKey,
		Search:    query.Search,
		Nodes:     level.Nodes,
		Total:     level.Total,
		Truncated: level.Total > len(level.Nodes),
	}
	if query.Search == "" {
		response.Path = query.Path
	}
	writeJSON(w, response)
}

// HandleSystemLocation returns where an event is in the trees of its scan:
// the scan, and the tree and path that hold it, if any.
func (h *APIHandler) HandleSystemLocation(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if eventID == "" {
		writeError(w, http.StatusBadRequest, "Event ID required")
		return
	}
	location, err := h.query.GetSystemLocationContext(r.Context(), eventID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "Event not found")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to locate the event", err)
		}
		return
	}
	writeJSON(w, location)
}
