package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// paddedPing returns a JSON-RPC ping with id that is exactly size bytes long,
// padded in its _meta.
func paddedPing(t *testing.T, id, size int) string {
	t.Helper()
	empty, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "ping", "params": map[string]any{"_meta": map[string]any{"pad": ""}}})
	if err != nil {
		t.Fatal(err)
	}
	if size < len(empty) {
		t.Fatalf("a ping takes at least %d bytes", len(empty))
	}
	return strings.Replace(string(empty), `"pad":""`, `"pad":"`+strings.Repeat("p", size-len(empty))+`"`, 1)
}

// postBody POSTs body as application/json, in session unless it is empty.
// With chunked set, the request has no Content-Length, so only reading the
// body shows its size.
func postBody(t *testing.T, target, session, body string, chunked bool) (int, string) {
	t.Helper()
	var reader io.Reader = strings.NewReader(body)
	if chunked {
		reader = io.MultiReader(reader)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		request.Header.Set(sessionHeader, session)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(payload)
}

// An MCP request body may take at most 1 MiB on both HTTP transports. A
// larger POST answers 413 before mcp-go reads it to its end, also when it
// declares no length; one of exactly 1 MiB is served.
func TestMCPRequestBodiesAreCappedAtOneMiB(t *testing.T) {
	const limit = 1 << 20
	handler := newContractHandler(t)
	streamable := httptest.NewServer(handler.ServeHTTP())
	t.Cleanup(streamable.Close)
	sse := newSSETestServer(t, handler)
	stream := openSSEStream(t, t.Context(), sse.url+"/mcp/sse")
	message := stream.messageEndpoint(t).String()
	session := initializeSession(t, streamable.URL+"/mcp")

	for _, transport := range []struct {
		name, target, session string
		served                int
		answer                func(t *testing.T, id int, body string)
	}{
		{"POST /mcp", streamable.URL + "/mcp", session, http.StatusOK, func(t *testing.T, id int, body string) {
			if !strings.Contains(body, `"result":{}`) {
				t.Errorf("POST /mcp ping %d answered %.200q, want an empty result", id, body)
			}
		}},
		{"POST /mcp/message", message, "", http.StatusAccepted, func(t *testing.T, id int, _ string) {
			if event := stream.next(t); !strings.Contains(event.data, `"result":{}`) {
				t.Errorf("POST /mcp/message ping %d answered %+v on the stream, want an empty result", id, event)
			}
		}},
	} {
		for _, chunked := range []bool{false, true} {
			call := transport.name
			if chunked {
				call += " without Content-Length"
			}
			if status, body := postBody(t, transport.target, transport.session, paddedPing(t, 1, limit), chunked); status != transport.served {
				t.Errorf("%s of exactly 1 MiB = %d %.200q, want %d", call, status, body, transport.served)
			} else {
				transport.answer(t, 1, body)
			}
			for _, size := range []int{limit + 1, 4 * limit} {
				status, body := postBody(t, transport.target, transport.session, paddedPing(t, 2, size), chunked)
				var refusal struct {
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if status != http.StatusRequestEntityTooLarge || json.Unmarshal([]byte(body), &refusal) != nil ||
					!strings.Contains(refusal.Error.Message, "1048576 bytes") {
					t.Errorf("%s of %d bytes = %d %.200q, want 413 with a JSON-RPC error naming the 1048576-byte limit", call, size, status, body)
				}
			}
		}
	}
	// The refused messages never reached the server: the next event on the
	// stream answers the next accepted request.
	if status, body := postBody(t, message, "", `{"jsonrpc":"2.0","id":3,"method":"ping"}`, false); status != http.StatusAccepted {
		t.Fatalf("POST /mcp/message = %d %q, want 202", status, body)
	}
	if event := stream.next(t); !strings.Contains(event.data, `"id":3`) {
		t.Fatalf("event after the refused POSTs = %+v, want the answer to request 3", event)
	}
}
