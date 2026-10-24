package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// requestMaxScore applies an explicit result ceiling to any supporting tool.
// Score-shadow branch follow-ups get the configured child ceiling by default,
// so a broad MCP response cannot silently reintroduce high-score seed events.
func (e *Engine) requestMaxScore(request llm.ToolRequest, todo *TodoItem) (int, bool) {
	if request.Arguments == nil {
		request.Arguments = make(map[string]interface{})
	}
	_, requested := request.Arguments["max_score"]
	if !requested {
		policy := e.scoreShadowPolicy()
		if policy == nil || todo == nil || strings.TrimSpace(todo.SeedEventID) == "" {
			return 0, false
		}
		request.Arguments["max_score"] = policy.ChildMaxScore
	}
	maxScore := max(0, min(100, toolIntArgument(request, "max_score", 100)))
	request.Arguments["max_score"] = maxScore
	return maxScore, true
}

func filterEventsByMaxScore(events []mcpclient.Event, maxScore int) []mcpclient.Event {
	filtered := events[:0]
	for _, event := range events {
		if event.Score <= float64(maxScore) {
			filtered = append(filtered, event)
		}
	}
	return filtered
}

// searchEventsParams builds the parameters of a normalized search_events
// request for todo. Score-shadow branch todos default to the child score
// ceiling and include untimed evidence. Queue-time validation and execution
// share it, so a queued search cannot fail on its own arguments.
func (e *Engine) searchEventsParams(request llm.ToolRequest, todo *TodoItem) (mcpclient.SearchParams, error) {
	searchQuery := toolStringArgument(request, "query", "")
	if searchQuery == "" {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events requires a non-empty query")
	}
	minScore := max(0, min(100, toolIntArgument(request, "min_score", 0)))
	maxScore := toolIntArgument(request, "max_score", 100)
	includeUntimed := toolBoolArgument(request, "include_untimed", false)
	sortBy := strings.ToLower(toolStringArgument(request, "sort_by", "timestamp"))
	if sortBy != "timestamp" && sortBy != "score" && sortBy != "observation" {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events sort_by must be timestamp, score, or observation")
	}
	_, maxScoreRequested := request.Arguments["max_score"]
	if policy := e.scoreShadowPolicy(); policy != nil && todo != nil && todo.SeedEventID != "" {
		if !maxScoreRequested {
			maxScore = policy.ChildMaxScore
			maxScoreRequested = true
		}
		if _, requested := request.Arguments["include_untimed"]; !requested {
			includeUntimed = true
		}
	}
	maxScore = max(0, min(100, maxScore))
	if maxScoreRequested && maxScore < minScore {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events max_score %d is below min_score %d", maxScore, minScore)
	}
	params := mcpclient.SearchParams{
		Query:          searchQuery,
		MinScore:       minScore,
		IncludeUntimed: includeUntimed,
		ObjectType:     toolStringArgument(request, "object_type", ""),
		TimeFrom:       toolStringArgument(request, "from", ""),
		TimeTo:         toolStringArgument(request, "to", ""),
		SortBy:         sortBy,
		SortDescending: toolBoolArgument(request, "sort_descending", false),
		Limit:          boundedToolLimit(request, 50),
	}
	if maxScoreRequested {
		params.MaxScore = &maxScore
	}
	return params, nil
}

// checkToolRequest reports why a normalized request cannot run for todo. The
// check is deterministic, so a request that fails it is rejected when it is
// proposed and skipped when it is run, never retried.
func (e *Engine) checkToolRequest(request llm.ToolRequest, todo *TodoItem) error {
	if request.Tool == "search_events" {
		_, err := e.searchEventsParams(request, todo)
		return err
	}
	return nil
}

// toolResult is what one executed tool request produced. A failed request
// still reports the events it received.
type toolResult struct {
	Events []mcpclient.Event
	// MCPCalls is the number of MCP requests the tool made.
	MCPCalls int
	// SeedQuery marks high-score seed results: executeQuery clusters and
	// stratifies them and queues each as the root of its own branch.
	SeedQuery bool
}

// executeToolRequest runs a normalized, allow-listed request for todo.
func (e *Engine) executeToolRequest(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	switch request.Tool {
	case "get_high_score_events":
		return e.executeGetHighScoreEvents(ctx, request, todo)
	case "search_events":
		return e.executeSearchEvents(ctx, request, todo)
	case "get_event":
		return e.executeGetEvent(ctx, request)
	case "get_events_around_time":
		return e.executeGetEventsAroundTime(ctx, request, todo)
	case "find_related_events":
		return e.executeFindRelatedEvents(ctx, request, todo)
	case "get_log_line_neighborhood":
		return e.executeGetLogLineNeighborhood(ctx, request, todo)
	case "get_case_info":
		return e.executeGetCaseInfo(ctx)
	default:
		return toolResult{}, fmt.Errorf("tool %q is not allow-listed", request.Tool)
	}
}

func (e *Engine) executeGetHighScoreEvents(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	minScore := toolIntArgument(request, "min_score", 70)
	if policy := e.scoreShadowPolicy(); policy != nil && (todo == nil || todo.Source == "mission") {
		minScore = policy.SeedMinScore
	}
	minScore = max(0, min(100, minScore))
	// Seeds are retrieved in pages of defaultHighScorePageSize up to
	// highScoreSeedCap whatever the request's limit, which the tool accepts but
	// does not apply (docs/agents/scenarios.md).
	pageSize := defaultHighScorePageSize
	e.debugLog("Calling paginated MCP high-score query (min_score=%d, page_size=%d, cap=%d)", minScore, pageSize, highScoreSeedCap)
	result, err := e.getHighScoreSeeds(ctx, minScore, pageSize)
	if result == nil {
		return toolResult{MCPCalls: 1, SeedQuery: true}, err
	}
	if result.HasMore {
		e.thinkingLog.AddWithContext(PhaseQuerying,
			fmt.Sprintf("Seed retrieval capped at %d events", len(result.Events)),
			fmt.Sprintf("Additional score >= %d candidates exist beyond the safe %d-event cap", minScore, highScoreSeedCap), "", todo.ID)
	}
	return toolResult{Events: result.Events, MCPCalls: max(1, result.Pages), SeedQuery: true}, err
}

func (e *Engine) executeSearchEvents(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	params, err := e.searchEventsParams(request, todo)
	if err != nil {
		return toolResult{}, err
	}
	e.debugLog("Calling MCP SearchEvents (query='%s', object_type='%s', limit=%d)", params.Query, params.ObjectType, params.Limit)
	events, err := e.mcpClient.SearchEvents(ctx, params)
	if params.MaxScore != nil {
		events = filterEventsByMaxScore(events, *params.MaxScore)
	}
	return toolResult{Events: events, MCPCalls: 1}, err
}

func (e *Engine) executeGetEvent(ctx context.Context, request llm.ToolRequest) (toolResult, error) {
	event, err := e.mcpClient.GetEvent(ctx, toolStringArgument(request, "event_id", ""))
	if event == nil {
		return toolResult{MCPCalls: 1}, err
	}
	return toolResult{Events: []mcpclient.Event{*event}, MCPCalls: 1}, err
}

func (e *Engine) executeGetEventsAroundTime(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	eventID := toolStringArgument(request, "event_id", "")
	window := max(1, min(60, toolIntArgument(request, "window_minutes", 5)))
	limit := boundedToolLimit(request, 50)
	events, err := e.getTemporalContext(ctx, eventID, window, limit)
	return toolResult{Events: e.applyRequestMaxScore(request, todo, events), MCPCalls: 1}, err
}

func (e *Engine) executeFindRelatedEvents(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	eventID := toolStringArgument(request, "event_id", "")
	timeWindowMinutes := max(1, min(60, toolIntArgument(request, "time_window_minutes", 60)))
	limit := boundedToolLimit(request, 50)
	var events []mcpclient.Event
	var err error
	if client, ok := e.mcpClient.(windowedRelatedClient); ok {
		events, err = client.FindRelatedEventsWithWindow(ctx, eventID, timeWindowMinutes, limit)
	} else {
		// Compatibility for older clients and test doubles. They cannot express
		// arbitrary windows, so only the historical 60-minute behavior is exact.
		events, err = e.mcpClient.FindRelatedEvents(ctx, eventID, "time", limit)
	}
	return toolResult{Events: e.applyRequestMaxScore(request, todo, events), MCPCalls: 1}, err
}

func (e *Engine) executeGetLogLineNeighborhood(ctx context.Context, request llm.ToolRequest, todo *TodoItem) (toolResult, error) {
	client, ok := e.mcpClient.(logLineNeighborhoodClient)
	if !ok {
		return toolResult{}, fmt.Errorf("get_log_line_neighborhood is unavailable from this MCP client")
	}
	radius := max(1, min(100, toolIntArgument(request, "radius", 10)))
	result, err := client.GetLogLineNeighborhood(ctx, toolStringArgument(request, "event_id", ""), radius, boundedToolLimit(request, 50))
	if result == nil {
		return toolResult{MCPCalls: 1}, err
	}
	return toolResult{Events: e.applyRequestMaxScore(request, todo, result.Events), MCPCalls: 1}, err
}

func (e *Engine) executeGetCaseInfo(ctx context.Context) (toolResult, error) {
	client, ok := e.mcpClient.(caseInfoClient)
	if !ok {
		return toolResult{}, fmt.Errorf("get_case_info is unavailable from this MCP client")
	}
	_, err := client.GetCaseInfo(ctx)
	return toolResult{MCPCalls: 1}, err
}

// applyRequestMaxScore drops the events above the request's score ceiling,
// if it has one (see requestMaxScore).
func (e *Engine) applyRequestMaxScore(request llm.ToolRequest, todo *TodoItem, events []mcpclient.Event) []mcpclient.Event {
	if maxScore, requested := e.requestMaxScore(request, todo); requested {
		return filterEventsByMaxScore(events, maxScore)
	}
	return events
}

func (e *Engine) getHighScoreSeeds(ctx context.Context, minScore, pageSize int) (*mcpclient.HighScoreEventsResult, error) {
	if client, ok := e.mcpClient.(paginatedHighScoreClient); ok {
		return client.GetHighScoreEventsUpTo(ctx, minScore, pageSize, highScoreSeedCap)
	}

	// Test doubles and older clients still get the safe single-call behavior.
	events, err := e.mcpClient.GetHighScoreEvents(ctx, minScore, highScoreSeedCap)
	if err != nil {
		return nil, err
	}
	return &mcpclient.HighScoreEventsResult{
		Events:  events,
		HasMore: len(events) >= highScoreSeedCap,
		Pages:   1,
	}, nil
}
