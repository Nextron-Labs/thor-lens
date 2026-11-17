package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// lockedBuffer is a log destination that the goroutines of a test server and
// the test may use at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// lines returns the JSON log lines written so far.
func (b *lockedBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var lines []map[string]any
	for _, text := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		if text == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatalf("log line %q: %v", text, err)
		}
		lines = append(lines, line)
	}
	return lines
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureMCPLog sends the process log to a buffer as JSON lines until the test
// ends.
func captureMCPLog(t *testing.T) *lockedBuffer {
	t.Helper()
	logs := &lockedBuffer{}
	previous := log.Logger
	log.Logger = zerolog.New(logs)
	t.Cleanup(func() { log.Logger = previous })
	return logs
}

// linesOfTool returns the log lines about calls of tool.
func linesOfTool(lines []map[string]any, tool string) []map[string]any {
	var found []map[string]any
	for _, line := range lines {
		if line["tool"] == tool {
			found = append(found, line)
		}
	}
	return found
}

// Every call of a tool that writes leaves one line in the log: which tool,
// which MCP session and client, which agent run, how many events it named and
// how many annotations it changed, and the outcome. It names no tag, comment
// or other text of the annotation. A tool that only reads leaves none.
func TestMutationToolCallsAreLogged(t *testing.T) {
	handler := newContractHandler(t)
	handler.SetAgentRuns(acceptAnyAgentRun{})
	server := httptest.NewServer(handler.ServeHTTP())
	t.Cleanup(server.Close)
	endpoint := server.URL + "/mcp"
	session := initializeSession(t, endpoint)
	eventID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	logs := captureMCPLog(t)

	call := func(tool string, arguments map[string]any) {
		t.Helper()
		encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": arguments}})
		if err != nil {
			t.Fatal(err)
		}
		if status, _, body := sessionExchange(t, http.MethodPost, endpoint, session, string(encoded)); status != http.StatusOK {
			t.Fatalf("%s = %d %s", tool, status, body)
		}
	}
	tag := map[string]any{"event_id": eventID, "tag": "secret-tag-text", "run_id": "run-1", "scenario_id": "s1"}
	call("add_tag", tag)
	call("add_tag", tag)
	call("bulk_add_tag", map[string]any{"event_ids": []any{eventID, "00000000000000ff"}, "tag": "other-secret-tag"})
	call("get_case_info", map[string]any{})

	lines := logs.lines(t)
	want := []map[string]any{
		{"level": "info", "tool": "add_tag", "session": session, "client": "session-test", "run_id": "run-1",
			"events": 1.0, "changed": 1.0, "result": "applied"},
		{"level": "info", "tool": "add_tag", "session": session, "client": "session-test", "run_id": "run-1",
			"events": 1.0, "changed": 0.0, "result": "unchanged"},
		{"level": "info", "tool": "bulk_add_tag", "session": session, "client": "session-test",
			"events": 2.0, "changed": 1.0, "result": "applied"},
	}
	got := append(linesOfTool(lines, "add_tag"), linesOfTool(lines, "bulk_add_tag")...)
	if len(got) != len(want) {
		t.Fatalf("log has %d lines of add_tag and bulk_add_tag, want %d:\n%s", len(got), len(want), logs)
	}
	for i := range want {
		for field, value := range want[i] {
			if got[i][field] != value {
				t.Errorf("log line %d field %s = %v, want %v:\n%v", i, field, got[i][field], value, got[i])
			}
		}
		if _, present := got[i]["run_id"]; present && want[i]["run_id"] == nil {
			t.Errorf("log line %d names run %v, but the call gave none", i, got[i]["run_id"])
		}
	}
	if lines := linesOfTool(lines, "get_case_info"); len(lines) != 0 {
		t.Errorf("get_case_info, which only reads, was logged: %v", lines)
	}
	if strings.Contains(logs.String(), "secret-tag") {
		t.Errorf("the log names the tag text:\n%s", logs)
	}
}

// A panic in a tool is logged with its value and stack. The client gets a
// JSON-RPC error that names the tool and nothing more.
func TestToolPanicIsLogged(t *testing.T) {
	handler := newContractHandler(t)
	handler.addTool(mcpgo.NewTool("panic_probe"), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		runtimePanic()
		return nil, nil
	})
	logs := captureMCPLog(t)

	result := dispatchTool(t, handler, "panic_probe", nil)
	if !strings.Contains(result.RPCError, "panic recovered in panic_probe tool handler") {
		t.Fatalf("panic response = %#v, want a JSON-RPC error naming the recovered panic", result)
	}
	var panics []map[string]any
	for _, line := range logs.lines(t) {
		if line["level"] == "error" && line["tool"] == "panic_probe" {
			panics = append(panics, line)
		}
	}
	if len(panics) != 1 {
		t.Fatalf("log has %d error lines for panic_probe, want 1:\n%s", len(panics), logs)
	}
	panicValue := fmt.Sprint(panics[0]["panic"])
	stack := fmt.Sprint(panics[0]["stack"])
	if !strings.Contains(panicValue, "index out of range") || !strings.Contains(stack, "runtimePanic") {
		t.Errorf("panic log = %v, want the panic value and its stack", panics[0])
	}
}

// Each write tool reports what it changed in its own reply; the mutation log
// counts it the same way for all of them.
func TestMutationLogCountsWhatEachWriteToolChanged(t *testing.T) {
	handler := newContractHandler(t)
	handler.SetAgentRuns(acceptAnyAgentRun{})
	eventID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	logs := captureMCPLog(t)
	var selectionID, filterID any
	for _, step := range []struct {
		tool      string
		arguments func() map[string]any
		events    float64
		changed   float64
		result    string
		runID     string
	}{
		{"add_tag", func() map[string]any { return map[string]any{"event_id": eventID, "tag": "probe"} }, 1, 1, "applied", ""},
		{"remove_tag", func() map[string]any { return map[string]any{"event_id": eventID, "tag": "probe"} }, 1, 1, "applied", ""},
		{"remove_tag", func() map[string]any { return map[string]any{"event_id": eventID, "tag": "probe"} }, 1, 0, "unchanged", ""},
		{"add_tag", func() map[string]any { return map[string]any{"event_id": "00000000000000ff", "tag": "probe"} }, 1, 0, "error", ""},
		{"set_bookmark", func() map[string]any { return map[string]any{"event_id": eventID, "label": "first"} }, 1, 1, "applied", ""},
		{"set_bookmark", func() map[string]any { return map[string]any{"event_id": eventID, "label": "second"} }, 1, 1, "applied", ""},
		{"set_bookmark", func() map[string]any { return map[string]any{"event_id": eventID, "label": "second"} }, 1, 0, "unchanged", ""},
		{"remove_bookmark", func() map[string]any { return map[string]any{"event_id": eventID} }, 1, 1, "applied", ""},
		{"add_comment", func() map[string]any { return map[string]any{"event_id": eventID, "comment": "probe"} }, 1, 1, "applied", ""},
		{"create_selection", func() map[string]any { return map[string]any{"name": "probe"} }, 0, 1, "applied", ""},
		{"add_to_selection", func() map[string]any { return map[string]any{"selection_id": selectionID, "event_id": eventID} }, 1, 1, "applied", ""},
		{"bulk_add_to_selection", func() map[string]any {
			return map[string]any{"selection_id": selectionID, "event_ids": []any{eventID}}
		}, 1, 0, "unchanged", ""},
		{"remove_from_selection", func() map[string]any { return map[string]any{"selection_id": selectionID, "event_id": eventID} }, 1, 1, "applied", ""},
		{"add_exclusion_filter", func() map[string]any { return map[string]any{"pattern": "no-event-has-this"} }, 0, 1, "applied", ""},
		{"remove_exclusion_filter", func() map[string]any { return map[string]any{"id": filterID} }, 0, 1, "applied", ""},
		{"begin_agent_run", func() map[string]any { return map[string]any{"scenario_id": "s1"} }, 0, 1, "applied", "run-test"},
		{"end_agent_run", func() map[string]any { return map[string]any{"run_id": "run-test"} }, 0, 1, "applied", "run-test"},
	} {
		before := len(logs.lines(t))
		result := dispatchTool(t, handler, step.tool, step.arguments())
		if result.IsError != (step.result == "error") {
			t.Fatalf("%s = %s", step.tool, result.Text)
		}
		switch step.tool {
		case "create_selection":
			selectionID = decodeJSONObject(t, result.Text)["selection_id"]
		case "add_exclusion_filter":
			filterID = decodeJSONObject(t, result.Text)["id"]
		}
		lines := logs.lines(t)[before:]
		if len(lines) != 1 {
			t.Fatalf("%s logged %d lines, want 1:\n%s", step.tool, len(lines), logs)
		}
		want := map[string]any{"tool": step.tool, "events": step.events, "changed": step.changed, "result": step.result}
		if step.runID != "" {
			want["run_id"] = step.runID
		}
		for field, value := range want {
			if lines[0][field] != value {
				t.Errorf("%s log field %s = %v, want %v: %v", step.tool, field, lines[0][field], value, lines[0])
			}
		}
		if step.tool == "add_exclusion_filter" && lines[0]["hidden_events"] != 0.0 {
			t.Errorf("add_exclusion_filter log = %v, want hidden_events 0", lines[0])
		}
	}
}
