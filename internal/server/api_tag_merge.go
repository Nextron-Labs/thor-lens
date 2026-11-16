package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// HandleMergeTags gives every tag named in sources the name target, an
// analyst's and an agent's alike (storage.MergeTags), and answers what it
// did with the merge ID that HandleUndoTagMerge takes.
func (h *APIHandler) HandleMergeTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sources []string `json:"sources"`
		Target  string   `json:"target"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	merge, err := h.annotations.MergeTags(req.Sources, req.Target)
	var limit *storage.InputLimitError
	var notFound *storage.TagNotFoundError
	switch {
	case err == nil:
		writeJSON(w, merge)
	case errors.Is(err, storage.ErrDotOnlyTag):
		writeError(w, http.StatusBadRequest, "Tag must not consist only of dots")
	case errors.As(err, &limit):
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Tag must be between 1 and %d characters", storage.MaxTagBytes))
	case errors.Is(err, storage.ErrNoTagsToMerge):
		writeError(w, http.StatusBadRequest, "Choose at least one tag other than the target")
	case errors.Is(err, storage.ErrReservedCaseDispositionTag):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &notFound):
		writeError(w, http.StatusNotFound, "Tag not found: "+notFound.Tag)
	default:
		writeInternalError(w, r, "Failed to merge tags", err)
	}
}

// HandleUndoTagMerge reverts the merge the path names, unless its tags
// changed since.
func (h *APIHandler) HandleUndoTagMerge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid merge ID")
		return
	}
	switch err := h.annotations.UndoTagMerge(id); {
	case err == nil:
		writeJSON(w, map[string]string{"status": "ok"})
	case errors.Is(err, storage.ErrTagMergeNotFound):
		writeError(w, http.StatusNotFound, "Tag merge not found or already undone")
	case errors.Is(err, storage.ErrTagMergeChanged):
		writeError(w, http.StatusConflict, "The merged tags changed after the merge, so it can no longer be undone exactly")
	default:
		writeInternalError(w, r, "Failed to undo the tag merge", err)
	}
}
