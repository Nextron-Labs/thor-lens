package mcp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

type processTreeToolResponse struct {
	EventID          string                    `json:"event_id"`
	PivotNodeID      int                       `json:"pivot_node_id"`
	Scope            string                    `json:"scope"`
	Processes        []storage.ProcessTreeNode `json:"processes"`
	Count            int                       `json:"count"`
	Total            int                       `json:"total"`
	HasMore          bool                      `json:"has_more"`
	ScanProcessCount int                       `json:"scan_process_count"`
	ScanTruncated    bool                      `json:"scan_truncated"`
}

// processAuditLine is the audit-trail record of a process. chain is its tree
// field; the object ID is "process-<pid>".
func processAuditLine(t *testing.T, pid, parentPID int64, image, command, created string, chain []string, parentExe string) string {
	t.Helper()
	record := map[string]any{
		"id": fmt.Sprintf("process-%d", pid),
		"object": map[string]any{
			"type":        "process",
			"pid":         pid,
			"name":        image[strings.LastIndex(image, `\`)+1:],
			"command":     command,
			"owner":       `HOST\user`,
			"image":       map[string]any{"type": "file", "path": image},
			"parent_info": map[string]any{"pid": parentPID, "exe": parentExe, "command": ""},
			"tree":        chain,
			"created":     created,
		},
		"timestamps": map[string]any{"CREATED": created},
		"reasons":    nil,
		"references": nil,
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const (
	treeExplorer = `C:\Windows\explorer.exe`
	treeHttpd    = `C:\xampp\apache\bin\httpd.exe`
	treeCmd      = `C:\Windows\System32\cmd.exe`
	treeTest     = `C:\xampp\htdocs\test.exe`
	treeConhost  = `C:\Windows\System32\conhost.exe`
	treeWininit  = `C:\Windows\System32\wininit.exe`
)

// newProcessTreeHandler imports a scan in which explorer.exe started
// httpd.exe, an httpd.exe that THOR did not log started cmd.exe, and cmd.exe
// started conhost.exe and test.exe. wininit.exe is unrelated.
func newProcessTreeHandler(t *testing.T, extraLines ...string) *Handler {
	t.Helper()
	lines := append([]string{
		processAuditLine(t, 10, 0, treeExplorer, treeExplorer, "2026-08-03T18:00:00Z", []string{treeExplorer}, ""),
		processAuditLine(t, 20, 10, treeHttpd, treeHttpd, "2026-08-03T18:01:00Z", []string{treeExplorer, treeHttpd}, treeExplorer),
		processAuditLine(t, 30, 7284, treeCmd, `cmd.exe /s /c "test.exe"`, "2026-08-03T18:03:00Z", []string{treeExplorer, treeHttpd, treeHttpd, treeCmd}, treeHttpd),
		processAuditLine(t, 40, 30, treeConhost, treeConhost, "2026-08-03T18:03:01Z", []string{treeExplorer, treeHttpd, treeHttpd, treeCmd, treeConhost}, treeCmd),
		processAuditLine(t, 50, 30, treeTest, "test.exe", "2026-08-03T18:04:00Z", []string{treeExplorer, treeHttpd, treeHttpd, treeCmd, treeTest}, treeCmd),
		processAuditLine(t, 60, 0, treeWininit, treeWininit, "2026-08-03T17:00:00Z", []string{treeWininit}, ""),
		`{"id":"file-event","object":{"type":"file","path":"C:\\case\\file.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}`,
	}, extraLines...)
	return newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
}

func processTreeOutline(processes []storage.ProcessTreeNode) []string {
	lines := make([]string, 0, len(processes))
	for _, process := range processes {
		pid := "-"
		if process.PID != nil {
			pid = fmt.Sprint(*process.PID)
		}
		lines = append(lines, fmt.Sprintf("%d:%s %s %s %s", process.Depth, pid, process.Name, process.Relation, process.Source))
	}
	return lines
}

func TestGetProcessTreeReturnsTheLineageOfAProcess(t *testing.T) {
	handler := newProcessTreeHandler(t)
	pivotID := eventIDForObject(t, handler, "process-50")

	var response processTreeToolResponse
	result, err := callTool(handler, "get_process_tree", map[string]any{"event_id": pivotID})
	decodeToolResult(t, mustCall(t, result, err), &response)

	want := []string{
		"0:10 explorer.exe ancestor object",
		"1:20 httpd.exe ancestor object",
		"2:7284 httpd.exe ancestor parent_info",
		"3:30 cmd.exe ancestor object",
		"4:40 conhost.exe sibling object",
		"4:50 test.exe pivot object",
	}
	if got := processTreeOutline(response.Processes); !reflect.DeepEqual(got, want) {
		t.Fatalf("processes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if response.EventID != pivotID || response.Scope != "lineage" || response.Count != 6 || response.Total != 6 || response.HasMore {
		t.Fatalf("result metadata = %+v", response)
	}
	if response.ScanProcessCount != 6 || response.ScanTruncated {
		t.Fatalf("scan_process_count = %d, scan_truncated = %t; want the 6 logged processes", response.ScanProcessCount, response.ScanTruncated)
	}
	// The ids are those of the whole tree, so a selection does not number its
	// processes from one.
	pivot := response.Processes[5]
	if pivot.ID != response.PivotNodeID || response.Processes[4].ParentID != response.Processes[3].ID {
		t.Fatalf("pivot_node_id = %d, processes = %+v", response.PivotNodeID, response.Processes)
	}
	if pivot.EventID != pivotID || pivot.Command != "test.exe" || pivot.ParentPID != 30 {
		t.Fatalf("pivot = %+v", pivot)
	}
	// The unlogged parent has no event; the only logged process with its
	// ancestors is taken to be its parent.
	unlogged := response.Processes[2]
	if unlogged.EventID != "" || !unlogged.ParentInferred || unlogged.Image != treeHttpd {
		t.Fatalf("unlogged parent = %+v", unlogged)
	}
	if cmd := response.Processes[3]; cmd.EventID != eventIDForObject(t, handler, "process-30") || cmd.ChildCount != 2 {
		t.Fatalf("parent of the pivot = %+v", cmd)
	}
}

func TestGetProcessTreeScopeAllListsTheScanAndLimitKeepsTheLineage(t *testing.T) {
	handler := newProcessTreeHandler(t)
	pivotID := eventIDForObject(t, handler, "process-30")

	var all processTreeToolResponse
	result, err := callTool(handler, "get_process_tree", map[string]any{"event_id": pivotID, "scope": "all"})
	decodeToolResult(t, mustCall(t, result, err), &all)
	want := []string{
		"0:60 wininit.exe other object",
		"0:10 explorer.exe ancestor object",
		"1:20 httpd.exe ancestor object",
		"2:7284 httpd.exe ancestor parent_info",
		"3:30 cmd.exe pivot object",
		"4:40 conhost.exe child object",
		"4:50 test.exe child object",
	}
	if got := processTreeOutline(all.Processes); !reflect.DeepEqual(got, want) {
		t.Fatalf("processes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if all.Total != 7 || all.HasMore || all.Scope != "all" {
		t.Fatalf("result metadata = %+v", all)
	}

	var limited processTreeToolResponse
	result, err = callTool(handler, "get_process_tree", map[string]any{"event_id": pivotID, "scope": "all", "limit": 5})
	decodeToolResult(t, mustCall(t, result, err), &limited)
	if got := processTreeOutline(limited.Processes); !reflect.DeepEqual(got, want[1:6]) {
		t.Fatalf("limited processes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want[1:6], "\n"))
	}
	if limited.Count != 5 || limited.Total != 7 || !limited.HasMore {
		t.Fatalf("limited metadata = %+v", limited)
	}
}

func TestGetProcessTreeRefusesAnEventThatIsNoProcessAndAnUnknownScope(t *testing.T) {
	handler := newProcessTreeHandler(t)

	var response map[string]any
	result, err := callTool(handler, "get_process_tree", map[string]any{"event_id": eventIDForObject(t, handler, "file-event")})
	decodeToolError(t, mustCall(t, result, err), &response)
	if response["error"] != "Event is not a process event" {
		t.Fatalf("error response = %#v", response)
	}

	result, err = callTool(handler, "get_process_tree", map[string]any{"event_id": "0000000000000000"})
	decodeToolError(t, mustCall(t, result, err), &response)
	if response["error"] != "Event not found" {
		t.Fatalf("error response = %#v", response)
	}

	// The argument gate refuses a scope outside the enumeration.
	refused := dispatchTool(t, handler, "get_process_tree", map[string]any{
		"event_id": eventIDForObject(t, handler, "process-30"), "scope": "everything",
	})
	if refused.RPCError == "" && !refused.IsError {
		t.Fatalf("scope everything was accepted: %.300s", refused.Text)
	}
}

// A long command line is cut, and a tree over max_bytes is the tool's own
// reply to a lower limit: the lineage stays and the children go first.
func TestGetProcessTreeCutsCommandsAndAnswersWithinMaxBytes(t *testing.T) {
	chain := []string{treeExplorer, treeHttpd, treeHttpd, treeCmd}
	children := make([]string, 0, 40)
	for index := range 40 {
		image := fmt.Sprintf(`C:\Tools\child-%02d.exe`, index)
		command := image + " " + strings.Repeat("x", 300+index)
		if index == 0 {
			command = image + " " + strings.Repeat("y", 4000)
		}
		children = append(children, processAuditLine(t, int64(1000+index), 30, image, command,
			fmt.Sprintf("2026-08-03T18:10:%02dZ", index), append(append([]string{}, chain...), image), treeCmd))
	}
	handler := newProcessTreeHandler(t, children...)
	arguments := map[string]any{"event_id": eventIDForObject(t, handler, "process-30"), "limit": 100}

	complete := dispatchTool(t, handler, "get_process_tree", arguments)
	if complete.IsError || len(complete.Text) <= 4096 {
		t.Fatalf("fixture: the complete reply is %d bytes (%.200q); the test needs one over 4096", len(complete.Text), complete.Text)
	}
	var whole processTreeToolResponse
	if err := json.Unmarshal([]byte(complete.Text), &whole); err != nil {
		t.Fatal(err)
	}
	for _, process := range whole.Processes {
		if len(process.Command) > maxProcessCommandBytes {
			t.Fatalf("command of PID %d is %d bytes, more than %d", *process.PID, len(process.Command), maxProcessCommandBytes)
		}
		if *process.PID == 1000 && !strings.Contains(process.Command, "bytes=4022]") {
			t.Fatalf("cut command does not name its complete length: %q", process.Command)
		}
	}

	result := dispatchTool(t, handler, "get_process_tree", withArguments(arguments, map[string]any{"max_bytes": 4096}))
	if result.IsError || len(result.Text) > 4096 {
		t.Fatalf("budgeted reply: error %t, %d bytes: %.300q", result.IsError, len(result.Text), result.Text)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Text), &fields); err != nil {
		t.Fatal(err)
	}
	var note responseBudgetNote
	if err := json.Unmarshal(fields["response_budget"], &note); err != nil || len(note.Cut) != 1 {
		t.Fatalf("response_budget = %s (%v)", fields["response_budget"], err)
	}
	cut := note.Cut[0]
	if cut.Field != "limit" || cut.Returned < 5 || cut.Returned >= cut.Available {
		t.Fatalf("cut = %+v", cut)
	}
	lower := dispatchTool(t, handler, "get_process_tree", withArguments(arguments, map[string]any{"limit": cut.Returned}))
	var want map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lower.Text), &want); err != nil {
		t.Fatal(err)
	}
	delete(fields, "response_budget")
	if !reflect.DeepEqual(fields, want) {
		t.Errorf("the budgeted reply is not the reply to limit %d:\n%.400s\n%.400s", cut.Returned, result.Text, lower.Text)
	}
	var budgeted processTreeToolResponse
	if err := json.Unmarshal([]byte(result.Text), &budgeted); err != nil {
		t.Fatal(err)
	}
	if got := processTreeOutline(budgeted.Processes[:5]); !reflect.DeepEqual(got, []string{
		"0:10 explorer.exe ancestor object",
		"1:20 httpd.exe ancestor object",
		"2:7284 httpd.exe ancestor parent_info",
		"3:30 cmd.exe pivot object",
		"4:40 conhost.exe child object",
	}) || !budgeted.HasMore {
		t.Fatalf("budgeted lineage = %v, has_more = %t", got, budgeted.HasMore)
	}
}
