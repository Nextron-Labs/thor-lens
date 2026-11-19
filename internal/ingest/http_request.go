package ingest

import (
	"net"
	"regexp"
	"time"

	"github.com/rs/zerolog/log"
)

// httpRequestLine matches the first line of an HTTP request, such as
// "GET / HTTP/1.1". readFrame has taken the line end off.
var httpRequestLine = regexp.MustCompile(`^[A-Z]{3,7} \S+ HTTP/[0-9](\.[0-9])?$`)

// httpRefusal answers a web client that reached the receiver port. The
// receiver sends nothing to a THOR sender; this is for a person who opened
// the port in a browser.
const httpRefusal = "HTTP/1.1 400 Bad Request\r\n" +
	"Content-Type: text/plain; charset=utf-8\r\n" +
	"Connection: close\r\n" +
	"\r\n" +
	"This is the network receiver of THOR Lens. It takes THOR logs, not web requests.\n\n" +
	"Send a scan here with THOR:  --remote-log <this host>:<this port>:JSON:TCP\n" +
	"The web interface and MCP listen on another port of this system, 8080 unless it was changed.\n"

func isHTTPRequestLine(frame []byte) bool {
	return len(frame) <= 8<<10 && httpRequestLine.Match(frame)
}

// refuseHTTPRequest ends a connection whose first line is an HTTP request: a
// browser or another web client opened the receiver port. Its lines are not
// THOR records, and kept as diagnostics they would fill the case with one
// entry per header line and open an empty receiver case. The connection is
// answered, counted as a transport error and logged instead.
func (r *Receiver) refuseHTTPRequest(connection net.Conn) {
	_ = connection.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = connection.Write([]byte(httpRefusal))
	r.recordTransportError()
	log.Info().Str("case", r.cfg.CaseName).Str("sender", peerAddress(connection.RemoteAddr())).
		Msg("Network ingestion refused a web request on the receiver port; the web interface listens on another port")
}
