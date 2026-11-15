package ingest

import (
	"errors"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// ErrNothingToAcknowledge is AcknowledgeHealth's answer when the session
// health is not degraded, or none of the causes seen is current.
var ErrNothingToAcknowledge = errors.New("the receiver session has no health cause to acknowledge")

// maxHealthAcknowledgements bounds the acknowledgements a session keeps; the
// log keeps every one.
const maxHealthAcknowledgements = 100

// AcknowledgeHealth records that by, through client, acknowledged the causes
// of a degraded session health that seen counts, as the analyst saw them in a
// snapshot's HealthCauses. It clears as many of each cause as seen counts and
// no more, so a cause that arrived after the snapshot keeps the session
// degraded. A session that an earlier version degraded has no recorded
// causes; acknowledging nothing clears it. Causes that a scan carries are not
// acknowledged: removing the scan clears them (see summaryFromManifest).
//
// The acknowledgement is durable when AcknowledgeHealth returns. It is refused
// with ErrNothingToAcknowledge when the health is not degraded or none of the
// causes seen is current, and while the session is not open or waiting for
// its seal to be retried.
func (r *Receiver) AcknowledgeHealth(by, client string, seen map[string]int64) error {
	r.finalizeMu.Lock()
	defer r.finalizeMu.Unlock()
	r.processMu.Lock()
	defer r.processMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	switch r.state.Lifecycle {
	case LifecyclePublished:
		return ErrAlreadyFinalized
	case LifecycleFinalizing:
		return ErrFinalizing
	case LifecycleReceiveFailed:
		return ErrReceiveFailed
	}
	if r.state.Health != HealthDegraded {
		return ErrNothingToAcknowledge
	}
	acknowledged := make(map[string]int64)
	for cause, count := range r.state.HealthCauses {
		if amount := min(count, seen[cause]); amount > 0 {
			acknowledged[cause] = amount
		}
	}
	if len(r.state.HealthCauses) > 0 && len(acknowledged) == 0 {
		return ErrNothingToAcknowledge
	}
	for cause, amount := range acknowledged {
		if r.state.HealthCauses[cause] -= amount; r.state.HealthCauses[cause] == 0 {
			delete(r.state.HealthCauses, cause)
		}
	}
	if len(r.state.HealthCauses) == 0 {
		r.state.Health = HealthHealthy
		r.state.HealthCauses = nil
	}
	record := timeline.IngestionHealthAcknowledgement{
		AcknowledgedAt: time.Now().UTC(), By: by, Client: client, Health: string(HealthDegraded),
	}
	if len(acknowledged) > 0 {
		record.Causes = acknowledged
	}
	r.state.HealthAcknowledgements = append(r.state.HealthAcknowledgements, record)
	if excess := len(r.state.HealthAcknowledgements) - maxHealthAcknowledgements; excess > 0 {
		r.state.HealthAcknowledgements = r.state.HealthAcknowledgements[excess:]
	}
	r.dirtyManifest = true
	if err := r.flushLocked(); err != nil {
		r.failLocked("could not checkpoint the health acknowledgement", err)
		return fmt.Errorf("checkpoint the health acknowledgement")
	}
	log.Info().Str("case", r.cfg.CaseName).Str("by", by).Str("client", client).
		Interface("causes", acknowledged).Str("health", string(r.state.Health)).
		Msg("Network ingestion session health acknowledged")
	return nil
}
