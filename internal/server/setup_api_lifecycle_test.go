package server

import (
	"context"
	"testing"
)

func TestAppStateDoesNotExposeClosingRuntime(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "closing-app-state", false)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project initial receiver batch: %v", err)
	}
	if state := host.appState(); state.Mode != "ready" || state.ActiveCase == nil {
		t.Fatalf("app-state before shutdown = %#v", state)
	}

	// Graceful shutdown begins closing before detaching the runtime. App-state
	// polling during that interval must not advertise unusable case services.
	host.cancelActiveCaseRequests()
	state := host.appState()
	if state.Mode != "setup" || state.ActiveCase != nil || state.MCP.Available || state.MCP.ActiveCase != "" || state.MCP.CaseActivationID != "" {
		t.Fatalf("app-state for closing runtime = %#v", state)
	}
	if state.MCP.BindingMode != mcpBindingModeReceiver || state.MCP.StatusReason != mcpStatusDeactivated {
		t.Fatalf("MCP closing state = %#v", state.MCP)
	}
}
