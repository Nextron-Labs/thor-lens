package mcp

import (
	"bytes"
	"context"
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
	open map[string]mcpSession // by session ID
}

// mcpSession is one open session: its opening order and the client name its
// initialize gave, which exclusion filters record.
type mcpSession struct {
	order  uint64
	client string
}

// start opens a session for the named client and returns its ID.
func (s *mcpSessions) start(client string) string {
	id := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = make(map[string]mcpSession)
	}
	if len(s.open) >= maxOpenSessions {
		oldest, order := "", ^uint64(0)
		for candidate, opened := range s.open {
			if opened.order < order {
				oldest, order = candidate, opened.order
			}
		}
		delete(s.open, oldest)
	}
	s.next++
	s.open[id] = mcpSession{order: s.next, client: client}
	return id
}

// lookup returns the session's client name and whether the session is open.
func (s *mcpSessions) lookup(id string) (client string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.open[id]
	return session.client, ok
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
		if r.Method == http.MethodPost {
			if client, ok := initializeClientName(r); ok {
				w.Header().Set(mcpprotocol.SessionIDHeader, h.sessions.start(client))
				next.ServeHTTP(w, r)
				return
			}
		}
		id := r.Header.Get(mcpprotocol.SessionIDHeader)
		if id == "" {
			writeTransportError(w, http.StatusBadRequest, mcpprotocol.SessionIDHeader+" header is required: send initialize first and repeat the session ID it returns on every later request")
			return
		}
		client, ok := h.sessions.lookup(id)
		if !ok {
			writeTransportError(w, http.StatusNotFound, SessionEndedMessage)
			return
		}
		if r.Method == http.MethodDelete {
			h.sessions.end(id)
		}
		// mcp-go is stateless here and knows no client of a later request;
		// the tools read the session's client name from the context.
		next.ServeHTTP(w, r.WithContext(withSessionClientName(r.Context(), client)))
	})
}

// initializeClientName reports whether the body of r is an initialize
// request, and the client name it gives. limitRequestBody has read the body
// into memory; it is put back for mcp-go.
func initializeClientName(r *http.Request) (string, bool) {
	body, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var message struct {
		Method string `json:"method"`
		Params struct {
			ClientInfo struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	if err != nil || json.Unmarshal(body, &message) != nil || message.Method != string(mcpgo.MethodInitialize) {
		return "", false
	}
	return message.Params.ClientInfo.Name, true
}

type sessionClientNameKey struct{}

func withSessionClientName(ctx context.Context, client string) context.Context {
	return context.WithValue(ctx, sessionClientNameKey{}, client)
}

// sessionClientName is the client name of the Streamable HTTP session that a
// tool call belongs to, or "" when it has none.
func sessionClientName(ctx context.Context) string {
	client, _ := ctx.Value(sessionClientNameKey{}).(string)
	return client
}
