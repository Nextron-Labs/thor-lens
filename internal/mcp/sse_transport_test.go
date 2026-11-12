package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// These tests drive the legacy SSE transport (docs/MCP.md, "SSE
// compatibility") over real HTTP: GET /mcp/sse opens the event stream, whose
// first event names the message endpoint, and every JSON-RPC message POSTed
// there is answered on the stream instead of in the POST response.

// sseTestServer serves handler.ServeSSE the way the web server does: at
// /mcp/sse and /mcp/message. Like caseRuntime.acquireRequest, it ties every
// request context to a runtime context; deactivate ends that context, which
// is what a case deactivation does to the open MCP requests (internal/server
// tests that part).
type sseTestServer struct {
	url        string
	deactivate context.CancelFunc
}

func newSSETestServer(t *testing.T, handler *Handler) *sseTestServer {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	base := "http://" + server.Listener.Addr().String()
	transport := handler.ServeSSE()
	runtime, deactivate := context.WithCancel(context.Background())
	route := func(w http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithCancel(request.Context())
		defer cancel()
		defer context.AfterFunc(runtime, cancel)()
		transport.ServeHTTP(w, request.WithContext(ctx))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp/sse", route)
	mux.HandleFunc("/mcp/message", route)
	server.Config.Handler = mux
	server.Start()
	// Cleanups run last-in first-out: end the open streams before Close waits
	// for every request to finish.
	t.Cleanup(server.Close)
	t.Cleanup(deactivate)
	return &sseTestServer{url: base, deactivate: deactivate}
}

type sseEvent struct {
	name string
	data string
}

// sseStream reads one event stream in the background.
type sseStream struct {
	response *http.Response
	events   chan sseEvent
	ended    chan struct{} // closed when the server ends the stream
}

func openSSEStream(t *testing.T, ctx context.Context, streamURL string) *sseStream {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "text/event-stream")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", streamURL, err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	stream := &sseStream{response: response, events: make(chan sseEvent, 16), ended: make(chan struct{})}
	go func() {
		defer close(stream.ended)
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		var event sseEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if event.name != "" || event.data != "" {
					stream.events <- event
				}
				event = sseEvent{}
			case strings.HasPrefix(line, "event:"):
				event.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				event.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	return stream
}

func (s *sseStream) next(t *testing.T) sseEvent {
	t.Helper()
	select {
	case event := <-s.events:
		return event
	case <-s.ended:
		t.Fatal("the event stream ended while an event was expected")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event on the stream")
	}
	return sseEvent{}
}

// messageEndpoint reads the endpoint event that opens every stream and
// resolves it against the stream URL, as clients do.
func (s *sseStream) messageEndpoint(t *testing.T) *url.URL {
	t.Helper()
	event := s.next(t)
	if event.name != "endpoint" {
		t.Fatalf("first event = %+v, want the endpoint event", event)
	}
	endpoint, err := s.response.Request.URL.Parse(event.data)
	if err != nil {
		t.Fatalf("endpoint event %q is not a URL: %v", event.data, err)
	}
	return endpoint
}

// postSSEMessage POSTs one JSON-RPC message and returns the HTTP status and
// body. A raw string is sent as it is.
func postSSEMessage(t *testing.T, endpoint string, message any) (int, []byte) {
	t.Helper()
	payload, ok := message.(string)
	if !ok {
		encoded, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		payload = string(encoded)
	}
	response, err := http.Post(endpoint, "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body
}

// sseRequest sends a JSON-RPC request and returns its response from the
// stream. The POST itself is only acknowledged.
func sseRequest(t *testing.T, stream *sseStream, endpoint *url.URL, id int, method string, params any) map[string]any {
	t.Helper()
	status, body := postSSEMessage(t, endpoint.String(), map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if status != http.StatusAccepted || len(bytes.TrimSpace(body)) != 0 {
		t.Fatalf("POST %s = %d %q, want 202 Accepted without a body", method, status, body)
	}
	event := stream.next(t)
	if event.name != "message" {
		t.Fatalf("%s answered with event %+v, want a message event", method, event)
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(event.data), &response); err != nil {
		t.Fatalf("%s response %q is not JSON: %v", method, event.data, err)
	}
	if response["jsonrpc"] != "2.0" || response["id"] != float64(id) {
		t.Fatalf("%s response = %v, want JSON-RPC 2.0 with id %d", method, response, id)
	}
	return response
}

// sseToolResult returns the isError flag, the single text content and the
// _meta of a tools/call response.
func sseToolResult(t *testing.T, response map[string]any) (bool, string, map[string]any) {
	t.Helper()
	result, _ := response["result"].(map[string]any)
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("tools/call response = %v, want one content item", response)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	meta, _ := result["_meta"].(map[string]any)
	return result["isError"] == true, text, meta
}

func TestSSETransportRoundTrip(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	stream := openSSEStream(t, t.Context(), server.url+"/mcp/sse")
	if stream.response.StatusCode != http.StatusOK || !strings.HasPrefix(stream.response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("GET /mcp/sse = %d %q, want 200 text/event-stream", stream.response.StatusCode, stream.response.Header.Get("Content-Type"))
	}

	// The endpoint, resolved against the stream URL, is on the same origin and
	// carries only the session ID.
	endpoint := stream.messageEndpoint(t)
	streamURL := stream.response.Request.URL
	if endpoint.Scheme != streamURL.Scheme || endpoint.Host != streamURL.Host || endpoint.Path != "/mcp/message" {
		t.Fatalf("message endpoint = %s, want %s://%s/mcp/message", endpoint, streamURL.Scheme, streamURL.Host)
	}
	if query := endpoint.Query(); len(query) != 1 || query.Get("sessionId") == "" {
		t.Fatalf("message endpoint query = %q, want only a sessionId", endpoint.RawQuery)
	}

	initialize := sseRequest(t, stream, endpoint, 1, "initialize", map[string]any{
		"protocolVersion": mcpgo.LATEST_PROTOCOL_VERSION,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "sse-transport-test", "version": "1"},
	})
	result, _ := initialize["result"].(map[string]any)
	serverInfo, _ := result["serverInfo"].(map[string]any)
	capabilities, _ := result["capabilities"].(map[string]any)
	instructions, _ := result["instructions"].(string)
	if serverInfo["name"] != ServerName || capabilities["tools"] == nil || !strings.Contains(instructions, "get_case_info") {
		t.Fatalf("initialize result = %v", result)
	}

	// A notification is acknowledged and never answered: the next event on the
	// stream is the response to the next request.
	if status, body := postSSEMessage(t, endpoint.String(), map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); status != http.StatusAccepted {
		t.Fatalf("POST notifications/initialized = %d %q, want 202", status, body)
	}

	list := sseRequest(t, stream, endpoint, 2, "tools/list", map[string]any{})
	if tools, _ := list["result"].(map[string]any)["tools"].([]any); len(tools) != len(handler.server.ListTools()) {
		t.Fatalf("tools/list over SSE returned %d tools, the server has %d", len(tools), len(handler.server.ListTools()))
	}

	isError, text, meta := sseToolResult(t, sseRequest(t, stream, endpoint, 3, "tools/call", map[string]any{"name": "get_case_info", "arguments": map[string]any{}}))
	if isError {
		t.Fatalf("get_case_info over SSE failed: %s", text)
	}
	if info := decodeJSONObject(t, text); info["case_name"] != "contract" {
		t.Errorf("get_case_info case_name = %v, want contract", info["case_name"])
	}
	if meta["thor_lens_case_activation_id"] != handler.caseActivationID {
		t.Errorf("get_case_info _meta = %v, want case activation ID %q", meta, handler.caseActivationID)
	}
	if version, _ := meta["thor_lens_data_version"].(float64); version < 1 {
		t.Errorf("get_case_info _meta data version = %v, want a positive generation", meta["thor_lens_data_version"])
	}

	isError, text, _ = sseToolResult(t, sseRequest(t, stream, endpoint, 4, "tools/call", map[string]any{"name": "search_events", "arguments": map[string]any{"min_scor": 90}}))
	details := decodeJSONObject(t, text)
	if unknownArguments, _ := details["unknown_arguments"].([]any); !isError || len(unknownArguments) != 1 || unknownArguments[0] != "min_scor" {
		t.Errorf("search_events with an unknown argument over SSE = isError %v %v, want a tool error with unknown_arguments [min_scor]", isError, details)
	}

	unknown := sseRequest(t, stream, endpoint, 5, "no/such/method", map[string]any{})
	if failure, _ := unknown["error"].(map[string]any); failure["code"] != float64(mcpgo.METHOD_NOT_FOUND) {
		t.Errorf("unknown method over SSE = %v, want JSON-RPC error %d", unknown, mcpgo.METHOD_NOT_FOUND)
	}

	if got := handler.ActiveRequestCount(); got != 0 {
		t.Errorf("active request count after the answered calls = %d, want 0", got)
	}
}

// postMessageAs POSTs body to endpoint with contentType (none when empty) and
// returns the response with its body read.
func postMessageAs(t *testing.T, endpoint, contentType, body string) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, payload
}

// No SSE response carries a cross-origin allow header. mcp-go sets
// Access-Control-Allow-Origin: * on the event stream, which let a page on any
// origin read the stream and every tool result sent on it.
func TestSSETransportSendsNoCrossOriginAllowHeader(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.url+"/mcp/sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "http://other.example")
	stream, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Body.Close() })
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("GET /mcp/sse = %d, want 200", stream.StatusCode)
	}
	if got := stream.Header.Values("Access-Control-Allow-Origin"); len(got) != 0 {
		t.Errorf("GET /mcp/sse sends Access-Control-Allow-Origin %q, want none", got)
	}
	line, err := bufio.NewReader(stream.Body).ReadString('\n')
	if err != nil || line != "event: endpoint\n" {
		t.Fatalf("first stream line = %q, %v; want the endpoint event", line, err)
	}

	for _, post := range []struct {
		name, target string
	}{
		{"without a session", server.url + "/mcp/message"},
		{"with an unknown session", server.url + "/mcp/message?sessionId=not-a-session"},
	} {
		response, body := postMessageAs(t, post.target, "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if got := response.Header.Values("Access-Control-Allow-Origin"); len(got) != 0 {
			t.Errorf("POST /mcp/message %s = %d %q with Access-Control-Allow-Origin %q, want none", post.name, response.StatusCode, body, got)
		}
	}
}

// POST /mcp/message takes only a JSON body. mcp-go decodes any content type,
// so a text/plain or form POST, which a browser sends to another origin
// without asking first, reached the tools.
func TestSSEMessageEndpointRequiresJSON(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	stream := openSSEStream(t, t.Context(), server.url+"/mcp/sse")
	endpoint := stream.messageEndpoint(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, contentType := range []string{"", "text/plain", "text/plain;charset=UTF-8", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "application/json-seq"} {
		response, body := postMessageAs(t, endpoint.String(), contentType, ping)
		var refusal struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if response.StatusCode != http.StatusUnsupportedMediaType || json.Unmarshal(body, &refusal) != nil ||
			!strings.Contains(refusal.Error.Message, "application/json") {
			t.Errorf("POST /mcp/message with Content-Type %q = %d %q, want 415 with a JSON-RPC error naming application/json", contentType, response.StatusCode, body)
		}
	}
	// None of the refused messages reached the server: the next event on the
	// stream answers the next accepted request.
	response, body := postMessageAs(t, endpoint.String(), "application/json; charset=utf-8", `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /mcp/message with application/json; charset=utf-8 = %d %q, want 202", response.StatusCode, body)
	}
	if event := stream.next(t); event.name != "message" || !strings.Contains(event.data, `"id":2`) {
		t.Fatalf("event after the refused POSTs = %+v, want the answer to request 2", event)
	}
}

// The message endpoint answers in the POST response, with HTTP 400 and a
// JSON-RPC error, only when it cannot route the message to an open stream.
func TestSSEMessageEndpointRejectsMessagesWithoutAnOpenSession(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	ping := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}

	expectRPCError := func(t *testing.T, call, endpoint string, message any, code int, text string) {
		t.Helper()
		status, body := postSSEMessage(t, endpoint, message)
		var response struct {
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &response); err != nil || status != http.StatusBadRequest ||
			response.Error.Code != code || !strings.Contains(response.Error.Message, text) {
			t.Fatalf("%s = %d %q, want 400 with JSON-RPC error %d %q", call, status, body, code, text)
		}
	}
	expectRPCError(t, "POST without sessionId", server.url+"/mcp/message", ping, mcpgo.INVALID_PARAMS, "Missing sessionId")
	expectRPCError(t, "POST with an unknown sessionId", server.url+"/mcp/message?sessionId=not-a-session", ping, mcpgo.INVALID_PARAMS, "Invalid session ID")

	ctx, closeStream := context.WithCancel(t.Context())
	stream := openSSEStream(t, ctx, server.url+"/mcp/sse")
	endpoint := stream.messageEndpoint(t)
	expectRPCError(t, "POST of malformed JSON", endpoint.String(), "{", mcpgo.PARSE_ERROR, "Parse error")
	if pong := sseRequest(t, stream, endpoint, 2, "ping", nil); pong["result"] == nil {
		t.Fatalf("ping over SSE = %v, want a result", pong)
	}

	// A client that disconnects ends its session; its endpoint stops working.
	closeStream()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, body := postSSEMessage(t, endpoint.String(), ping)
		if status == http.StatusBadRequest && strings.Contains(string(body), "Invalid session ID") {
			break
		}
		if status != http.StatusAccepted || time.Now().After(deadline) {
			t.Fatalf("POST after the client disconnected = %d %q, want 400 Invalid session ID", status, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The SSE transport acknowledges a tool call before it runs it, on a
// goroutine detached from the POST. Deactivating the case must still end the
// stream, interrupt that call, and keep Close waiting until the call returns.
func TestSSESessionEndsWhenTheCaseDeactivates(t *testing.T) {
	handler := newContractHandler(t)
	started := make(chan struct{})
	interrupted := make(chan struct{})
	finish := make(chan struct{})
	// The probe holds a query-generation lease until it returns, and closing
	// the case's stores waits for that lease, so a failing run must release it.
	finishProbe := sync.OnceFunc(func() { close(finish) })
	handler.addTool(mcpgo.NewTool("sse_blocking_probe"), func(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		close(started)
		select {
		case <-ctx.Done():
			close(interrupted)
		case <-time.After(5 * time.Second):
		}
		<-finish
		return mcpgo.NewToolResultText("finished"), nil
	})
	server := newSSETestServer(t, handler)
	t.Cleanup(finishProbe)
	stream := openSSEStream(t, t.Context(), server.url+"/mcp/sse")
	endpoint := stream.messageEndpoint(t).String()

	status, body := postSSEMessage(t, endpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "sse_blocking_probe"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("POST tools/call = %d %q, want 202", status, body)
	}
	waitForMCPHandlerSignal(t, started, "the SSE tool call to start")
	if got := handler.ActiveRequestCount(); got != 1 {
		t.Fatalf("active request count during the SSE tool call = %d, want 1", got)
	}

	// What caseRuntime.beginClose does: end the open requests, then the
	// handler's own operations.
	server.deactivate()
	handler.BeginClose()

	waitForMCPHandlerSignal(t, stream.ended, "the event stream to end")
	waitForMCPHandlerSignal(t, interrupted, "the detached SSE tool call to be interrupted")
	closed := make(chan struct{})
	go func() {
		handler.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while the interrupted SSE tool call was still running")
	case <-time.After(50 * time.Millisecond):
	}
	finishProbe()
	waitForMCPHandlerSignal(t, closed, "Close to return after the SSE tool call")
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count after Close = %d, want 0", got)
	}
}

// forwardTCP forwards a new loopback port to target, the way the SSH tunnel
// in docs/MCP.md does (ssh -L 127.0.0.1:18080:127.0.0.1:8080), and returns
// the new host:port. A client behind it connects to a port the server does not
// listen on.
func forwardTCP(t *testing.T, target string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var open []net.Conn
	go func() {
		for {
			local, err := listener.Accept()
			if err != nil {
				return
			}
			remote, err := net.Dial("tcp", target)
			if err != nil {
				_ = local.Close()
				continue
			}
			mu.Lock()
			open = append(open, local, remote)
			mu.Unlock()
			go func() { _, _ = io.Copy(remote, local); _ = remote.Close() }()
			go func() { _, _ = io.Copy(local, remote); _ = local.Close() }()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range open {
			_ = conn.Close()
		}
	})
	return listener.Addr().String()
}

// The endpoint event names the message endpoint by its path, which a client
// resolves against the URL it connected to and so keeps that URL's host and
// port. An absolute URL built from the server's own port sends a client behind
// a tunnel on another local port to the wrong port; mcp-go's SSE client, like
// the TypeScript and Python SDKs, refuses such an endpoint as another origin.
func TestSSEEndpointEventIsRelative(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	stream := openSSEStream(t, t.Context(), server.url+"/mcp/sse")
	event := stream.next(t)
	endpoint, err := url.Parse(event.data)
	if event.name != "endpoint" || err != nil || endpoint.Scheme != "" || endpoint.Host != "" ||
		endpoint.Path != "/mcp/message" || endpoint.Query().Get("sessionId") == "" {
		t.Errorf("endpoint event = %+v, want the path /mcp/message?sessionId=<id>", event)
	}

	tunnel := forwardTCP(t, strings.TrimPrefix(server.url, "http://"))
	client, err := mcpclient.NewSSEMCPClient("http://" + tunnel + "/mcp/sse")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := client.Start(ctx); err != nil {
		t.Fatalf("mcp-go SSE client through a tunnel on port %s: Start: %v", tunnel, err)
	}
	defer client.Close()
	initialize := mcpgo.InitializeRequest{}
	initialize.Params.ProtocolVersion = mcpgo.LATEST_PROTOCOL_VERSION
	initialize.Params.ClientInfo = mcpgo.Implementation{Name: "sse-tunnel-test", Version: "1"}
	if _, err := client.Initialize(ctx, initialize); err != nil {
		t.Fatalf("Initialize through the tunnel: %v", err)
	}
	call := mcpgo.CallToolRequest{}
	call.Params.Name = "get_case_info"
	if result, err := client.CallTool(ctx, call); err != nil || result.IsError {
		t.Fatalf("CallTool get_case_info through the tunnel = %+v, %v", result, err)
	}
}

// A third-party SSE client, mcp-go's own, connects through the advertised
// endpoint and can list and call tools.
func TestSSETransportServesTheMCPGoClient(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	client, err := mcpclient.NewSSEMCPClient(server.url + "/mcp/sse")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Close()

	initialize := mcpgo.InitializeRequest{}
	initialize.Params.ProtocolVersion = mcpgo.LATEST_PROTOCOL_VERSION
	initialize.Params.ClientInfo = mcpgo.Implementation{Name: "sse-transport-test", Version: "1"}
	if info, err := client.Initialize(ctx, initialize); err != nil || info.ServerInfo.Name != ServerName {
		t.Fatalf("Initialize = %+v, %v", info, err)
	}
	tools, err := client.ListTools(ctx, mcpgo.ListToolsRequest{})
	if err != nil || len(tools.Tools) != RegisteredToolCount {
		t.Fatalf("ListTools = %d tools, %v; want %d", len(tools.Tools), err, RegisteredToolCount)
	}
	call := mcpgo.CallToolRequest{}
	call.Params.Name = "get_case_info"
	result, err := client.CallTool(ctx, call)
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("CallTool get_case_info = %+v, %v", result, err)
	}
	text, ok := result.Content[0].(mcpgo.TextContent)
	if !ok || decodeJSONObject(t, text.Text)["case_name"] != "contract" {
		t.Fatalf("get_case_info content = %#v", result.Content[0])
	}
}
