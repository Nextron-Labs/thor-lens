package server

import (
	"math"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"
)

// logRequests logs every request once it has been answered: its method, its
// path, the status and how long it took. A request that changes something
// (an /api request other than GET, HEAD or OPTIONS) and every 4xx and 5xx
// answer are logged at info level, the reads that the web UI polls and the
// static files at debug level. The query string and the bodies stay out of
// the log: they can hold search terms and evidence.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		event := log.Debug()
		if status >= http.StatusBadRequest || (isUnderPath(r.URL.Path, "/api") && !isSafeMethod(r.Method)) {
			event = log.Info()
		}
		elapsed := float64(time.Since(started)) / float64(time.Millisecond)
		event.Str("method", r.Method).Str("path", r.URL.Path).Int("status", status).
			Float64("duration_ms", math.Round(elapsed*1000)/1000).Msg("HTTP request")
	})
}

// statusRecorder keeps the status of an answer. It stays an http.Flusher,
// which the MCP transports need, and Unwrap lets http.ResponseController reach
// the connection's own writer.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusRecorder) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
