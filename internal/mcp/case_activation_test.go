package mcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestBuiltInMCPClientRejectsReplacementCaseRuntime(t *testing.T) {
	first := newContractHandler(t)
	replacement := newContractHandler(t)
	if first.caseActivationID == replacement.caseActivationID {
		t.Fatal("independent MCP handlers unexpectedly share a case activation ID")
	}

	var activeMu sync.RWMutex
	active := http.Handler(first.ServeHTTP())
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		activeMu.RLock()
		handler := active
		activeMu.RUnlock()
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()

	client := mcpclient.NewClient(endpoint.URL)
	if _, err := client.GetCaseInfo(t.Context()); err != nil {
		t.Fatalf("initial GetCaseInfo() error = %v", err)
	}

	activeMu.Lock()
	active = replacement.ServeHTTP()
	activeMu.Unlock()

	if _, err := client.GetCaseInfo(t.Context()); err == nil || !strings.Contains(err.Error(), "active case changed") {
		t.Fatalf("replacement GetCaseInfo() error = %v, want active-case change", err)
	}
}
