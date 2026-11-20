package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// These tests read the catalogues over the Streamable HTTP endpoint, with the
// catalogue parameter in the URL a client configures.

// maxReadCatalogueBytes and maxTriageCatalogueBytes bound the tools/list
// response of the two shorter catalogues, as maxToolsListBytes bounds the
// full one. The responses are 51,695 and 33,645 bytes.
const (
	maxReadCatalogueBytes   = 52_000
	maxTriageCatalogueBytes = 34_000
)

// listCatalogue opens a session at endpoint and returns the tools of its
// tools/list response and the size of that response.
func listCatalogue(t *testing.T, endpoint string) ([]listedTool, int) {
	t.Helper()
	session := initializeSession(t, endpoint)
	status, _, body := sessionExchange(t, http.MethodPost, endpoint, session, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var response struct {
		Result struct {
			Tools []listedTool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &response); status != http.StatusOK || err != nil {
		t.Fatalf("tools/list at %s = %d %.300q (%v)", endpoint, status, body, err)
	}
	return response.Result.Tools, len(body)
}

func listedNames(tools []listedTool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

// A URL without the parameter, or with full, publishes every tool with its
// output schema, so a client that does not ask sees what it saw before.
func TestFullCatalogueIsTheDefault(t *testing.T) {
	server := httptest.NewServer(newContractHandler(t).ServeHTTP())
	t.Cleanup(server.Close)
	for _, query := range []string{"", "?catalogue=full", "?catalogue=FULL", "?catalogue="} {
		tools, _ := listCatalogue(t, server.URL+"/mcp"+query)
		schemas := 0
		for _, tool := range tools {
			if tool.OutputSchema != nil {
				schemas++
			}
		}
		if len(tools) != RegisteredToolCount || schemas != 6 {
			t.Errorf("/mcp%s lists %d tools, %d of them with an output schema; want %d and 6", query, len(tools), schemas, RegisteredToolCount)
		}
	}
}

// The read catalogue lists exactly the tools that change nothing, and the
// triage catalogue the read tools of triageCatalogue. Neither publishes an
// output schema, and each stays within its size.
func TestShorterCataloguesListTheirTools(t *testing.T) {
	server := httptest.NewServer(newContractHandler(t).ServeHTTP())
	t.Cleanup(server.Close)

	var readTools, triageTools []string
	for name, class := range toolClasses {
		if class == "read" {
			readTools = append(readTools, name)
		}
	}
	for name := range triageCatalogue {
		triageTools = append(triageTools, name)
		if toolClasses[name] != "read" {
			t.Errorf("the triage catalogue lists %s, which is not a read tool", name)
		}
	}
	sort.Strings(readTools)
	sort.Strings(triageTools)

	for _, catalogue := range []struct {
		query    string
		want     []string
		maxBytes int
	}{
		{"?catalogue=read", readTools, maxReadCatalogueBytes},
		{"?catalogue=triage", triageTools, maxTriageCatalogueBytes},
		{"?catalogue=Triage", triageTools, maxTriageCatalogueBytes},
	} {
		tools, size := listCatalogue(t, server.URL+"/mcp"+catalogue.query)
		if got := listedNames(tools); !reflect.DeepEqual(got, catalogue.want) {
			t.Errorf("/mcp%s lists\n got: %v\nwant: %v", catalogue.query, got, catalogue.want)
		}
		for _, tool := range tools {
			if tool.OutputSchema != nil {
				t.Errorf("/mcp%s publishes an output schema for %s", catalogue.query, tool.Name)
			}
			if tool.Description == "" || tool.InputSchema["type"] != "object" || tool.Annotations.ReadOnlyHint == nil {
				t.Errorf("/mcp%s publishes %s without its description, input schema or annotations", catalogue.query, tool.Name)
			}
		}
		t.Logf("/mcp%s: %d tools, %d bytes", catalogue.query, len(tools), size)
		if size > catalogue.maxBytes {
			t.Errorf("/mcp%s is %d bytes, more than %d", catalogue.query, size, catalogue.maxBytes)
		}
	}
}

// A model that reads only the triage catalogue must not be sent to a tool it
// was not shown: no description of a triage tool or of one of its arguments
// names a tool outside the catalogue.
func TestTriageCatalogueNamesNoToolOutsideIt(t *testing.T) {
	server := httptest.NewServer(newContractHandler(t).ServeHTTP())
	t.Cleanup(server.Close)
	tools, _ := listCatalogue(t, server.URL+"/mcp?catalogue=triage")

	var descriptions func(path string, value any, found map[string]string)
	descriptions = func(path string, value any, found map[string]string) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if text, ok := child.(string); ok && key == "description" {
					found[path] = text
					continue
				}
				descriptions(path+"."+key, child, found)
			}
		case []any:
			for _, child := range typed {
				descriptions(path, child, found)
			}
		}
	}
	word := regexp.MustCompile(`[a-z][a-z0-9_]+`)
	for _, tool := range tools {
		found := map[string]string{tool.Name: tool.Description}
		descriptions(tool.Name, tool.InputSchema, found)
		for path, text := range found {
			for _, name := range word.FindAllString(text, -1) {
				if _, registered := toolClasses[name]; registered && !triageCatalogue[name] {
					t.Errorf("%s names %s, which the triage catalogue does not list: %q", path, name, text)
				}
			}
		}
	}
}

// A value that names no catalogue is refused before a session starts, so a
// misspelled URL does not quietly get the full catalogue.
func TestUnknownCatalogueIsRefused(t *testing.T) {
	handler := newContractHandler(t)
	server := httptest.NewServer(handler.ServeHTTP())
	t.Cleanup(server.Close)
	for _, query := range []string{"?catalogue=compact", "?catalogue=read,triage", "?catalogue=read&catalogue=triage"} {
		status, header, body := sessionExchange(t, http.MethodPost, server.URL+"/mcp"+query, "", sessionTestInitialize)
		requireTransportRefusal(t, "initialize at /mcp"+query, status, body, http.StatusBadRequest, "must be one of full, read, triage")
		if session := header.Get(sessionHeader); session != "" {
			t.Errorf("/mcp%s was refused but started session %q", query, session)
		}
	}
	if status, _, body := sessionExchange(t, http.MethodPost, server.URL+"/mcp?catalogue=read&catalogue=READ", "", sessionTestInitialize); status != http.StatusOK {
		t.Errorf("the same catalogue named twice = %d %.200q, want 200", status, body)
	}
}

// A catalogue is a listing, not access control: a tool it leaves out still
// answers a call, as the built-in agents rely on, and a population tool still
// returns its payload as text and as structuredContent.
func TestCatalogueDoesNotChangeToolCalls(t *testing.T) {
	handler := newContractHandler(t)
	server := httptest.NewServer(handler.ServeHTTP())
	t.Cleanup(server.Close)
	endpoint := server.URL + "/mcp?catalogue=triage"
	session := initializeSession(t, endpoint)

	call := func(tool string) (text string, structured map[string]any) {
		t.Helper()
		request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": map[string]any{}}})
		if err != nil {
			t.Fatal(err)
		}
		status, _, body := sessionExchange(t, http.MethodPost, endpoint, session, string(request))
		var response struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				StructuredContent map[string]any `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(body), &response); status != http.StatusOK || err != nil || response.Result.IsError || len(response.Result.Content) != 1 {
			t.Fatalf("%s at %s = %d %.300q (%v), want a result", tool, endpoint, status, body, err)
		}
		return response.Result.Content[0].Text, response.Result.StructuredContent
	}

	if triageCatalogue["list_tags"] {
		t.Fatal("list_tags is in the triage catalogue; this test needs a tool outside it")
	}
	if text, _ := call("list_tags"); !strings.Contains(text, `"tags"`) {
		t.Errorf("list_tags, which the triage catalogue does not list, answered %.200q", text)
	}
	text, structured := call("list_scans")
	if structured == nil || !reflect.DeepEqual(decodeJSONObject(t, text), structured) {
		t.Errorf("list_scans in the triage catalogue returned text %.200q and structuredContent %v, want the same payload twice", text, structured)
	}
}

// The legacy SSE transport takes the parameter on the URL of the event
// stream; the endpoint it sends the client carries it to every message.
func TestSSETransportTakesTheCatalogueFromTheStreamURL(t *testing.T) {
	handler := newContractHandler(t)
	server := newSSETestServer(t, handler)
	stream := openSSEStream(t, t.Context(), server.url+"/mcp/sse?catalogue=triage")
	endpoint := stream.messageEndpoint(t)
	if endpoint.Query().Get("sessionId") == "" || endpoint.Query().Get("catalogue") != "triage" {
		t.Fatalf("message endpoint = %s, want the session ID and catalogue=triage", endpoint)
	}
	sseRequest(t, stream, endpoint, 1, "initialize", map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "catalogue-test", "version": "1"},
	})
	response := sseRequest(t, stream, endpoint, 2, "tools/list", map[string]any{})
	result, _ := response["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) != len(triageCatalogue) {
		t.Errorf("tools/list over SSE with catalogue=triage lists %d tools, want %d", len(tools), len(triageCatalogue))
	}
	for _, tool := range tools {
		entry, _ := tool.(map[string]any)
		if name, _ := entry["name"].(string); !triageCatalogue[name] || entry["outputSchema"] != nil {
			t.Errorf("tools/list over SSE with catalogue=triage publishes %v", entry["name"])
		}
	}

	refused, err := http.Get(server.url + "/mcp/sse?catalogue=compact")
	if err != nil {
		t.Fatal(err)
	}
	defer refused.Body.Close()
	if refused.StatusCode != http.StatusBadRequest {
		t.Errorf("GET /mcp/sse?catalogue=compact = %d, want 400", refused.StatusCode)
	}
}
