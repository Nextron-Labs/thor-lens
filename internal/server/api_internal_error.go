package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"syscall"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// writeInternalError answers a failure on the server's side with 500 and msg,
// which says what failed in the analyst's words. When the analyst can fix the
// cause, the answer adds it (see internalErrorReason). err itself, which can
// hold SQL and absolute paths, goes to the log with the request.
func writeInternalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	logInternalError(r, msg, err)
	if reason := internalErrorReason(err); reason != "" {
		msg += ": " + reason
	}
	writeError(w, http.StatusInternalServerError, msg)
}

// logInternalError logs a failure on the server's side with its request. The
// query string stays out of the log: it can hold what the analyst searched for.
func logInternalError(r *http.Request, msg string, err error) {
	log.Error().Err(err).Str("method", r.Method).Str("path", r.URL.Path).Msg(msg)
}

// internalErrorReason names a cause of err that the analyst can fix, or returns
// "" when there is none.
func internalErrorReason(err error) string {
	var jsonSyntax *json.SyntaxError
	var jsonType *json.UnmarshalTypeError
	switch {
	case isDiskFull(err):
		return storage.ReasonDiskFull
	case errors.Is(err, syscall.EROFS):
		return "the disk is read-only"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "a file or folder is missing"
	case errors.As(err, &jsonSyntax), errors.As(err, &jsonType):
		// Every JSON document these handlers read back is part of the case.
		return "a case file is damaged"
	}
	return storage.FailureReason(err)
}
