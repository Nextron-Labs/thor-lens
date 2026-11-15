package ingest

import (
	"errors"
	"fmt"
	"net"
	"runtime/debug"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// recordParser parses each received frame. It is parseRecord; tests replace
// it to make the parse of a frame panic.
var recordParser = parseRecord

// errRecordParsePanicked is the reason a receiver diagnostic gives for a
// frame whose parse panicked. The panic value is only logged.
var errRecordParsePanicked = errors.New("THOR Lens could not parse the frame because of an internal error")

// recordParsePanicLog limits the log entries of frames whose parse panicked
// to ten a minute: a sender can send any number of them, and each is kept as
// a receiver diagnostic anyway.
var recordParsePanicLog = &zerolog.BurstSampler{Burst: 10, Period: time.Minute}

// parseRecordGuarded is parseRecord, except that a panic in the parse is
// logged with its stack and returned as errRecordParsePanicked. The caller
// keeps the frame as a receiver diagnostic, like any other frame that is not
// a record, so it never reaches a spool that a restart would parse again.
func parseRecordGuarded(frame []byte) (payload []byte, envelope recordEnvelope, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logger := log.Logger.Sample(recordParsePanicLog)
			logger.Error().Str("panic", fmt.Sprint(recovered)).Int("frame_bytes", len(frame)).Bytes("stack", debug.Stack()).
				Msg("Network ingestion record parse panicked; the frame is kept as a receiver diagnostic")
			payload, envelope, err = nil, recordEnvelope{}, errRecordParsePanicked
		}
	}()
	return recordParser(frame)
}

// handleConnectionGuarded is handleConnection, except that a panic on the
// connection's goroutine ends only that connection: handleConnection's
// deferred cleanup closes and forgets it, and the panic is logged with its
// stack and counted as a transport error.
func (r *Receiver) handleConnectionGuarded(connection net.Conn) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Error().Str("case", r.cfg.CaseName).Str("panic", fmt.Sprint(recovered)).Bytes("stack", debug.Stack()).
				Msg("Network ingestion connection panicked; the connection is closed")
			r.recordTransportError()
		}
	}()
	r.handleConnection(connection)
}
