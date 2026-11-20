// Package logging builds the process log of the THOR Lens commands.
package logging

import (
	"io"
	"os"
	"time"

	"github.com/rs/zerolog"
)

// TimeFormat is the time of every log line: RFC 3339 in UTC with
// milliseconds, so that a log kept for days orders and correlates.
const TimeFormat = "2006-01-02T15:04:05.000Z07:00"

// New returns a logger that writes to out: one JSON object per line when json
// is set, otherwise zerolog's console lines, colored only when out is a
// terminal. Every line carries the time in TimeFormat.
func New(out io.Writer, json bool) zerolog.Logger {
	if !json {
		out = zerolog.ConsoleWriter{
			Out:          out,
			NoColor:      !IsTerminal(out),
			TimeFormat:   TimeFormat,
			TimeLocation: time.UTC,
		}
	}
	return zerolog.New(out).Hook(utcTimestamp{})
}

// utcTimestamp adds the time of a line in TimeFormat. zerolog's own
// timestamp formats zerolog.TimeFieldFormat in local time, a global that
// New leaves alone.
type utcTimestamp struct{}

func (utcTimestamp) Run(event *zerolog.Event, _ zerolog.Level, _ string) {
	event.Str(zerolog.TimestampFieldName, time.Now().UTC().Format(TimeFormat))
}

// IsTerminal reports whether out is a terminal (a character device), the
// only place where color codes show as colors. In a file or a pipe they are
// bytes that every reader has to strip. What is written to a terminal is
// read by the person who started the command, not kept in a log.
func IsTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
