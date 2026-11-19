package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog/log"
)

const (
	// maxLoggedBodyBytes caps request and response bodies in trace logs so a
	// single tool call cannot flood a terminal even at the most verbose level.
	maxLoggedBodyBytes = 1024
	// maxErrorBodyBytes caps response bodies embedded in returned errors, which
	// end up in CLI output and run records.
	maxErrorBodyBytes = 256
	// completeRawFields is the max_raw_bytes value that asks get_event and
	// get_log_line_neighborhood for complete raw_* fields. The server cuts
	// each field to 32 KiB by default, and a cut field is no longer the JSON
	// the engine decodes.
	completeRawFields = 0
	// defaultMaxResponseBytes bounds the response body read into memory.
	// The largest legitimate response is get_event with complete raw fields:
	// the import loads records of up to 64 MiB, and raw_record (the record)
	// plus raw_object, raw_reasons and raw_references (parts of it), escaped
	// twice (the tool's JSON text inside the JSON-RPC body), come to at most
	// about three times the record, so about 192 MiB.
	defaultMaxResponseBytes = 256 << 20
)

// AuthTokenEnv names the environment variable that holds the access token of
// a THOR Lens service, for thorlens serve and for thorlens-agents.
const AuthTokenEnv = "THORLENS_AUTH_TOKEN"

// Client is an MCP client that communicates with THOR Lens MCP server
type Client struct {
	baseURL          string
	httpClient       *http.Client
	maxResponseBytes int
	requestCounter   atomic.Uint64
	annotationMu     sync.RWMutex
	annotation       AnnotationProvenance
	runToken         string
	authToken        string
	caseActivationMu sync.RWMutex
	caseActivationID string
	initialBinding   chan struct{}
	initialBindOnce  sync.Once
	// sessionMu guards the Streamable HTTP session that the first call opens.
	// sessionID stays empty when the server issues none, as earlier THOR Lens
	// servers did.
	sessionMu     sync.Mutex
	sessionOpened bool
	sessionID     string
}

// NewClient creates a new MCP client for the server at serverURL, normalized as
// described at NormalizeURL.
func NewClient(serverURL string) *Client {
	baseURL, err := NormalizeURL(serverURL)
	if err != nil {
		// Keep an unusable value as given so the first request reports it.
		// Callers that want to fail early validate with NormalizeURL first.
		baseURL = serverURL
	}

	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
		maxResponseBytes: defaultMaxResponseBytes,
	}
}

// NormalizeURL returns the MCP endpoint URL for serverURL. The Streamable HTTP
// endpoint is /mcp, so a bare host, a trailing slash and the legacy SSE paths
// (/sse and /mcp/sse) all resolve to it: any other path on the web server's
// port is answered by the web UI with a 200 HTML page, which only surfaces
// later as an unreadable JSON-RPC response. Other explicit paths are kept, so
// an endpoint behind a reverse-proxy prefix still works. Scheme, host and port
// are kept; anything but http and https is rejected.
func NormalizeURL(serverURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("MCP server URL %q must be an http:// or https:// URL such as http://127.0.0.1:8080/mcp", serverURL)
	}

	switch path := strings.TrimRight(u.Path, "/"); path {
	case "", "/sse", "/mcp/sse":
		u.Path = "/mcp"
	default:
		u.Path = path
	}
	return u.String(), nil
}

// SetAnnotationProvenance sets the context automatically attached to future
// annotation tool calls. The engine is single-threaded, but the lock keeps the
// client safe for callers that share it across goroutines.
func (c *Client) SetAnnotationProvenance(provenance AnnotationProvenance) {
	c.annotationMu.Lock()
	c.annotation = provenance
	c.annotationMu.Unlock()
}

// SetRunToken sets the token of the run's registration, which every later
// call sends in the run-token header: the server attributes annotations to a
// run only when the call carries its token.
func (c *Client) SetRunToken(token string) {
	c.annotationMu.Lock()
	c.runToken = token
	c.annotationMu.Unlock()
}

// SetAuthToken sets the access token of a THOR Lens service that asks for
// one, which every later call sends as a bearer token; empty sends none.
func (c *Client) SetAuthToken(token string) {
	c.annotationMu.Lock()
	c.authToken = strings.TrimSpace(token)
	c.annotationMu.Unlock()
}

func (c *Client) applyAnnotationProvenance(args map[string]interface{}) {
	c.annotationMu.RLock()
	provenance := c.annotation
	c.annotationMu.RUnlock()
	applyAnnotationProvenanceArgs(args, provenance)
}

// applyAnnotationProvenanceArgs adds the provenance fields that are set to
// args. The json tags of AnnotationProvenance are the annotation tools'
// argument names, and omitempty leaves out the fields that are not set.
func applyAnnotationProvenanceArgs(args map[string]interface{}, provenance AnnotationProvenance) {
	if provenance.RunID == "" || provenance.ScenarioID == "" {
		return
	}
	// Strings and string slices always encode, and an encoded struct decodes
	// into a map.
	encoded, _ := json.Marshal(provenance)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &fields)
	for name, value := range fields {
		args[name] = value
	}
}

// JSON-RPC 2.0 request format (required by mcp-go StreamableHTTPServer)
type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      uint64      `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params,omitempty"`
}

// ToolCallParams represents the params for a tools/call request
type ToolCallParams struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
}

// JSON-RPC 2.0 response format
type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCP tool result format (inside jsonRPCResponse.Result)
type ToolCallResult struct {
	Content []ContentItem  `json:"content"`
	IsError bool           `json:"isError,omitempty"`
	Meta    map[string]any `json:"_meta,omitempty"`
}

type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallTool calls an MCP tool and returns the response using JSON-RPC 2.0
func (c *Client) CallTool(ctx context.Context, toolName string, args map[string]interface{}) (json.RawMessage, error) {
	// Only the first call is allowed to establish the case binding. Concurrent
	// first calls would otherwise all leave without an activation header and a
	// later one could mutate a replacement case before its response reveals the
	// switch. Once bound, calls remain fully concurrent.
	releaseInitialBinding, err := c.acquireInitialCaseBinding(ctx)
	if err != nil {
		return nil, err
	}
	defer releaseInitialBinding()
	session, err := c.openSession(ctx)
	if err != nil {
		return nil, err
	}

	// Build JSON-RPC 2.0 request
	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      c.requestCounter.Add(1),
		Method:  "tools/call",
		Params: ToolCallParams{
			Name:      toolName,
			Arguments: args,
		},
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	log.Trace().
		Str("url", c.baseURL).
		Str("tool", toolName).
		Str("request", snippet(body, maxLoggedBodyBytes)).
		Msg("MCP CallTool request")

	status, _, respBody, err := c.post(ctx, body, session)
	if err != nil {
		return nil, err
	}

	log.Trace().
		Int("status", status).
		Str("response", snippet(respBody, maxLoggedBodyBytes)).
		Msg("MCP CallTool response")

	// The server ended the session: the case it was opened on was closed or
	// replaced. A new session would read and annotate whichever case is open
	// now, so the call fails like a changed activation.
	if status == http.StatusNotFound && session != "" {
		return nil, fmt.Errorf("MCP active case changed or closed, which ended the session; reconnect before retrying")
	}
	rpcResp, err := decodeRPCResponse(status, respBody)
	if err != nil {
		return nil, err
	}

	// Parse the tool result from the Result field
	var toolResult ToolCallResult
	if err := json.Unmarshal(rpcResp.Result, &toolResult); err != nil {
		// Maybe Result is directly the data we want
		log.Trace().Str("result", snippet(rpcResp.Result, maxLoggedBodyBytes)).Msg("Could not parse as ToolCallResult, returning raw")
		return rpcResp.Result, nil
	}
	if err := c.bindOrValidateCaseActivation(toolResult.Meta); err != nil {
		return nil, err
	}

	if toolResult.IsError {
		if len(toolResult.Content) > 0 {
			return nil, &toolResultError{text: toolResult.Content[0].Text}
		}
		return nil, fmt.Errorf("tool error: unknown")
	}

	// Extract text content from tool result
	if len(toolResult.Content) > 0 && toolResult.Content[0].Type == "text" {
		content := json.RawMessage(toolResult.Content[0].Text)
		var legacyError struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(content, &legacyError) == nil && legacyError.Error != "" {
			return nil, fmt.Errorf("tool error: %s", legacyError.Error)
		}
		log.Debug().
			Str("tool", toolName).
			Int("content_len", len(toolResult.Content[0].Text)).
			Msg("MCP tool returned text content")
		return content, nil
	}

	// Return raw result if we can't parse it
	return rpcResp.Result, nil
}

// mcpProtocolVersion is the MCP revision the client asks for in initialize.
const mcpProtocolVersion = "2025-06-18"

// openSession sends initialize and notifications/initialized once, before the
// first tool call, and returns the session ID the server issued, empty when it
// issued none. The session lasts as long as the case activation the server
// has open; the client never opens a second one.
func (c *Client) openSession(ctx context.Context) (string, error) {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	if c.sessionOpened {
		return c.sessionID, nil
	}
	initialize, err := json.Marshal(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      c.requestCounter.Add(1),
		Method:  "initialize",
		Params: map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "thor-lens-agents", "version": version.Version},
		},
	})
	if err != nil {
		return "", fmt.Errorf("failed to marshal request: %w", err)
	}
	status, header, respBody, err := c.post(ctx, initialize, "")
	if err != nil {
		return "", err
	}
	if _, err := decodeRPCResponse(status, respBody); err != nil {
		return "", err
	}
	session := header.Get(mcpprotocol.SessionIDHeader)
	initialized, _ := json.Marshal(map[string]string{"jsonrpc": "2.0", "method": "notifications/initialized"})
	status, _, respBody, err = c.post(ctx, initialized, session)
	if err != nil {
		return "", err
	}
	if status/100 != 2 {
		return "", fmt.Errorf("MCP error (status %d): %s", status, snippet(respBody, maxErrorBodyBytes))
	}
	c.sessionOpened, c.sessionID = true, session
	return session, nil
}

// post sends one JSON-RPC message in session, or without a session header when
// it is empty, and returns the answer's status, header and body, which it
// reads up to maxResponseBytes.
func (c *Client) post(ctx context.Context, body []byte, session string) (int, http.Header, []byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "POST", c.baseURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	// The client reads only JSON answers; THOR Lens sends no event stream.
	httpReq.Header.Set("Accept", "application/json")
	if session != "" {
		httpReq.Header.Set(mcpprotocol.SessionIDHeader, session)
	}
	if activationID := c.boundCaseActivationID(); activationID != "" {
		httpReq.Header.Set(mcpprotocol.CaseActivationIDHeader, activationID)
	}
	c.annotationMu.RLock()
	runToken, authToken := c.runToken, c.authToken
	c.annotationMu.RUnlock()
	if runToken != "" {
		httpReq.Header.Set(mcpprotocol.AgentRunTokenHeader, runToken)
	}
	if authToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+authToken)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		log.Error().Err(err).Str("url", c.baseURL).Msg("MCP request failed")
		return 0, nil, nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(c.maxResponseBytes)+1))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("failed to read response: %w", err)
	}
	if len(respBody) > c.maxResponseBytes {
		return 0, nil, nil, fmt.Errorf("MCP response body (status %d) is larger than %d MiB: %s…",
			resp.StatusCode, c.maxResponseBytes>>20, prefix(respBody, maxErrorBodyBytes))
	}
	return resp.StatusCode, resp.Header, respBody, nil
}

// decodeRPCResponse reads the JSON-RPC answer to a request: status must be
// 200 and the body a response without an error.
func decodeRPCResponse(status int, respBody []byte) (*jsonRPCResponse, error) {
	if status == http.StatusUnauthorized {
		return nil, fmt.Errorf("MCP error (status %d): the THOR Lens service needs its access token; set %s for this process: %s",
			status, AuthTokenEnv, snippet(respBody, maxErrorBodyBytes))
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("MCP error (status %d): %s", status, snippet(respBody, maxErrorBodyBytes))
	}
	var rpcResp jsonRPCResponse
	if err := json.Unmarshal(respBody, &rpcResp); err != nil {
		return nil, fmt.Errorf("failed to parse JSON-RPC response: %w (body: %s)", err, snippet(respBody, maxErrorBodyBytes))
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("JSON-RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return &rpcResp, nil
}

// toolResultError is a tool result that the server marked as an error. Its
// text is the tool's error payload, a JSON object for THOR Lens tools.
type toolResultError struct {
	text string
}

func (e *toolResultError) Error() string {
	return "tool error: " + e.text
}

// ErrEventNotFound reports that the case has no event with the requested
// ID: a read tool answered "Event not found", or a tool that checks the ID
// first answered "Event '<id>' not found. ..." (docs/MCP.md, Errors). A lookup
// that failed ("Failed to load event", "Failed to verify event_id") says
// nothing about the event and is not this error.
var ErrEventNotFound = errors.New("event not found")

// Is reports whether the tool error is ErrEventNotFound.
func (e *toolResultError) Is(target error) bool {
	if target != ErrEventNotFound {
		return false
	}
	var reply struct {
		Error   string `json:"error"`
		EventID string `json:"event_id"`
	}
	if json.Unmarshal([]byte(e.text), &reply) != nil {
		return false
	}
	return reply.Error == "Event not found" ||
		strings.HasPrefix(reply.Error, "Event '"+reply.EventID+"' not found.")
}

// snippet shortens body to at most limit bytes, cut at a character boundary,
// and records the original size, e.g. "<!doctype html>…(973 bytes)".
func snippet(body []byte, limit int) string {
	if len(body) <= limit {
		return string(body)
	}
	return fmt.Sprintf("%s…(%d bytes)", prefix(body, limit), len(body))
}

// prefix returns the first bytes of body, at most limit, cut at a character
// boundary.
func prefix(body []byte, limit int) []byte {
	if len(body) <= limit {
		return body
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut]
}

func (c *Client) acquireInitialCaseBinding(ctx context.Context) (func(), error) {
	if c.boundCaseActivationID() != "" {
		return func() {}, nil
	}
	c.initialBindOnce.Do(func() {
		c.initialBinding = make(chan struct{}, 1)
		c.initialBinding <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.initialBinding:
	}
	if c.boundCaseActivationID() != "" {
		c.initialBinding <- struct{}{}
		return func() {}, nil
	}
	return func() { c.initialBinding <- struct{}{} }, nil
}

func (c *Client) boundCaseActivationID() string {
	c.caseActivationMu.RLock()
	defer c.caseActivationMu.RUnlock()
	return c.caseActivationID
}

func (c *Client) bindOrValidateCaseActivation(meta map[string]any) error {
	raw, present := meta[mcpprotocol.CaseActivationIDMetaField]
	if !present {
		if c.boundCaseActivationID() != "" {
			return fmt.Errorf("MCP response omitted the bound case activation ID; reconnect before retrying")
		}
		return nil
	}
	activationID, ok := raw.(string)
	activationID = strings.TrimSpace(activationID)
	if !ok || activationID == "" {
		return fmt.Errorf("MCP response contained an invalid case activation ID")
	}

	c.caseActivationMu.Lock()
	defer c.caseActivationMu.Unlock()
	if c.caseActivationID == "" {
		c.caseActivationID = activationID
		return nil
	}
	if c.caseActivationID != activationID {
		return fmt.Errorf("MCP active case changed; reconnect before retrying")
	}
	return nil
}

// SearchEvents searches for events matching the given criteria
func (c *Client) SearchEvents(ctx context.Context, params SearchParams) ([]Event, error) {
	page, err := c.SearchEventsPage(ctx, params)
	if err != nil {
		return nil, err
	}
	return page.Events, nil
}

// SearchEventsPage returns pagination metadata and a data version that can be
// supplied on subsequent pages to reject a mixed live-data snapshot.
func (c *Client) SearchEventsPage(ctx context.Context, params SearchParams) (*SearchEventsPage, error) {
	args := make(map[string]interface{})

	if params.Query != "" {
		args["query"] = params.Query
	}
	if params.MinScore > 0 {
		args["min_score"] = params.MinScore
	}
	if params.MaxScore != nil {
		args["max_score"] = *params.MaxScore
	}
	if params.IncludeUntimed {
		args["include_untimed"] = true
	}
	if params.ObjectType != "" {
		args["object_type"] = params.ObjectType
	}
	if params.TimeFrom != "" {
		args["from"] = params.TimeFrom
	}
	if params.TimeTo != "" {
		args["to"] = params.TimeTo
	}
	if params.SortBy != "" {
		args["sort_by"] = params.SortBy
	}
	if params.SortDescending {
		args["sort_descending"] = true
	}
	if params.DataVersion > 0 {
		args["data_version"] = strconv.FormatUint(params.DataVersion, 10)
	}
	if params.ExclusionVersion != "" {
		args["exclusion_version"] = params.ExclusionVersion
	}
	if params.Limit > 0 {
		args["limit"] = params.Limit
	}
	if params.Offset > 0 {
		args["offset"] = params.Offset
	}

	result, err := c.CallTool(ctx, "search_events", args)
	if err != nil {
		return nil, err
	}

	var response SearchEventsPage
	if err := decodeEventList(result, &response, &response.Events); err != nil {
		return nil, err
	}
	return &response, nil
}

// decodeEventList decodes the result of a tool that lists events into page,
// an object with an events field and the tool's metadata. A bare array of
// events, the result of servers before the object, is decoded into events,
// page's events field, and leaves the metadata zero.
func decodeEventList(raw json.RawMessage, page any, events *[]Event) error {
	err := json.Unmarshal(raw, page)
	if err == nil {
		return nil
	}
	if json.Unmarshal(raw, events) != nil {
		return fmt.Errorf("failed to parse events: %w", err)
	}
	return nil
}

// GetHighScoreEvents gets events with score above threshold
func (c *Client) GetHighScoreEvents(ctx context.Context, minScore, limit int) ([]Event, error) {
	page, err := c.getHighScoreEventsPage(ctx, minScore, limit, 0)
	if err != nil {
		return nil, err
	}
	return page.Events, nil
}

type highScoreEventsPage struct {
	Events     []Event `json:"events"`
	HasMore    bool    `json:"has_more"`
	NextOffset int     `json:"next_offset"`
}

func (c *Client) getHighScoreEventsPage(ctx context.Context, minScore, limit, offset int) (*highScoreEventsPage, error) {
	args := map[string]interface{}{
		"min_score": minScore,
		"offset":    offset,
	}
	if limit > 0 {
		args["limit"] = limit
	}

	result, err := c.CallTool(ctx, "get_high_score_events", args)
	if err != nil {
		return nil, err
	}

	var response highScoreEventsPage
	if err := decodeEventList(result, &response, &response.Events); err != nil {
		return nil, err
	}
	return &response, nil
}

// GetHighScoreEventsUpTo retrieves score-ordered seed candidates across pages,
// bounded by maxEvents. The MCP contract caps a page at 500, so callers can
// safely request the complete practical seed set without trusting an LLM's
// often-small initial limit (for example, 20).
func (c *Client) GetHighScoreEventsUpTo(ctx context.Context, minScore, pageSize, maxEvents int) (*HighScoreEventsResult, error) {
	const maxMCPPageSize = 500
	if maxEvents <= 0 || maxEvents > maxMCPPageSize {
		maxEvents = maxMCPPageSize
	}
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > maxMCPPageSize {
		pageSize = maxMCPPageSize
	}
	if pageSize > maxEvents {
		pageSize = maxEvents
	}

	result := &HighScoreEventsResult{Events: make([]Event, 0, maxEvents)}
	seen := make(map[string]struct{}, maxEvents)
	offset := 0
	for len(result.Events) < maxEvents {
		limit := min(pageSize, maxEvents-len(result.Events))
		page, err := c.getHighScoreEventsPage(ctx, minScore, limit, offset)
		if err != nil {
			return nil, err
		}
		result.Pages++

		added := 0
		for _, event := range page.Events {
			if event.EventID == "" {
				continue
			}
			if _, exists := seen[event.EventID]; exists {
				continue
			}
			seen[event.EventID] = struct{}{}
			result.Events = append(result.Events, event)
			added++
			if len(result.Events) == maxEvents {
				break
			}
		}

		result.HasMore = page.HasMore
		if !page.HasMore {
			break
		}
		if len(result.Events) >= maxEvents {
			result.HasMore = true
			break
		}
		// A server predating high-score pagination may ignore offset and
		// return the same page. Stop safely instead of spinning forever.
		if added == 0 {
			result.HasMore = true
			break
		}
		nextOffset := page.NextOffset
		if nextOffset <= offset {
			nextOffset = offset + len(page.Events)
		}
		if nextOffset <= offset {
			result.HasMore = true
			break
		}
		offset = nextOffset
	}

	return result, nil
}

// GetEvent gets a single event by ID
func (c *Client) GetEvent(ctx context.Context, eventID string) (*Event, error) {
	args := map[string]interface{}{
		"event_id":      eventID,
		"max_raw_bytes": completeRawFields,
	}

	result, err := c.CallTool(ctx, "get_event", args)
	if err != nil {
		return nil, err
	}

	var event Event
	if err := json.Unmarshal(result, &event); err != nil {
		return nil, fmt.Errorf("failed to parse event: %w", err)
	}
	if event.EventID == "" {
		return nil, fmt.Errorf("get_event returned no event for %q", eventID)
	}

	return &event, nil
}

// GetEventsByIDs gets the full detail of each event eventIDs names in one
// get_events_by_ids call, in request order, with complete raw fields as
// GetEvent gets them. An ID the server does not find is left out. The server
// accepts at most 50 IDs and fails a result larger than 256 KiB.
func (c *Client) GetEventsByIDs(ctx context.Context, eventIDs []string) ([]Event, error) {
	args := map[string]interface{}{
		"event_ids":     eventIDs,
		"max_raw_bytes": completeRawFields,
	}

	result, err := c.CallTool(ctx, "get_events_by_ids", args)
	if err != nil {
		return nil, err
	}

	var response struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return nil, fmt.Errorf("failed to parse events: %w", err)
	}
	return response.Events, nil
}

// GetEventsAroundTime gets events around a specific event's timestamp
func (c *Client) GetEventsAroundTime(ctx context.Context, eventID string, windowMins int) ([]Event, error) {
	return c.GetEventsAroundTimeWithLimit(ctx, eventID, windowMins, 0)
}

// GetEventsAroundTimeWithLimit gets a bounded temporal neighborhood.
func (c *Client) GetEventsAroundTimeWithLimit(ctx context.Context, eventID string, windowMins, limit int) ([]Event, error) {
	result, err := c.GetEventsAroundTimeResult(ctx, eventID, windowMins, limit)
	if err != nil {
		return nil, err
	}
	return result.Events, nil
}

// GetEventsAroundTimeResult gets a bounded temporal neighborhood with the
// number of events in the window and whether the limit left some out. A zero
// limit retains the MCP server's default.
func (c *Client) GetEventsAroundTimeResult(ctx context.Context, eventID string, windowMins, limit int) (*EventsAroundTimeResult, error) {
	args := map[string]interface{}{
		"event_id":       eventID,
		"window_minutes": windowMins,
	}
	if limit > 0 {
		args["limit"] = limit
	}

	raw, err := c.CallTool(ctx, "get_events_around_time", args)
	if err != nil {
		return nil, err
	}

	// The tool lists its events flat, with no reference, entity or temporal
	// groups.
	var result EventsAroundTimeResult
	if err := decodeEventList(raw, &result, &result.Events); err != nil {
		return nil, err
	}
	return &result, nil
}

// AddTag adds a tag to an event
func (c *Client) AddTag(ctx context.Context, eventID, tag, category string) error {
	args := map[string]interface{}{
		"event_id": eventID,
		"tag":      tag,
	}
	if category != "" {
		args["category"] = category
	}
	c.applyAnnotationProvenance(args)

	_, err := c.CallTool(ctx, "add_tag", args)
	return err
}

// ErrAnnotationNotApplied reports that the server added no comment for an
// add_comment or apply_agent_annotation_bundle call with run provenance: the
// run had already applied the same call, or had already commented on the
// event with something else. Nothing of the call was written; it is not a
// failure, but the caller must not count it as an annotation.
var ErrAnnotationNotApplied = errors.New("annotation not applied")

// AddComment adds a comment to an event. It returns an error wrapping
// ErrAnnotationNotApplied when the server added no comment.
func (c *Client) AddComment(ctx context.Context, eventID, comment string) error {
	args := map[string]interface{}{
		"event_id": eventID,
		"comment":  comment,
	}
	c.applyAnnotationProvenance(args)

	return annotationReplyError(c.CallTool(ctx, "add_comment", args))
}

// annotationReplyError maps the reply of add_comment or
// apply_agent_annotation_bundle to ErrAnnotationNotApplied when the server
// added no comment: a reply with comment_added false, or a tool error with
// status "conflict". A reply without comment_added, from a server that
// predates it, means the comment was added.
func annotationReplyError(result json.RawMessage, err error) error {
	var toolErr *toolResultError
	if errors.As(err, &toolErr) {
		var reply struct {
			Error  string `json:"error"`
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(toolErr.text), &reply) == nil && reply.Status == "conflict" {
			return fmt.Errorf("%w: %s", ErrAnnotationNotApplied, reply.Error)
		}
	}
	if err != nil {
		return err
	}
	var reply struct {
		CommentAdded *bool  `json:"comment_added"`
		Message      string `json:"message"`
	}
	if json.Unmarshal(result, &reply) == nil && reply.CommentAdded != nil && !*reply.CommentAdded {
		return fmt.Errorf("%w: %s", ErrAnnotationNotApplied, reply.Message)
	}
	return nil
}

// SetBookmark sets the agent bookmark on an event, or removes it when
// bookmarked is false.
func (c *Client) SetBookmark(ctx context.Context, eventID string, bookmarked bool) error {
	args := map[string]interface{}{
		"event_id": eventID,
	}
	if !bookmarked {
		_, err := c.CallTool(ctx, "remove_bookmark", args)
		return err
	}
	c.applyAnnotationProvenance(args)

	_, err := c.CallTool(ctx, "set_bookmark", args)
	return err
}

// ApplyAgentAnnotationBundle atomically applies at least one tag, one comment,
// and an optional bookmark using explicit score-shadow provenance. Unlike the
// legacy annotation methods, this call never depends on mutable client state.
// It returns an error wrapping ErrAnnotationNotApplied when the server
// applied nothing of the bundle.
func (c *Client) ApplyAgentAnnotationBundle(
	ctx context.Context,
	eventID string,
	tags []string,
	comment string,
	bookmark bool,
	bookmarkLabel string,
	provenance AnnotationProvenance,
) error {
	args := map[string]interface{}{
		"event_id": eventID,
		"tags":     tags,
		"comment":  comment,
		"bookmark": bookmark,
	}
	if bookmarkLabel != "" {
		args["bookmark_label"] = bookmarkLabel
	}
	applyAnnotationProvenanceArgs(args, provenance)

	return annotationReplyError(c.CallTool(ctx, "apply_agent_annotation_bundle", args))
}

// ListTags returns the case's limit most used tags, the most used first, and
// the number of distinct tags.
func (c *Client) ListTags(ctx context.Context, limit int) (*TagList, error) {
	result, err := c.CallTool(ctx, "list_tags", map[string]interface{}{"limit": limit})
	if err != nil {
		return nil, err
	}
	var list TagList
	if err := json.Unmarshal(result, &list); err != nil {
		return nil, fmt.Errorf("failed to parse tag list: %w", err)
	}
	return &list, nil
}

// GetCaseInfo gets information about the current case
func (c *Client) GetCaseInfo(ctx context.Context) (*CaseInfo, error) {
	result, err := c.CallTool(ctx, "get_case_info", nil)
	if err != nil {
		return nil, err
	}

	var info CaseInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("failed to parse case info: %w", err)
	}

	return &info, nil
}

// MaxCountedConditions is the number of conditions one count_conditions call
// takes.
const MaxCountedConditions = 12

// CountConditions counts how many source records, hosts and scans of the case
// match each condition, with count_conditions. It takes at most
// MaxCountedConditions conditions and answers one count for each, in order.
func (c *Client) CountConditions(ctx context.Context, conditions []PopulationCondition) (*ConditionCounts, error) {
	if len(conditions) == 0 || len(conditions) > MaxCountedConditions {
		return nil, fmt.Errorf("count_conditions takes 1 to %d conditions, got %d", MaxCountedConditions, len(conditions))
	}
	items := make([]interface{}, len(conditions))
	for index, condition := range conditions {
		exact := make(map[string]interface{}, len(condition.Exact))
		for field, value := range condition.Exact {
			exact[field] = value
		}
		items[index] = map[string]interface{}{"exact": exact}
	}
	result, err := c.CallTool(ctx, "count_conditions", map[string]interface{}{"conditions": items})
	if err != nil {
		return nil, err
	}
	var counts ConditionCounts
	if err := json.Unmarshal(result, &counts); err != nil {
		return nil, fmt.Errorf("failed to parse condition counts: %w", err)
	}
	if len(counts.Conditions) != len(conditions) {
		return nil, fmt.Errorf("count_conditions answered %d counts for %d conditions", len(counts.Conditions), len(conditions))
	}
	for index, count := range counts.Conditions {
		if count.Index != index {
			return nil, fmt.Errorf("count_conditions answered index %d at position %d", count.Index, index)
		}
	}
	return &counts, nil
}

// FindRelatedEvents finds events related to a given event
func (c *Client) FindRelatedEvents(ctx context.Context, eventID string, method string, limit int) ([]Event, error) {
	timeWindowMinutes := 0
	if method == "time" {
		timeWindowMinutes = 60
	}
	return c.FindRelatedEventsWithWindow(ctx, eventID, timeWindowMinutes, limit)
}

// FindRelatedEventsWithWindow finds reference, entity, and temporal matches
// while preserving the exact temporal window requested by the caller. A zero
// window or limit omits the argument and retains the MCP server's default.
func (c *Client) FindRelatedEventsWithWindow(ctx context.Context, eventID string, timeWindowMinutes, limit int) ([]Event, error) {
	result, err := c.FindRelatedEventsResult(ctx, eventID, timeWindowMinutes, limit, 0)
	if err != nil {
		return nil, err
	}
	return result.Events, nil
}

// FindRelatedEventsResult is FindRelatedEventsWithWindow with the matches of
// each group, whether a group left matches out, and the scope of the search.
// A referenceLimit below limit caps the reference matches, so that the entity
// and temporal matches share the rest of limit even when the event has more
// reference matches than that; zero keeps the server's default, all of limit.
func (c *Client) FindRelatedEventsResult(ctx context.Context, eventID string, timeWindowMinutes, limit, referenceLimit int) (*RelatedEventsResult, error) {
	args := map[string]interface{}{
		"event_id": eventID,
	}
	if limit > 0 {
		args["limit"] = limit
	}
	if referenceLimit > 0 {
		args["reference_limit"] = referenceLimit
	}
	if timeWindowMinutes > 0 {
		args["time_window_minutes"] = timeWindowMinutes
	}

	raw, err := c.CallTool(ctx, "find_related_events", args)
	if err != nil {
		return nil, err
	}
	return decodeRelated(raw)
}

// decodeRelated decodes a find_related_events result. Its Events are the
// reference, entity and temporal matches, in that order and each event once,
// unless the result lists its events flat.
func decodeRelated(raw json.RawMessage) (*RelatedEventsResult, error) {
	var result RelatedEventsResult
	if err := decodeEventList(raw, &result, &result.Events); err != nil {
		return nil, err
	}
	if len(result.Events) > 0 {
		return &result, nil
	}

	groups := [][]Event{result.ReferenceMatches.Events, result.EntityMatches.Events, result.TemporalMatches.Events}
	result.Events = make([]Event, 0, len(groups[0])+len(groups[1])+len(groups[2]))
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, event := range group {
			if !seen[event.EventID] {
				seen[event.EventID] = true
				result.Events = append(result.Events, event)
			}
		}
	}
	return &result, nil
}

// GetLogLineNeighborhood returns timed and untimed log-line events from the
// same origin file near the pivot's object.line_index. The pivot itself is
// excluded. A zero limit retains the MCP server's default.
func (c *Client) GetLogLineNeighborhood(ctx context.Context, eventID string, radius, limit int) (*LogLineNeighborhoodResult, error) {
	args := map[string]interface{}{
		"event_id":      eventID,
		"radius":        radius,
		"include_pivot": false,
		"max_raw_bytes": completeRawFields,
	}
	if limit > 0 {
		args["limit"] = limit
	}

	result, err := c.CallTool(ctx, "get_log_line_neighborhood", args)
	if err != nil {
		return nil, err
	}

	var neighborhood LogLineNeighborhoodResult
	if err := json.Unmarshal(result, &neighborhood); err != nil {
		return nil, fmt.Errorf("failed to parse log-line neighborhood: %w", err)
	}
	return &neighborhood, nil
}
