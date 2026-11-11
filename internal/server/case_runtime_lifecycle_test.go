package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestCaseAPIRejectsRequestPinnedToPreviousActivation(t *testing.T) {
	called := false
	runtime := &caseRuntime{
		meta:         &timeline.CaseMeta{CaseName: "replacement-case"},
		activationID: "replacement-activation",
		apiHandler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			called = true
		}),
	}
	host := &caseHost{serviceCase: serviceCase{runtime: runtime}}
	request := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	request.Header.Set(mcpprotocol.CaseActivationIDHeader, "previous-activation")
	response := httptest.NewRecorder()

	host.handleCaseAPI(response, request)

	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
	// The browser shows this body in the view whose request was refused.
	if body := response.Body.String(); !strings.Contains(body, "the current case changed; return to Operations and reopen the intended case") {
		t.Errorf("body = %s, want it to say that the current case changed", body)
	}
	if called {
		t.Fatal("stale case-bound request reached the replacement runtime")
	}
}

func TestDeactivateCaseCancelsPersistentMCPRequestBeforeClosingRuntime(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	allowReturn := make(chan struct{})
	requestReturned := make(chan struct{})

	persistentHandler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
		close(cancelled)
		<-allowReturn
	})
	runtime := &caseRuntime{
		meta:    &timeline.CaseMeta{CaseName: "live-case"},
		mcpHTTP: persistentHandler,
		mcpSSE:  persistentHandler,
	}
	host := &caseHost{serviceCase: serviceCase{runtime: runtime}}

	go func() {
		defer close(requestReturned)
		host.handleMCP(
			httptest.NewRecorder(),
			httptest.NewRequest(http.MethodGet, "/mcp/sse", nil),
		)
	}()

	waitForLifecycleSignal(t, started, "persistent MCP request to start")
	deactivated := make(chan bool, 1)
	go func() { deactivated <- host.deactivateCase(false) }()

	waitForLifecycleSignal(t, cancelled, "persistent MCP request cancellation")
	select {
	case <-deactivated:
		t.Fatal("deactivateCase returned before the active MCP handler released its runtime reference")
	case <-time.After(50 * time.Millisecond):
	}

	close(allowReturn)
	waitForLifecycleSignal(t, requestReturned, "persistent MCP request to return")
	select {
	case changed := <-deactivated:
		if !changed {
			t.Fatal("deactivateCase returned false, want active runtime deactivated")
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("deactivateCase remained blocked after the persistent MCP request returned")
	}

	response := httptest.NewRecorder()
	host.handleMCP(response, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("MCP status after deactivation = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func TestReplacementRuntimeServesRequestsAfterPersistentMCPDeactivation(t *testing.T) {
	oldRuntime := &caseRuntime{
		meta:    &timeline.CaseMeta{CaseName: "old-case"},
		mcpHTTP: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		mcpSSE:  http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
	}
	host := &caseHost{serviceCase: serviceCase{runtime: oldRuntime}}
	if !host.deactivateCase(false) {
		t.Fatal("deactivateCase returned false, want old runtime deactivated")
	}

	replacement := &caseRuntime{
		meta: &timeline.CaseMeta{CaseName: "replacement-case"},
		mcpHTTP: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if request.Context().Err() != nil {
				t.Errorf("replacement request started with cancelled context: %v", request.Context().Err())
			}
			response.WriteHeader(http.StatusNoContent)
		}),
		mcpSSE: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
	}
	host.runtimeMu.Lock()
	host.runtime = replacement
	host.runtimeMu.Unlock()

	response := httptest.NewRecorder()
	host.handleMCP(response, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("replacement MCP status = %d, want %d", response.Code, http.StatusNoContent)
	}
	if !host.deactivateCase(false) {
		t.Fatal("deactivateCase returned false, want replacement runtime deactivated")
	}
}

func waitForLifecycleSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(testWaitTimeout):
		t.Fatalf("timed out waiting for %s", description)
	}
}
