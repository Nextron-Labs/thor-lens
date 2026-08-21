package engine

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

const (
	minimumActionConfidence = 0.7
	maxInitialTodos         = 3
	maxNextStepsPerEvent    = 5
	maxTagLength            = 64
	maxCommentLength        = 2000
	agentCommentPrefix      = "[AI agent] "
)

var validAgentTag = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

func validateMissionPlan(plan *llm.MissionPlan) error {
	if plan == nil {
		return fmt.Errorf("plan is empty")
	}
	if len(plan.InitialTodos) == 0 {
		return fmt.Errorf("at least one initial query is required")
	}
	if len(plan.InitialTodos) > maxInitialTodos {
		return fmt.Errorf("initial todo count %d exceeds maximum %d", len(plan.InitialTodos), maxInitialTodos)
	}

	validTodos := make([]llm.TodoData, 0, len(plan.InitialTodos))
	rejections := make([]string, 0)
	for i, todo := range plan.InitialTodos {
		if todo.Type != "query" && todo.Type != "initial_query" {
			rejections = append(rejections, fmt.Sprintf("todo %d has unsupported type %q", i+1, todo.Type))
			continue
		}
		if strings.TrimSpace(todo.Description) == "" {
			rejections = append(rejections, fmt.Sprintf("todo %d has no description", i+1))
			continue
		}
		query := strings.ToLower(strings.TrimSpace(todo.Query))
		if query == "" {
			rejections = append(rejections, fmt.Sprintf("todo %d has no query", i+1))
			continue
		}
		if strings.ContainsAny(query, "{}") {
			rejections = append(rejections, fmt.Sprintf("todo %d contains a placeholder query %q", i+1, todo.Query))
			continue
		}
		if !isSupportedInitialQuery(query) {
			rejections = append(rejections, fmt.Sprintf("todo %d uses an unsupported query %q", i+1, todo.Query))
			continue
		}
		if todo.Priority < 1 {
			rejections = append(rejections, fmt.Sprintf("todo %d priority must be at least 1", i+1))
			continue
		}
		validTodos = append(validTodos, todo)
	}
	if len(validTodos) == 0 {
		if len(rejections) > 0 {
			return fmt.Errorf("no executable initial query remained: %s", strings.Join(rejections, "; "))
		}
		return fmt.Errorf("at least one initial query is required")
	}
	plan.InitialTodos = validTodos
	return nil
}

func isSupportedInitialQuery(query string) bool {
	return strings.HasPrefix(query, "get_high_score_events(") ||
		strings.HasPrefix(query, "search_events(")
}

func validateAnalysis(analysis *llm.Analysis) error {
	if analysis == nil {
		return fmt.Errorf("analysis is empty")
	}
	if strings.TrimSpace(analysis.Summary) == "" {
		return fmt.Errorf("summary is required")
	}
	if analysis.Confidence < 0 || analysis.Confidence > 1 {
		return fmt.Errorf("confidence %.3f is outside 0..1", analysis.Confidence)
	}
	if disposition := strings.ToLower(strings.TrimSpace(analysis.Disposition)); disposition != "" {
		switch disposition {
		case "malicious", "suspicious", "unknown", "benign", "routine", "false_positive":
		default:
			return fmt.Errorf("unsupported disposition %q", analysis.Disposition)
		}
	}
	switch strings.ToLower(analysis.Severity) {
	case "critical", "high", "medium", "low", "info":
		return nil
	default:
		return fmt.Errorf("unsupported severity %q", analysis.Severity)
	}
}

func normalizeAction(action llm.Action, analyzedEventID string) (llm.Action, error) {
	if analyzedEventID == "" {
		return llm.Action{}, fmt.Errorf("analyzed event ID is empty")
	}
	if action.EventID != "" && action.EventID != analyzedEventID {
		return llm.Action{}, fmt.Errorf("action target %q differs from analyzed event %q", action.EventID, analyzedEventID)
	}

	action.Type = strings.ToLower(strings.TrimSpace(action.Type))
	action.EventID = analyzedEventID
	switch action.Type {
	case "tag":
		value, ok := action.Value.(string)
		if !ok {
			return llm.Action{}, fmt.Errorf("tag action requires a string value")
		}
		value = strings.TrimSpace(value)
		if value == "" || len(value) > maxTagLength || !validAgentTag.MatchString(value) {
			return llm.Action{}, fmt.Errorf("tag must be 1-%d characters using letters, digits, '.', '_', ':', or '-'", maxTagLength)
		}
		action.Value = value
	case "comment":
		value, ok := action.Value.(string)
		if !ok {
			return llm.Action{}, fmt.Errorf("comment action requires a string value")
		}
		value = strings.TrimSpace(value)
		if value == "" || len(agentCommentPrefix)+len(value) > maxCommentLength {
			return llm.Action{}, fmt.Errorf("comment must be 1-%d characters", maxCommentLength)
		}
		action.Value = agentCommentPrefix + value
	case "bookmark":
		value, ok := action.Value.(bool)
		if !ok || !value {
			return llm.Action{}, fmt.Errorf("bookmark action requires boolean true")
		}
		action.Value = true
	default:
		return llm.Action{}, fmt.Errorf("unknown action type %q", action.Type)
	}
	return action, nil
}

func filterDuplicateAnnotationActions(actions []llm.Action, event *mcpclient.Event) ([]llm.Action, int) {
	if event == nil || len(actions) == 0 {
		return actions, 0
	}
	tags := make(map[string]struct{}, len(event.Tags))
	for _, tag := range event.Tags {
		if value := strings.ToLower(strings.TrimSpace(tag.Name)); value != "" {
			tags[value] = struct{}{}
		}
	}
	comments := make(map[string]struct{}, len(event.Comments))
	for _, comment := range event.Comments {
		if value := comparableComment(comment.Comment); value != "" {
			comments[value] = struct{}{}
		}
	}

	result := make([]llm.Action, 0, len(actions))
	skipped := 0
	for _, action := range actions {
		duplicate := false
		switch strings.ToLower(strings.TrimSpace(action.Type)) {
		case "tag":
			if value, ok := action.Value.(string); ok {
				_, duplicate = tags[strings.ToLower(strings.TrimSpace(value))]
			}
		case "comment":
			if value, ok := action.Value.(string); ok {
				_, duplicate = comments[comparableComment(value)]
			}
		case "bookmark":
			duplicate = event.Bookmarked
		}
		if duplicate {
			skipped++
			continue
		}
		result = append(result, action)
	}
	return result, skipped
}

func comparableComment(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), strings.ToLower(agentCommentPrefix)) {
		value = strings.TrimSpace(value[len(agentCommentPrefix):])
	}
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}
