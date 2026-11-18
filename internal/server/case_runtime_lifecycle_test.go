package server

import (
	"context"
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
	// The browser shows this body where the refused request was made, such
	// as under an unsent comment: it says what happened, for an analyst.
	if body := response.Body.String(); !strings.Contains(body, "this case was closed or replaced, for example in another browser tab; the request was not carried out") {
		t.Errorf("body = %s, want it to say that the case was closed or replaced", body)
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

// newClosingCaseHost returns a host whose active case serves the contract case
// API. While the case is open, a request runs inside runtime.apiHandler.
func newClosingCaseHost(t *testing.T) (*caseHost, *caseRuntime, http.Handler) {
	t.Helper()
	api := newAPIContractHandler(t)
	runtime := &caseRuntime{meta: &timeline.CaseMeta{CaseName: "closing-case"}, caseDir: api.caseDir}
	caseAPI := newCaseAPIHandler(api, false)
	runtime.apiHandler = caseAPI
	return &caseHost{serviceCase: serviceCase{runtime: runtime}}, runtime, caseAPI
}

// Closing a case cancels the requests that run on it. Such a request answers
// 503 with a JSON error, so that the browser tab which sent it can say why.
// It used to answer 200 with an empty body, which the tab failed to parse.
func TestCaseCloseAnswersTheRequestsItCancelsWith503(t *testing.T) {
	for _, target := range []string{"/api/events?limit=1", "/api/filtered-counts", "/api/buckets-by-type"} {
		t.Run(target, func(t *testing.T) {
			host, runtime, caseAPI := newClosingCaseHost(t)
			deactivated := make(chan struct{})
			runtime.apiHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The case closes while the request runs.
				go func() {
					defer close(deactivated)
					host.deactivateCase(false)
				}()
				<-r.Context().Done()
				caseAPI.ServeHTTP(w, r)
			})
			response := httptest.NewRecorder()
			host.handleCaseAPI(response, httptest.NewRequest(http.MethodGet, target, nil))
			waitForLifecycleSignal(t, deactivated, "the case to close")
			if response.Code != http.StatusServiceUnavailable ||
				response.Body.String() != `{"error":"the case was closed while the request ran"}`+"\n" {
				t.Fatalf("GET %s = %d %q; want 503 and a JSON error", target, response.Code, response.Body.String())
			}
		})
	}
}

// A request whose client went away is cancelled as well, but no one reads its
// answer: nothing is written.
func TestCaseRequestCancelledByItsClientWritesNothing(t *testing.T) {
	host, _, _ := newClosingCaseHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := httptest.NewRecorder()
	host.handleCaseAPI(response, httptest.NewRequest(http.MethodGet, "/api/events?limit=1", nil).WithContext(ctx))
	if response.Body.Len() != 0 {
		t.Fatalf("GET /api/events for a client that went away = %d %q; want nothing written", response.Code, response.Body.String())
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
