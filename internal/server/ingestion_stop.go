package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// handleStopIngestion answers POST /api/ingest/stop: receipt stops without a
// seal (see ingest.Receiver.StopReceipt), so that a case whose senders keep
// their connections open can be sealed next. The answer is the ingestion
// state, as for a seal; stopping a receiver that does not receive changes
// nothing.
func (h *caseHost) handleStopIngestion(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	if h.ingestion == nil || h.ingestion.receiver == nil {
		writeError(w, http.StatusNotFound, "network ingestion is not enabled")
		return
	}
	if err := h.ingestion.receiver.StopReceipt(); err != nil {
		if errors.Is(err, ingest.ErrClosed) {
			writeError(w, http.StatusConflict, "the network ingestion service is closed")
			return
		}
		writeInternalError(w, r, "network ingestion could not stop receiving", err)
		return
	}
	writeJSON(w, h.ingestionState())
}

// activeConnectionsMessage is the conflict message of a seal refused because
// sender connections are open. It names the idle ones, which only stopping
// receipt closes.
func activeConnectionsMessage(err error) string {
	var refusal *ingest.ActiveConnectionsError
	if !errors.As(err, &refusal) || refusal.Connections == 0 {
		return "one or more THOR senders are still connected; wait for them to disconnect, or stop receiving to close their connections, and retry"
	}
	senders, connections := fmt.Sprintf("%d THOR senders are", refusal.Connections), "their connections"
	if refusal.Connections == 1 {
		senders, connections = "1 THOR sender is", "its connection"
	}
	idleFor := "for at least " + idleAgeText(refusal.IdleAge)
	hosts := ""
	if len(refusal.IdleHosts) > 0 {
		hosts = " (" + strings.Join(refusal.IdleHosts, ", ") + ")"
	}
	switch {
	case refusal.Idle == 0:
		return fmt.Sprintf("%s still connected; wait for them to disconnect, or stop receiving to close %s, and retry", senders, connections)
	case refusal.Idle == refusal.Connections:
		return fmt.Sprintf("%s still connected but sent nothing %s%s; stop receiving to close %s, then seal", senders, idleFor, hosts, connections)
	default:
		return fmt.Sprintf("%s still connected, %d of them without sending anything %s%s; wait for the others to disconnect, or stop receiving to close every connection, and retry",
			senders, refusal.Idle, idleFor, hosts)
	}
}

func idleAgeText(age time.Duration) string {
	switch {
	case age == time.Minute:
		return "a minute"
	case age > time.Minute && age%time.Minute == 0:
		return fmt.Sprintf("%d minutes", age/time.Minute)
	default:
		return age.String()
	}
}
