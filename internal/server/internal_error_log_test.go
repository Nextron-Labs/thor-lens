package server

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// Every 500 that this package answers has its cause in the log, as the README
// says: writeInternalError logs it, and code that answers a 500 itself, with
// writeError(..., http.StatusInternalServerError, ...) or internalError(...),
// logs the error first, on the way to that answer. The cause is otherwise
// lost, since the answer says only what failed.
func TestEveryInternalErrorLogsItsCause(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var unlogged []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var path []ast.Node
		ast.Inspect(file, func(node ast.Node) bool {
			if node == nil {
				path = path[:len(path)-1]
				return true
			}
			path = append(path, node)
			if call, ok := node.(*ast.CallExpr); ok && answersInternalError(call) && !causeLoggedBefore(path) {
				unlogged = append(unlogged, fset.Position(call.Pos()).String())
			}
			return true
		})
	}
	if len(unlogged) > 0 {
		t.Errorf("these 500 answers do not log their cause; use writeInternalError, or log the error before:\n%s",
			strings.Join(unlogged, "\n"))
	}
}

// answersInternalError reports whether call answers a 500 itself.
func answersInternalError(call *ast.CallExpr) bool {
	name, ok := call.Fun.(*ast.Ident)
	if !ok {
		return false
	}
	switch name.Name {
	case "internalError":
		return true
	case "writeError":
		status, ok := call.Args[1].(*ast.SelectorExpr)
		return ok && status.Sel.Name == "StatusInternalServerError"
	}
	return false
}

// causeLoggedBefore reports whether a statement that runs before the last node
// of path, in one of the blocks of its function that enclose it, logs an
// error: calls logInternalError, or log.Error() with Err.
func causeLoggedBefore(path []ast.Node) bool {
	for i := len(path) - 2; i >= 0; i-- {
		var statements []ast.Stmt
		switch parent := path[i].(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return false
		case *ast.BlockStmt:
			statements = parent.List
		case *ast.CaseClause:
			statements = parent.Body
		case *ast.CommClause:
			statements = parent.Body
		}
		for _, statement := range statements {
			if statement == path[i+1] {
				break
			}
			if logsError(statement) {
				return true
			}
		}
	}
	return false
}

// logsError reports whether statement calls logInternalError, or log.Error()
// and Err.
func logsError(statement ast.Stmt) bool {
	var logInternal, logError, withErr bool
	ast.Inspect(statement, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			logInternal = logInternal || fun.Name == "logInternalError"
		case *ast.SelectorExpr:
			if receiver, ok := fun.X.(*ast.Ident); ok && receiver.Name == "log" && fun.Sel.Name == "Error" {
				logError = true
			}
			withErr = withErr || fun.Sel.Name == "Err"
		}
		return true
	})
	return logInternal || (logError && withErr)
}

// A case export that fails answers 500 and logs why, with the request's method
// and path but not its query, which can hold what the analyst searched for.
func TestCaseExportFailureLogsItsCause(t *testing.T) {
	api := newAPIContractHandler(t)
	if err := api.annotations.Close(); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	response := httptest.NewRecorder()
	api.HandleCaseEventsExport(response, httptest.NewRequest(http.MethodGet, "/api/case-events/export?format=csv&search=secret-term", nil))

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("export with a closed annotation store = %d %s, want 500", response.Code, response.Body.String())
	}
	var line map[string]any
	if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
		t.Fatalf("log = %q, want one JSON line: %v", logs.String(), err)
	}
	cause, _ := line["error"].(string)
	if line["level"] != "error" || line["method"] != http.MethodGet || line["path"] != "/api/case-events/export" ||
		!strings.Contains(cause, "database is closed") {
		t.Errorf("log = %s, want the error with its cause, method and path", logs.String())
	}
	if strings.Contains(logs.String(), "secret-term") {
		t.Errorf("log = %s, want no query string", logs.String())
	}
}
