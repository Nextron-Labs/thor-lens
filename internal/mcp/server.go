package mcp

import (
	"context"
	"fmt"
	"os"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Handler holds the MCP server and storage references
type Handler struct {
	server      *server.MCPServer
	query       *storage.DuckDBEngine
	annotations *storage.AnnotationsStore
	meta        *timeline.CaseMeta
	caseDir     string
}

// NewHandler creates a new MCP handler with access to the storage layers
func NewHandler(query *storage.DuckDBEngine, annotations *storage.AnnotationsStore, caseDir string) (*Handler, error) {
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		return nil, fmt.Errorf("failed to load case metadata: %w", err)
	}

	h := &Handler{
		query:       query,
		annotations: annotations,
		meta:        meta,
		caseDir:     caseDir,
	}

	// Create MCP server
	h.server = server.NewMCPServer(
		"thor-lens",
		version.Version,
		server.WithToolCapabilities(true),
		server.WithResourceCapabilities(true, false),
	)

	// Register all tools and resources
	h.registerTools()
	h.registerResources()

	return h, nil
}

// registerTools registers all MCP tools
func (h *Handler) registerTools() {
	// Case information tools
	h.registerCaseInfoTools()

	// Query tools
	h.registerQueryTools()

	// Aggregation tools
	h.registerAggregationTools()

	// Tag tools
	h.registerTagTools()

	// Comment tools
	h.registerCommentTools()

	// Bookmark tools
	h.registerBookmarkTools()

	// Atomic score-shadow annotation bundle
	h.registerAnnotationBundleTools()

	// Selection tools
	h.registerSelectionTools()

	// Exclusion filter tools
	h.registerExclusionTools()

	// Analysis helper tools
	h.registerAnalysisTools()
}

// registerResources registers MCP resources
func (h *Handler) registerResources() {
	// Case info resource
	h.server.AddResource(mcp.NewResource(
		"case://info",
		"Case metadata including name, source file, time range, and event counts",
		mcp.WithMIMEType("application/json"),
	), h.handleCaseInfoResource)
}

// handleCaseInfoResource returns case metadata as a resource
func (h *Handler) handleCaseInfoResource(ctx context.Context, request mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	result := h.buildCaseInfo()
	return []mcp.ResourceContents{
		mcp.TextResourceContents{
			URI:      request.Params.URI,
			MIMEType: "application/json",
			Text:     toJSON(result),
		},
	}, nil
}

// ServeStdio starts the MCP server over stdio
func (h *Handler) ServeStdio() error {
	return server.ServeStdio(h.server)
}

// ServeSSE returns the SSE handler for HTTP integration
func (h *Handler) ServeSSE(baseURL string) *server.SSEServer {
	return server.NewSSEServer(h.server,
		server.WithSSEEndpoint("/sse"),
		server.WithMessageEndpoint("/message"),
		server.WithBaseURL(baseURL),
	)
}

// ServeHTTP returns a StreamableHTTPServer for HTTP transport (stateless, no SSE required)
// This is compatible with Claude Code's HTTP transport which POSTs directly to the endpoint
func (h *Handler) ServeHTTP() *server.StreamableHTTPServer {
	return server.NewStreamableHTTPServer(h.server,
		server.WithStateLess(true), // Stateless mode - no session management required
		server.WithEndpointPath("/mcp"),
	)
}

// RunStdio runs the MCP server in stdio mode (blocking)
func RunStdio(query *storage.DuckDBEngine, annotations *storage.AnnotationsStore, caseDir string) error {
	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		return err
	}

	fmt.Fprintln(os.Stderr, "THOR Lens MCP server running on stdio...")
	return handler.ServeStdio()
}
