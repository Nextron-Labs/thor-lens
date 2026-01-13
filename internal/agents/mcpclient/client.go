package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"
)

// Client is an MCP client that communicates with THOR Lens MCP server
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient creates a new MCP client
func NewClient(serverURL string) *Client {
	// Normalize URL - remove /sse suffix if present since we use HTTP transport
	baseURL := serverURL
	if len(baseURL) > 4 && baseURL[len(baseURL)-4:] == "/sse" {
		baseURL = baseURL[:len(baseURL)-4]
	}
	
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// JSON-RPC 2.0 request format (required by mcp-go StreamableHTTPServer)
type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      int         `json:"id"`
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
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCP tool result format (inside jsonRPCResponse.Result)
type ToolCallResult struct {
	Content []ContentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

var requestCounter int

// CallTool calls an MCP tool and returns the response using JSON-RPC 2.0
func (c *Client) CallTool(ctx context.Context, toolName string, args map[string]interface{}) (json.RawMessage, error) {
	requestCounter++
	
	// Build JSON-RPC 2.0 request
	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      requestCounter,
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
	
	log.Debug().
		Str("url", c.baseURL).
		Str("tool", toolName).
		Interface("args", args).
		RawJSON("request", body).
		Msg("MCP CallTool request")
	
	httpReq, err := http.NewRequestWithContext(ctx, "POST", c.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		log.Error().Err(err).Str("url", c.baseURL).Msg("MCP request failed")
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	
	log.Debug().
		Int("status", resp.StatusCode).
		RawJSON("response", respBody).
		Msg("MCP CallTool response")
	
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MCP error (status %d): %s", resp.StatusCode, string(respBody))
	}
	
	// Parse JSON-RPC response
	var rpcResp jsonRPCResponse
	if err := json.Unmarshal(respBody, &rpcResp); err != nil {
		return nil, fmt.Errorf("failed to parse JSON-RPC response: %w (body: %s)", err, string(respBody))
	}
	
	// Check for JSON-RPC error
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("JSON-RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	
	// Parse the tool result from the Result field
	var toolResult ToolCallResult
	if err := json.Unmarshal(rpcResp.Result, &toolResult); err != nil {
		// Maybe Result is directly the data we want
		log.Debug().RawJSON("result", rpcResp.Result).Msg("Could not parse as ToolCallResult, returning raw")
		return rpcResp.Result, nil
	}
	
	if toolResult.IsError {
		if len(toolResult.Content) > 0 {
			return nil, fmt.Errorf("tool error: %s", toolResult.Content[0].Text)
		}
		return nil, fmt.Errorf("tool error: unknown")
	}
	
	// Extract text content from tool result
	if len(toolResult.Content) > 0 && toolResult.Content[0].Type == "text" {
		log.Debug().
			Str("tool", toolName).
			Int("content_len", len(toolResult.Content[0].Text)).
			Msg("MCP tool returned text content")
		return json.RawMessage(toolResult.Content[0].Text), nil
	}
	
	// Return raw result if we can't parse it
	return rpcResp.Result, nil
}

// SearchEvents searches for events matching the given criteria
func (c *Client) SearchEvents(ctx context.Context, params SearchParams) ([]Event, error) {
	args := make(map[string]interface{})
	
	if params.Query != "" {
		args["query"] = params.Query
	}
	if params.MinScore > 0 {
		args["min_score"] = params.MinScore
	}
	if params.ObjectType != "" {
		args["object_type"] = params.ObjectType
	}
	if params.TimeFrom != "" {
		args["time_from"] = params.TimeFrom
	}
	if params.TimeTo != "" {
		args["time_to"] = params.TimeTo
	}
	if params.Limit > 0 {
		args["limit"] = params.Limit
	}
	
	result, err := c.CallTool(ctx, "search_events", args)
	if err != nil {
		return nil, err
	}
	
	var response struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		// Try as direct array
		var events []Event
		if err2 := json.Unmarshal(result, &events); err2 != nil {
			return nil, fmt.Errorf("failed to parse events: %w", err)
		}
		return events, nil
	}
	
	return response.Events, nil
}

// GetHighScoreEvents gets events with score above threshold
func (c *Client) GetHighScoreEvents(ctx context.Context, minScore, limit int) ([]Event, error) {
	args := map[string]interface{}{
		"min_score": minScore,
		"limit":     limit,
	}
	
	result, err := c.CallTool(ctx, "get_high_score_events", args)
	if err != nil {
		return nil, err
	}
	
	var response struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		var events []Event
		if err2 := json.Unmarshal(result, &events); err2 != nil {
			return nil, fmt.Errorf("failed to parse events: %w", err)
		}
		return events, nil
	}
	
	return response.Events, nil
}

// GetEvent gets a single event by ID
func (c *Client) GetEvent(ctx context.Context, eventID string) (*Event, error) {
	args := map[string]interface{}{
		"event_id": eventID,
	}
	
	result, err := c.CallTool(ctx, "get_event", args)
	if err != nil {
		return nil, err
	}
	
	var event Event
	if err := json.Unmarshal(result, &event); err != nil {
		return nil, fmt.Errorf("failed to parse event: %w", err)
	}
	
	return &event, nil
}

// GetEventsAroundTime gets events around a specific event's timestamp
func (c *Client) GetEventsAroundTime(ctx context.Context, eventID string, windowMins int) ([]Event, error) {
	args := map[string]interface{}{
		"event_id":     eventID,
		"window_mins":  windowMins,
	}
	
	result, err := c.CallTool(ctx, "get_events_around_time", args)
	if err != nil {
		return nil, err
	}
	
	var response struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		var events []Event
		if err2 := json.Unmarshal(result, &events); err2 != nil {
			return nil, fmt.Errorf("failed to parse events: %w", err)
		}
		return events, nil
	}
	
	return response.Events, nil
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
	
	_, err := c.CallTool(ctx, "add_tag", args)
	return err
}

// AddComment adds a comment to an event
func (c *Client) AddComment(ctx context.Context, eventID, comment string) error {
	args := map[string]interface{}{
		"event_id": eventID,
		"comment":  comment,
	}
	
	_, err := c.CallTool(ctx, "add_comment", args)
	return err
}

// SetBookmark sets a bookmark on an event
func (c *Client) SetBookmark(ctx context.Context, eventID string, bookmarked bool) error {
	args := map[string]interface{}{
		"event_id":   eventID,
		"bookmarked": bookmarked,
	}
	
	_, err := c.CallTool(ctx, "set_bookmark", args)
	return err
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

// FindRelatedEvents finds events related to a given event
func (c *Client) FindRelatedEvents(ctx context.Context, eventID string, method string, limit int) ([]Event, error) {
	args := map[string]interface{}{
		"event_id": eventID,
		"method":   method,
		"limit":    limit,
	}
	
	result, err := c.CallTool(ctx, "find_related_events", args)
	if err != nil {
		return nil, err
	}
	
	var response struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		var events []Event
		if err2 := json.Unmarshal(result, &events); err2 != nil {
			return nil, fmt.Errorf("failed to parse events: %w", err)
		}
		return events, nil
	}
	
	return response.Events, nil
}
