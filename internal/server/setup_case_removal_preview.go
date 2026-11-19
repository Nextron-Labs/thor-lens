package server

import (
	"net/http"
	"os"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// caseRemovalPreview is what the delete-case dialog shows besides the facts of
// the case card: the time range of the evidence, the work saved in the case,
// and whether the raw records of a received case go with it.
type caseRemovalPreview struct {
	Name  string     `json:"name"`
	MinTs *time.Time `json:"min_ts,omitempty"`
	MaxTs *time.Time `json:"max_ts,omitempty"`
	// ReceiveSession is set when the receive session that keeps the case's
	// raw received records is deleted with it.
	ReceiveSession bool `json:"receive_session,omitempty"`
	// OpenElsewhere is set when another THOR Lens process has the case open:
	// its work is not counted, and deleting it is refused.
	OpenElsewhere bool `json:"open_elsewhere,omitempty"`
	// SavedWork is missing when the work could not be counted.
	SavedWork *storage.CaseWorkCounts `json:"saved_work,omitempty"`
}

// handleCaseRemovalPreview answers GET /api/cases/{name}/removal-preview. The
// dialog asks for it when it opens: the case list's counts may be minutes old
// by then, and a deletion is decided on current ones.
// The saved work is read from the case's SQLite files read-only (see
// storage.ReadCaseWorkCounts), and not at all while another THOR Lens process
// has the case open: its databases are that process's to write. Whether it
// has is read from the case lock, which is neither taken nor written.
func (h *caseHost) handleCaseRemovalPreview(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	caseDir, err := h.caseDirForName(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	root, err := os.OpenRoot(h.casesDir)
	if err != nil {
		writeInternalError(w, r, "could not open cases directory", err)
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		writeError(w, http.StatusNotFound, "case not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "could not inspect case", err)
		return
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "case is not a regular case directory")
		return
	}
	caseRoot, err := root.OpenRoot(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	valid := isRemovableCase(caseRoot)
	_ = caseRoot.Close()
	if !valid {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read case metadata")
		return
	}

	preview := caseRemovalPreview{
		Name: name, MinTs: meta.MinTs, MaxTs: meta.MaxTs,
		ReceiveSession: h.receiveSessionOf(root, name) != "",
	}
	h.runtimeMu.RLock()
	openHere := h.runtime != nil && sameCaseDirectory(h.runtime.caseDir, caseDir)
	h.runtimeMu.RUnlock()
	switch {
	case openHere:
		// Nothing is deleted while a case is open here; this process writes
		// its databases.
	case caseOpenElsewhere(caseDir):
		preview.OpenElsewhere = true
	default:
		counts, err := storage.ReadCaseWorkCounts(caseDir)
		if err != nil {
			log.Warn().Err(err).Str("case", name).Msg("Could not count the work saved in a case")
		} else {
			preview.SavedWork = &counts
		}
	}
	writeJSON(w, preview)
}
