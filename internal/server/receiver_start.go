package server

import (
	"strings"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// ReceiverStart says whether the network receiver listens once the service
// has opened it. A receiver whose session cannot receive does not listen: one
// that is sealed, or whose seal did not finish.
type ReceiverStart struct {
	Listening bool
	// Address is the address it listens on.
	Address string
	// Reason says why it does not listen, and what to do.
	Reason string
}

// receiverStart is the ReceiverStart of the service's receiver, or nil without
// one.
func (h *caseHost) receiverStart() *ReceiverStart {
	if h.ingestion == nil || h.ingestion.receiver == nil {
		return nil
	}
	snapshot := h.ingestion.receiver.Snapshot()
	if snapshot.Lifecycle == ingest.LifecycleOpen && snapshot.ListenAddress != "" {
		return &ReceiverStart{Listening: true, Address: snapshot.ListenAddress}
	}
	reason := "its session is " + strings.ReplaceAll(string(snapshot.Lifecycle), "_", " ")
	if snapshot.Error != "" {
		reason += " (" + snapshot.Error + ")"
	}
	switch snapshot.Lifecycle {
	case ingest.LifecyclePublished:
		reason += "; start with another --ingest-case to receive more"
	case ingest.LifecycleFinalizing, ingest.LifecycleFinalizationFailed:
		reason += "; seal it again in Operations"
	}
	return &ReceiverStart{Reason: reason}
}
