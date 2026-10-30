package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"
)

// writeJSONWithETag answers like writeJSON and names the encoded body with a
// strong ETag. A request whose If-None-Match lists that ETag gets 304 Not
// Modified without a body, so a client that polls with the ETag of the answer
// it shows receives the body again only after it changed. The server still
// builds and encodes the answer for every request.
func writeJSONWithETag(w http.ResponseWriter, r *http.Request, data any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(data); err != nil {
		// writeJSON fails the same way and answers 500 with the error.
		writeJSON(w, data)
		return
	}
	sum := sha256.Sum256(body.Bytes())
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	if ifNoneMatchLists(r.Header.Values("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(body.Bytes()); err != nil {
		log.Error().Err(err).Msg("Failed to write JSON response")
	}
}

// ifNoneMatchLists reports whether If-None-Match header values list etag, or
// are "*". It compares weakly, as RFC 9110 asks for If-None-Match: W/"x"
// matches "x".
func ifNoneMatchLists(values []string, etag string) bool {
	for _, value := range values {
		for _, candidate := range strings.Split(value, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
				return true
			}
		}
	}
	return false
}
