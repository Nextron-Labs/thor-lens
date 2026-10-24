package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// acquireRequest binds work dispatched by any MCP transport to the case
// runtime. In particular, the legacy SSE transport returns HTTP 202 before it
// executes a tool, so the outer HTTP request alone cannot own this lifetime.
func (h *Handler) acquireRequest(parent context.Context) (context.Context, func(), bool) {
	if h == nil {
		return nil, nil, false
	}
	h.lifecycleMu.Lock()
	if h.closing {
		h.lifecycleMu.Unlock()
		return nil, nil, false
	}
	requestCtx, cancelRequest := context.WithCancel(parent)
	stopCancellation := context.AfterFunc(h.lifecycleCtx, cancelRequest)
	h.activeRequests.Add(1)
	h.activeRequestCount.Add(1)
	h.lifecycleMu.Unlock()

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			stopCancellation()
			cancelRequest()
			h.activeRequestCount.Add(-1)
			h.activeRequests.Done()
		})
	}
	return requestCtx, release, true
}

func (h *Handler) withToolLifecycle(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		requestCtx, release, acquired := h.acquireRequest(ctx)
		if !acquired {
			// This middleware runs outside registerTool, which adds _meta to
			// every other result.
			return h.withMCPResultMetadata(toolError("active case is being deactivated"), 0), nil
		}
		defer release()
		return next(requestCtx, request)
	}
}

func (h *Handler) withResourceLifecycle(next mcpserver.ResourceHandlerFunc) mcpserver.ResourceHandlerFunc {
	return func(ctx context.Context, request mcpgo.ReadResourceRequest) ([]mcpgo.ResourceContents, error) {
		if expectedActivationID := strings.TrimSpace(request.Header.Get(mcpprotocol.CaseActivationIDHeader)); expectedActivationID != "" && expectedActivationID != h.caseActivationID {
			return nil, fmt.Errorf("active case changed; reconnect before retrying")
		}
		requestCtx, release, acquired := h.acquireRequest(ctx)
		if !acquired {
			return nil, fmt.Errorf("active case is being deactivated")
		}
		defer release()
		return next(requestCtx, request)
	}
}

// ActiveRequestCount reports MCP tool and resource operations that currently
// own the case runtime, independent of the transport used to dispatch them.
func (h *Handler) ActiveRequestCount() int64 {
	if h == nil {
		return 0
	}
	return h.activeRequestCount.Load()
}

// BeginClose rejects new MCP work and cancels active operations without
// waiting for them. The owning case runtime uses this first phase to break
// query-publication dependency cycles before it drains all runtime users.
func (h *Handler) BeginClose() {
	if h == nil {
		return
	}
	h.beginCloseOnce.Do(func() {
		h.lifecycleMu.Lock()
		h.closing = true
		cancelLifecycle := h.cancelLifecycle
		h.lifecycleMu.Unlock()
		cancelLifecycle()
	})
}

// Close cancels and drains every case-bound MCP operation before its database
// and annotation stores are closed.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	h.BeginClose()
	h.closeOnce.Do(func() {
		h.activeRequests.Wait()
	})
}
