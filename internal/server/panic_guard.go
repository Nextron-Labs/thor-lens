package server

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/rs/zerolog/log"
)

// importPanicMessage is the error of a browser import job that panicked. The
// panic value is only logged.
const importPanicMessage = "import failed: internal error (details in the service log)"

// runImportGuarded is runImport, except that a panic fails the job instead of
// ending the service. runImport's deferred cleanup has removed the upload by
// then. A job that had not finished yet ends as failed, so it no longer holds
// the import slot.
func (h *caseHost) runImportGuarded(job *importJobState) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Error().Str("case", job.job.CaseName).Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
				Msg("Browser import panicked; the import failed")
			job.update(func(current *importJobDTO) {
				switch current.Status {
				case "queued", "importing", "activating":
					current.Status = "failed"
					current.Phase = "failed"
					current.Error = importPanicMessage
				}
			})
		}
	}()
	h.runImport(job)
}

// After a panic the projection loop starts again after projectionPanicDelay,
// which doubles with each panic in a row up to projectionPanicMaxDelay. A
// loop that ran for projectionPanicMaxDelay before it panicked starts the
// count again.
const (
	projectionPanicDelay    = time.Second
	projectionPanicMaxDelay = time.Minute
)

// superviseProjection runs projectionLoop until ctx is done. A panic in a
// projection tick ends that run of the loop, not the service: the panic is
// logged with its stack, the projection drops its live state, which the next
// tick reopens from disk as a start does, and reports that it retries, and
// the loop starts again after a delay.
func (s *ingestionService) superviseProjection(ctx context.Context) {
	delay := projectionPanicDelay
	for {
		started := time.Now()
		if !s.projectionLoopRecovering(ctx) || ctx.Err() != nil {
			return
		}
		if time.Since(started) >= projectionPanicMaxDelay {
			delay = projectionPanicDelay
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, projectionPanicMaxDelay)
	}
}

// projectionLoopRecovering runs projectionLoop and reports whether it ended
// in a panic, which it recovers.
func (s *ingestionService) projectionLoopRecovering(ctx context.Context) (panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Error().Str("case", s.caseName).Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
				Msg("Live ingestion projection panicked; it will retry")
			// The panic may have left the live state half updated. The
			// projection holds no lock now: the locks of a tick are released
			// by deferred calls, which ran before this one.
			s.projectionMu.Lock()
			s.live = nil
			s.setProjectionFailure()
			s.projectionMu.Unlock()
			panicked = true
		}
	}()
	s.projectionLoop(ctx)
	return false
}
