package server

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// stalledClientCase is an open case served by a real HTTP server: the
// contract case API and MCP. reached receives the path of each request that
// gets into the case.
type stalledClientCase struct {
	host    *caseHost
	api     *APIHandler
	server  *httptest.Server
	reached chan string
}

// newStalledClientCase serves the case API that caseAPI returns for api.
func newStalledClientCase(t *testing.T, caseAPI func(*APIHandler) http.Handler) *stalledClientCase {
	t.Helper()
	api := newAPIContractHandler(t)
	mcpHandler, err := mcp.NewHandlerWithCaseActivationID(api.query, api.annotations, api.caseDir, "stalled-client")
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan string, 16)
	signal := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached <- r.URL.Path
			next.ServeHTTP(w, r)
		})
	}
	runtime := &caseRuntime{
		meta:       &timeline.CaseMeta{CaseName: "stalled-client"},
		caseDir:    api.caseDir,
		apiHandler: signal(caseAPI(api)),
		mcpHTTP:    signal(mcpHandler.ServeHTTP()),
		mcpHandler: mcpHandler,
	}
	host := &caseHost{serviceCase: serviceCase{runtime: runtime}}
	routes := http.NewServeMux()
	routes.HandleFunc("/api/", host.handleCaseAPI)
	routes.HandleFunc("/mcp", host.handleMCP)
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	return &stalledClientCase{host: host, api: api, server: server, reached: reached}
}

// dial opens a connection to the server that the test closes when it ends,
// before the server.
func (c *stalledClientCase) dial(t *testing.T) *net.TCPConn {
	t.Helper()
	conn, err := net.Dial("tcp", c.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn.(*net.TCPConn)
}

// largeAnswerBytes is more than the socket buffers of both ends of a loopback
// connection hold, so writing it blocks while the client does not read.
const largeAnswerBytes = 16 << 20

// writeLargeAnswer answers with largeAnswerBytes bytes.
func writeLargeAnswer(w http.ResponseWriter, _ *http.Request) {
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for written := 0; written < largeAnswerBytes; written += len(chunk) {
		if _, err := w.Write(chunk); err != nil {
			return
		}
	}
}

// A client that stops sending its request body, or stops reading the answer,
// holds up only its own request. Its request does not hold the
// query-generation lease while it waits for the client, so a live publication
// goes ahead, and closing the case cuts the client off after a short grace
// instead of waiting for as long as the client stays connected.
func TestStalledClientHoldsUpNeitherPublicationNorClose(t *testing.T) {
	tests := []struct {
		name    string
		caseAPI func(*APIHandler) http.Handler
		stall   func(t *testing.T, c *stalledClientCase)
	}{
		{
			name: "case API request body",
			caseAPI: func(api *APIHandler) http.Handler {
				return newCaseAPIHandler(api, false)
			},
			stall: func(t *testing.T, c *stalledClientCase) {
				eventID := firstEventIDs(t, c.api, 1)[0]
				body := `{"tag":"stalled","category":"human"}`
				fmt.Fprintf(c.dial(t), "POST /api/event/%s/tags HTTP/1.1\r\nHost: %s\r\n"+
					"X-THOR-Lens-Request: 1\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
					eventID, c.server.Listener.Addr(), len(body), body[:len(body)/2])
			},
		},
		{
			name: "case API answer",
			caseAPI: func(api *APIHandler) http.Handler {
				return api.WithQuerySnapshot(http.HandlerFunc(writeLargeAnswer))
			},
			stall: func(t *testing.T, c *stalledClientCase) {
				conn := c.dial(t)
				_ = conn.SetReadBuffer(4096)
				fmt.Fprintf(conn, "GET /api/large-answer HTTP/1.1\r\nHost: %s\r\n\r\n", c.server.Listener.Addr())
			},
		},
		{
			name: "MCP request body",
			caseAPI: func(api *APIHandler) http.Handler {
				return newCaseAPIHandler(api, false)
			},
			stall: func(t *testing.T, c *stalledClientCase) {
				body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_case_info","arguments":{}}}`
				fmt.Fprintf(c.dial(t), "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\n"+
					"Accept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s",
					c.server.Listener.Addr(), len(body), body[:len(body)/2])
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := newStalledClientCase(t, test.caseAPI)
			test.stall(t, c)
			select {
			case <-c.reached:
			case <-time.After(testWaitTimeout):
				t.Fatal("the stalled request did not reach the case")
			}
			// Let the handler run into the stalled client.
			time.Sleep(200 * time.Millisecond)

			published := make(chan struct{})
			go func() {
				defer close(published)
				_, _ = c.api.query.CommitQueryGeneration(nil)
			}()
			select {
			case <-published:
			case <-time.After(3 * time.Second):
				t.Error("a live publication still waits for the stalled client after 3 s: the request holds its query-generation lease")
			}

			closed := make(chan struct{})
			var took time.Duration
			go func() {
				defer close(closed)
				start := time.Now()
				c.host.deactivateCase(true)
				took = time.Since(start)
			}()
			select {
			case <-closed:
				t.Logf("Close case took %s", took.Round(time.Millisecond))
			case <-time.After(10 * time.Second):
				t.Error("Close case still waits for the stalled client after 10 s")
			}

			// Let the waiting publication and Close finish before the case's
			// stores close: end every client connection.
			c.server.CloseClientConnections()
			for _, done := range []<-chan struct{}{published, closed} {
				select {
				case <-done:
				case <-time.After(testWaitTimeout):
					t.Fatal("the case did not settle after its clients were disconnected")
				}
			}
		})
	}
}

// blockingResponse is a ResponseWriter whose first Write waits until release
// is closed, as a download does whose client stopped reading.
type blockingResponse struct {
	header   http.Header
	written  chan struct{}
	release  chan struct{}
	once     sync.Once
	received bytes.Buffer
}

func (b *blockingResponse) Header() http.Header { return b.header }

func (b *blockingResponse) WriteHeader(int) {}

func (b *blockingResponse) Write(data []byte) (int, error) {
	b.once.Do(func() {
		close(b.written)
		<-b.release
	})
	return b.received.Write(data)
}

// A case export whose client reads slowly holds no query-generation lease
// while it waits to write, so a live publication goes ahead.
func TestSlowCaseExportDownloadDoesNotHoldUpPublication(t *testing.T) {
	handler := newCaseExportGoldenHandler(t)
	routes := newCaseAPIHandler(handler, false)
	response := &blockingResponse{header: http.Header{}, written: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(response.release) }) }
	exported := make(chan struct{})
	go func() {
		defer close(exported)
		routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/case-events/export?format=html", nil))
	}()
	t.Cleanup(func() {
		release()
		<-exported
	})
	select {
	case <-response.written:
	case <-time.After(testWaitTimeout):
		t.Fatal("the export wrote nothing")
	}

	published := make(chan struct{})
	go func() {
		defer close(published)
		_, _ = handler.query.CommitQueryGeneration(nil)
	}()
	select {
	case <-published:
	case <-time.After(3 * time.Second):
		t.Error("a live publication still waits for the export download after 3 s: the export holds its query-generation lease while it writes")
		release()
		<-published
	}
}

// A request that ends, because its client went away or the case closed,
// stops its DuckDB query instead of running it to the end. A case close
// answers 503.
func TestCancelledCaseRequestStopsItsQuery(t *testing.T) {
	api := newAPIContractHandler(t)
	eventID := firstEventIDs(t, api, 1)[0]
	routes := http.NewServeMux()
	registerCaseAPIRoutes(routes, api, false)
	for _, target := range []string{
		"/api/time-kinds",
		"/api/hostname-counts",
		"/api/event/" + eventID + "/tags",
		"/api/reference-targets?target_id=" + eventID,
	} {
		t.Run(target, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errCaseClosed)
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx))
			if response.Code != http.StatusServiceUnavailable ||
				!strings.Contains(response.Body.String(), errCaseClosed.Error()) {
				t.Errorf("GET %s after the case closed = %d %s; want 503: the query ran without the request's context",
					target, response.Code, response.Body.String())
			}
		})
	}
}
