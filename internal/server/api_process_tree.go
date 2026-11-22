package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// processTreeResponse is the process snapshot of the scan a process event
// belongs to. Nodes are in tree order, a parent before its children, and
// parent_id names a node's parent by its id.
type processTreeResponse struct {
	EventID     string `json:"event_id"`
	PivotNodeID int    `json:"pivot_node_id"`
	// ScanKey is the key of the scan in GET /api/process-scans.
	ScanKey string `json:"scan_key"`
	// ProcessCount counts the processes THOR logged; nodes also holds the
	// ancestors known only from a child's parent_info or tree field.
	ProcessCount int                       `json:"process_count"`
	Truncated    bool                      `json:"truncated"`
	Nodes        []storage.ProcessTreeNode `json:"nodes"`
}

// HandleProcessTree returns the process tree around a process event: every
// process of the same scan, each with its relation to the event's process.
func (h *APIHandler) HandleProcessTree(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if eventID == "" {
		writeError(w, http.StatusBadRequest, "Event ID required")
		return
	}

	tree, err := h.query.GetProcessTreeContext(r.Context(), eventID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "Event not found")
		case errors.Is(err, storage.ErrProcessTreePivotNotProcess):
			writeError(w, http.StatusBadRequest, "The event is not a process, so it has no process tree")
		case errors.Is(err, storage.ErrProcessTreePivotMissingPID):
			writeError(w, http.StatusBadRequest, "The process has no PID, so it cannot be placed in a process tree")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to load the process tree", err)
		}
		return
	}

	writeJSON(w, &processTreeResponse{
		EventID:      tree.Pivot.EventID,
		PivotNodeID:  tree.PivotNodeID,
		ScanKey:      tree.ScanKey,
		ProcessCount: tree.ProcessCount,
		Truncated:    tree.Truncated,
		Nodes:        tree.Nodes,
	})
}

// processScansResponse lists the scans that logged processes. event_id of a
// scan opens its process tree.
type processScansResponse struct {
	Scans []storage.ProcessScan `json:"scans"`
	// Truncated reports that the case has more such scans than are listed.
	Truncated bool `json:"truncated"`
}

// HandleProcessScans returns the scans whose processes the Processes view
// can show.
func (h *APIHandler) HandleProcessScans(w http.ResponseWriter, r *http.Request) {
	scans, truncated, err := h.query.ListProcessScansContext(r.Context())
	if err != nil {
		if !requestCancelled(w, r) {
			writeInternalError(w, r, "Failed to list the scans with processes", err)
		}
		return
	}
	writeJSON(w, &processScansResponse{Scans: scans, Truncated: truncated})
}

// HandleProcessDetail returns what THOR recorded about the process of a
// process event: connections, handles, memory findings, and the other
// objects of the scan that name its image.
func (h *APIHandler) HandleProcessDetail(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if eventID == "" {
		writeError(w, http.StatusBadRequest, "Event ID required")
		return
	}
	detail, err := h.query.GetProcessDetailContext(r.Context(), eventID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "Event not found")
		case errors.Is(err, storage.ErrProcessTreePivotNotProcess):
			writeError(w, http.StatusBadRequest, "The event is not a process")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to load the process details", err)
		}
		return
	}
	writeJSON(w, detail)
}
