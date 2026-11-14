package mcp

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"sync"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// maxOpenSessions bounds the Streamable HTTP sessions one handler keeps. A
// client that reconnects without ending its session leaves one behind; past
// the bound the oldest is forgotten, and its client, if still there, gets 404
// and starts a new one.
const maxOpenSessions = 1024

// SessionEndedMessage answers a request in a session that this case
// activation did not open: the case it was opened on has since been closed,
// switched or reopened, the client ended it, or the service restarted.
const SessionEndedMessage = "MCP session not found: a session ends when the case it was opened on is closed, switched or reopened; send initialize to start a new session"

// mcpSessions holds the Streamable HTTP sessions of one handler. The web
// server builds a new handler for every case activation, so a session of an
// earlier activation is unknown here.
type mcpSessions struct {
	mu   sync.Mutex
	next uint64
	open map[string]uint64 // session ID to its opening order
}

// start opens a session and returns its ID.
func (s *mcpSessions) start() string {
	id := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = make(map[string]uint64)
	}
	if len(s.open) >= maxOpenSessions {
		oldest, order := "", ^uint64(0)
		for candidate, opened := range s.open {
			if opened < order {
				oldest, order = candidate, opened
			}
		}
		delete(s.open, oldest)
	}
	s.next++
	s.open[id] = s.next
	return id
}

func (s *mcpSessions) known(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.open[id]
	return ok
}

func (s *mcpSessions) end(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.open, id)
}

// requireSession binds Streamable HTTP sessions to the handler's case
// activation. An initialize POST opens a session, whose ID the answer carries
// in Mcp-Session-Id. Every other POST, GET and DELETE must carry an ID this
// handler opened: without one it answers 400, with an unknown one 404, as the
// MCP specification prescribes, and the client then starts a new session. A
// DELETE ends its session.
//
// mcp-go stays stateless behind it. Its stateful mode answers 400, not 404,
// for a session ID it never issued, which is every ID of an earlier
// activation; it does not check the ID of a GET; and it keeps every session it
// opened until the handler is dropped, DELETE included.
func (h *Handler) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodGet, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && isInitializeRequest(r) {
			w.Header().Set(mcpprotocol.SessionIDHeader, h.sessions.start())
			next.ServeHTTP(w, r)
			return
		}
		id := r.Header.Get(mcpprotocol.SessionIDHeader)
		switch {
		case id == "":
			writeTransportError(w, http.StatusBadRequest, mcpprotocol.SessionIDHeader+" header is required: send initialize first and repeat the session ID it returns on every later request")
			return
		case !h.sessions.known(id):
			writeTransportError(w, http.StatusNotFound, SessionEndedMessage)
			return
		}
		if r.Method == http.MethodDelete {
			h.sessions.end(id)
		}
		next.ServeHTTP(w, r)
	})
}

// isInitializeRequest reports whether the body of r is an initialize request.
// limitRequestBody has read the body into memory; it is put back for mcp-go.
func isInitializeRequest(r *http.Request) bool {
	body, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var message struct {
		Method string `json:"method"`
	}
	return err == nil && json.Unmarshal(body, &message) == nil && message.Method == string(mcpgo.MethodInitialize)
}
