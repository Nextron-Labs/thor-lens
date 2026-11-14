package mcp

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

type toolCall struct {
	tool string
	args map[string]any
}

// annotationOnlyToolNames are the tools that only read or delete rows of the
// SQLite annotation sidecar and are registered with addAnnotationTool.
// add_exclusion_filter is not one: it counts the events the pattern hides.
var annotationOnlyToolNames = []string{
	"create_selection", "get_event_comments", "get_event_tags",
	"get_selection_events", "list_bookmarks", "list_exclusion_filters", "list_selections",
	"list_tags", "remove_bookmark", "remove_exclusion_filter", "remove_from_selection", "remove_tag",
}

// annotationOnlyToolCalls returns one valid call for every annotation-only tool
// on a handler whose annotation store holds the rows those calls refer to.
func annotationOnlyToolCalls(t *testing.T, handler *Handler) []toolCall {
	t.Helper()
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	if err := handler.annotations.AddTag(fileID, "annotation-probe", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	selectionID, err := handler.annotations.CreateSelection("probe")
	if err != nil {
		t.Fatal(err)
	}
	filterID, _, err := handler.annotations.AddExclusionFilterWithOrigin("*.probe", "entity", agentExclusionOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return []toolCall{
		{"list_tags", nil},
		{"get_event_tags", map[string]any{"event_id": fileID}},
		{"remove_tag", map[string]any{"event_id": fileID, "tag": "annotation-probe"}},
		{"get_event_comments", map[string]any{"event_id": fileID}},
		{"list_bookmarks", nil},
		{"remove_bookmark", map[string]any{"event_id": fileID}},
		{"list_selections", nil},
		{"create_selection", map[string]any{"name": "second probe"}},
		{"get_selection_events", map[string]any{"selection_id": selectionID}},
		{"remove_from_selection", map[string]any{"selection_id": selectionID, "event_id": fileID}},
		{"list_exclusion_filters", nil},
		{"remove_exclusion_filter", map[string]any{"id": filterID}},
	}
}

// holdLeaseWithPendingPublication emulates a slow tool call that holds a query
// generation lease while a live publication waits for it. sync.RWMutex stops
// admitting new readers once a writer is waiting, so every later lease request
// queues behind the publication until release is called.
func holdLeaseWithPendingPublication(t *testing.T, handler *Handler) (release func()) {
	t.Helper()
	lease, err := handler.query.AcquireQueryGeneration(0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() { once.Do(lease.Release) }
	published := make(chan error, 1)
	go func() {
		_, err := handler.query.CommitQueryGeneration(nil)
		published <- err
	}()
	t.Cleanup(func() {
		release()
		<-published
	})

	// Wait until the publication is queued: a fresh lease request then blocks.
	deadline := time.Now().Add(2 * time.Second)
	for {
		probe := make(chan *storage.QueryGenerationLease, 1)
		go func() {
			lease, _ := handler.query.AcquireQueryGeneration(0)
			probe <- lease
		}()
		select {
		case lease := <-probe:
			lease.Release() // the publication is not queued yet
			if time.Now().After(deadline) {
				t.Fatal("the publication never became pending")
			}
			time.Sleep(time.Millisecond)
		case <-time.After(25 * time.Millisecond):
			go func() { (<-probe).Release() }() // granted once the publication is done
			return release
		}
	}
}

func requireSuccess(t *testing.T, call toolCall, result rpcResult) {
	t.Helper()
	if result.Panic != nil || result.Err != nil || result.IsError || result.RPCError != "" {
		t.Fatalf("%s %v failed: %#v", call.tool, call.args, result)
	}
}

func TestAnnotationOnlyToolsDoNotWaitForAPendingPublication(t *testing.T) {
	handler := newContractHandler(t)
	calls := annotationOnlyToolCalls(t, handler)
	holdLeaseWithPendingPublication(t, handler)

	for _, call := range calls {
		select {
		case result := <-dispatchToolAsync(handler, call.tool, call.args):
			requireSuccess(t, call, result)
		case <-time.After(2 * time.Second):
			t.Fatalf("%s is still waiting behind a pending publication", call.tool)
		}
	}
}

// Tools that validate event IDs against DuckDB or record a new event
// reference keep their query-generation lease. A scan removal inspects the
// saved references while it holds the exclusive lease, so these writers must
// not be able to add a reference between that check and the removal.
func TestEventReferenceWritersStillWaitForAPendingPublication(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	selectionID, err := handler.annotations.CreateSelection("probe")
	if err != nil {
		t.Fatal(err)
	}
	release := holdLeaseWithPendingPublication(t, handler)

	calls := []toolCall{
		{"get_hostname_counts", nil}, // a plain DuckDB reader
		{"add_tag", map[string]any{"event_id": fileID, "tag": "writer-probe"}},
		{"bulk_add_tag", map[string]any{"event_ids": []any{fileID}, "tag": "writer-probe-2"}},
		{"add_comment", map[string]any{"event_id": fileID, "comment": "writer probe"}},
		{"set_bookmark", map[string]any{"event_id": fileID}},
		{"add_to_selection", map[string]any{"selection_id": selectionID, "event_id": fileID}},
		{"bulk_add_to_selection", map[string]any{"selection_id": selectionID, "event_ids": []any{fileID}}},
	}
	pending := make([]<-chan rpcResult, len(calls))
	for index, call := range calls {
		pending[index] = dispatchToolAsync(handler, call.tool, call.args)
	}
	time.Sleep(150 * time.Millisecond)
	for index, call := range calls {
		select {
		case result := <-pending[index]:
			t.Errorf("%s ran while a publication was pending: %#v", call.tool, result)
		default:
		}
	}

	release()
	for index, call := range calls {
		select {
		case result := <-pending[index]:
			requireSuccess(t, call, result)
		case <-time.After(2 * time.Second):
			t.Errorf("%s never completed after the publication finished", call.tool)
		}
	}
}

func TestAnnotationOnlyToolsStillPinTheActiveCase(t *testing.T) {
	handler := newContractHandler(t)
	calls := annotationOnlyToolCalls(t, handler)
	holdLeaseWithPendingPublication(t, handler)

	// A call bound to another activation is rejected before it runs, and the
	// rejection does not wait for the publication either.
	rejected := make(chan rpcResult, 1)
	go func() {
		rejected <- sendRPC(context.Background(), handler, "tools/call", map[string]any{
			"name": "create_selection", "arguments": map[string]any{"name": "stale"},
			"_meta": map[string]any{"thor_lens_case_activation_id": "previous-activation"},
		})
	}()
	select {
	case result := <-rejected:
		if !result.IsError || !strings.Contains(result.Text, "active case changed; reconnect before retrying") {
			t.Fatalf("stale activation result = %#v", result)
		}
		assertJSONSubset(t, "stale _meta", result.Meta, map[string]any{"thor_lens_case_activation_id": handler.caseActivationID})
	case <-time.After(2 * time.Second):
		t.Fatal("the stale-activation rejection is waiting behind a pending publication")
	}
	if selections, err := handler.annotations.ListSelections(); err != nil || len(selections) != 1 {
		t.Fatalf("selections after a rejected call = %#v, err = %v; want only the fixture selection", selections, err)
	}

	// Once the case is being deactivated, no annotation tool may run.
	handler.BeginClose()
	for _, call := range calls {
		result := dispatchTool(t, handler, call.tool, call.args)
		if !result.IsError || !strings.Contains(result.Text, "active case is being deactivated") {
			t.Errorf("%s after BeginClose = %#v, want the deactivation rejection", call.tool, result)
		}
	}
	if got := handler.ActiveRequestCount(); got != 0 {
		t.Fatalf("active request count = %d, want 0", got)
	}
}

// The no-lease path is only sound while these handlers never touch DuckDB or
// the evidence snapshot, so keep them to the annotation store.
func TestAnnotationOnlyToolsTouchOnlyTheAnnotationStore(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}

	registered := map[string]string{} // tool name -> handler method
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			if method, ok := call.Fun.(*ast.SelectorExpr); !ok || method.Sel.Name != "addAnnotationTool" {
				return true
			}
			definition, ok := call.Args[0].(*ast.CallExpr)
			handler, handlerOK := call.Args[1].(*ast.SelectorExpr)
			if !ok || !handlerOK || len(definition.Args) == 0 {
				t.Errorf("%s: addAnnotationTool must be called with an inline mcp.NewTool(\"name\", ...) and a handler method", fset.Position(call.Pos()))
				return true
			}
			literal, ok := definition.Args[0].(*ast.BasicLit)
			if !ok {
				t.Errorf("%s: tool name must be a string literal", fset.Position(call.Pos()))
				return true
			}
			name, _ := strconv.Unquote(literal.Value)
			registered[name] = handler.Sel.Name
			return true
		})
	}
	names := make([]string, 0, len(registered))
	for name := range registered {
		names = append(names, name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, annotationOnlyToolNames) {
		t.Fatalf("tools registered with addAnnotationTool = %v, want %v", names, annotationOnlyToolNames)
	}

	handlers := map[string]bool{}
	for _, handler := range registered {
		handlers[handler] = true
	}
	for _, file := range files {
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv == nil || !handlers[function.Name.Name] {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if receiver, ok := selector.X.(*ast.Ident); ok && receiver.Name == "h" && selector.Sel.Name != "annotations" {
					t.Errorf("%s: %s uses h.%s; annotation-only handlers may use only h.annotations (use addTool for anything that reads DuckDB or the evidence snapshot)",
						fset.Position(selector.Pos()), function.Name.Name, selector.Sel.Name)
				}
				return true
			})
		}
	}
}
