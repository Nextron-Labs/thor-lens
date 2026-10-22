package engine

import (
	"fmt"
	"math"
	"regexp"
	"sort"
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

var (
	validAgentTag               = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	initialSearchBooleanSyntax  = regexp.MustCompile(`(?i)(^|[[:space:]])(?:OR|AND|NOT)([[:space:]]|$)`)
	initialSearchRegexCharacter = regexp.MustCompile(`\\[dDsSwWbBAZz]|\[[^]\r\n]+\]|\.(?:\+|\*)`)
)

// validateMissionPlan keeps the executable initial todos of plan, at most
// maxInitialTodos of them, and returns why each other todo was dropped. It
// fails only when no executable todo remains.
func validateMissionPlan(plan *llm.MissionPlan) ([]string, error) {
	if plan == nil {
		return nil, fmt.Errorf("plan is empty")
	}
	if len(plan.InitialTodos) == 0 {
		return nil, fmt.Errorf("at least one initial query is required")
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
		if err := validateInitialToolRequest(todo.Query); err != nil {
			rejections = append(rejections, fmt.Sprintf("todo %d has an invalid initial tool request: %v", i+1, err))
			continue
		}
		if reason, ok := initialSearchExpressionReason(todo.Query); ok {
			rejections = append(rejections, fmt.Sprintf("todo %d search_events query uses %s; search_events.query accepts exactly one literal substring, so create a separate search_events initial todo for each term (do not use |, Boolean operators, regular expressions, or wildcards)", i+1, reason))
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
			return nil, fmt.Errorf("no executable initial query remained: %s", strings.Join(rejections, "; "))
		}
		return nil, fmt.Errorf("at least one initial query is required")
	}
	if len(validTodos) > maxInitialTodos {
		// Keep the most important todos (lowest priority number); equal
		// priorities keep the model's order.
		sort.SliceStable(validTodos, func(a, b int) bool { return validTodos[a].Priority < validTodos[b].Priority })
		for _, todo := range validTodos[maxInitialTodos:] {
			rejections = append(rejections, fmt.Sprintf("todo %q (priority %d) is beyond the maximum of %d initial todos", todo.Description, todo.Priority, maxInitialTodos))
		}
		validTodos = validTodos[:maxInitialTodos]
	}
	plan.InitialTodos = validTodos
	return rejections, nil
}

func validateInitialToolRequest(query string) error {
	request, err := parseToolRequestString(query)
	if err != nil {
		return err
	}
	request, err = normalizeToolRequest(request, nil)
	if err != nil {
		return err
	}
	if request.Tool == "search_events" {
		value, exists := request.Arguments["query"]
		literal, isString := value.(string)
		if !exists || !isString || strings.TrimSpace(literal) == "" {
			return fmt.Errorf("search_events.query must contain exactly one non-empty literal substring")
		}
	}
	for name, value := range request.Arguments {
		switch name {
		case "query", "object_type", "from", "to", "sort_by":
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return fmt.Errorf("%s.%s must be a non-empty string", request.Tool, name)
			}
			if name == "sort_by" {
				sortBy := strings.ToLower(strings.TrimSpace(text))
				if sortBy != "timestamp" && sortBy != "score" && sortBy != "observation" {
					return fmt.Errorf("search_events.sort_by must be timestamp, score, or observation")
				}
			}
		case "min_score", "max_score", "limit":
			if _, ok := value.(int); !ok {
				return fmt.Errorf("%s.%s must be an integer", request.Tool, name)
			}
		case "include_untimed", "sort_descending":
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s.%s must be true or false", request.Tool, name)
			}
		}
	}
	return nil
}

// initialSearchExpressionReason rejects expression-like syntax only at the
// LLM mission-plan boundary. The search_events backend remains a literal
// substring search and may still be called directly with any literal value,
// including a pipe character.
func initialSearchExpressionReason(query string) (string, bool) {
	request, err := parseToolRequestString(query)
	if err != nil || request.Tool != "search_events" {
		return "", false
	}
	value, ok := request.Arguments["query"].(string)
	if !ok {
		return "", false
	}
	value = strings.TrimSpace(value)
	switch {
	case strings.Contains(value, "|"):
		return "the pipe character as an apparent OR operator", true
	case initialSearchBooleanSyntax.MatchString(value):
		return "Boolean operator syntax", true
	case strings.ContainsAny(value, "*?"):
		return "wildcard or regular-expression syntax", true
	case strings.HasPrefix(value, "^") || strings.HasSuffix(value, "$") || initialSearchRegexCharacter.MatchString(value):
		return "regular-expression syntax", true
	default:
		return "", false
	}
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
	if math.IsNaN(analysis.Confidence) || math.IsInf(analysis.Confidence, 0) || analysis.Confidence < 0 || analysis.Confidence > 1 {
		return fmt.Errorf("confidence %.3f is outside 0..1", analysis.Confidence)
	}
	switch analysis.Disposition {
	case "malicious", "suspicious", "benign", "unknown":
	default:
		return fmt.Errorf("unsupported verdict %q", analysis.Disposition)
	}
	switch strings.ToLower(analysis.Severity) {
	case "critical", "high", "medium", "low", "info":
		return nil
	default:
		return fmt.Errorf("unsupported severity %q", analysis.Severity)
	}
}

// normalizeAnalysisVerdict provides one transitional boundary for older model
// responses. The persisted and user-visible vocabulary is always the four
// value verdict model; legacy routine/false-positive conclusions collapse to
// benign, and a missing value fails safe as unknown.
func normalizeAnalysisVerdict(analysis *llm.Analysis) error {
	if analysis == nil {
		return fmt.Errorf("analysis is empty")
	}
	value := strings.ToLower(strings.TrimSpace(analysis.Disposition))
	switch value {
	case "malicious", "suspicious", "benign", "unknown":
		analysis.Disposition = value
	case "":
		analysis.Disposition = "unknown"
	case "routine", "false_positive", "false-positive", "false positive":
		analysis.Disposition = "benign"
	default:
		return fmt.Errorf("unsupported verdict %q", analysis.Disposition)
	}
	return nil
}

func analysisMutationAllowed(analysis *llm.Analysis) (bool, string) {
	if analysis == nil {
		return false, "analysis is empty"
	}
	if analysis.Confidence < minimumActionConfidence {
		return false, fmt.Sprintf(
			"Analysis confidence %.2f is below the %.2f mutation threshold",
			analysis.Confidence,
			minimumActionConfidence,
		)
	}
	switch strings.ToLower(strings.TrimSpace(analysis.Severity)) {
	case "medium", "high", "critical":
	default:
		return false, fmt.Sprintf("Analysis severity %q is below the required medium level", analysis.Severity)
	}
	if analysis.Disposition != "malicious" && analysis.Disposition != "suspicious" {
		return false, fmt.Sprintf("Analysis verdict %q does not permit annotations", analysis.Disposition)
	}
	return true, ""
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

// splitInvalidActions keeps the actions that normalizeAction accepts for the
// analyzed event and returns why each other action was rejected. The kept
// actions are unchanged; executeAction normalizes them again.
func splitInvalidActions(actions []llm.Action, analyzedEventID string) ([]llm.Action, []string) {
	valid := make([]llm.Action, 0, len(actions))
	var rejections []string
	for _, action := range actions {
		if _, err := normalizeAction(action, analyzedEventID); err != nil {
			rejections = append(rejections, err.Error())
			continue
		}
		valid = append(valid, action)
	}
	return valid, rejections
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
	bookmarked := event.Bookmarked

	result := make([]llm.Action, 0, len(actions))
	skipped := 0
	for _, action := range actions {
		duplicate := false
		var normalizedValue string
		switch strings.ToLower(strings.TrimSpace(action.Type)) {
		case "tag":
			if value, ok := action.Value.(string); ok {
				normalizedValue = strings.ToLower(strings.TrimSpace(value))
				_, duplicate = tags[normalizedValue]
			}
		case "comment":
			if value, ok := action.Value.(string); ok {
				normalizedValue = comparableComment(value)
				_, duplicate = comments[normalizedValue]
			}
		case "bookmark":
			duplicate = bookmarked
		}
		if duplicate {
			skipped++
			continue
		}
		result = append(result, action)
		// Accepted actions become part of the comparison set immediately so a
		// single model response cannot repeat the same mutation more than once.
		switch strings.ToLower(strings.TrimSpace(action.Type)) {
		case "tag":
			if normalizedValue != "" {
				tags[normalizedValue] = struct{}{}
			}
		case "comment":
			if normalizedValue != "" {
				comments[normalizedValue] = struct{}{}
			}
		case "bookmark":
			bookmarked = true
		}
	}
	return result, skipped
}

// limitCommentActions retains every non-comment action and at most maxComments
// comment actions, preserving their original order. Structured assessments are
// the canonical narrative, so ordinary workers never need to append several
// free-form descriptions of the same conclusion.
func limitCommentActions(actions []llm.Action, maxComments int) ([]llm.Action, int) {
	if len(actions) == 0 {
		return actions, 0
	}
	if maxComments < 0 {
		maxComments = 0
	}
	result := make([]llm.Action, 0, len(actions))
	commentsKept := 0
	suppressed := 0
	for _, action := range actions {
		if strings.EqualFold(strings.TrimSpace(action.Type), "comment") {
			if commentsKept >= maxComments {
				suppressed++
				continue
			}
			commentsKept++
		}
		result = append(result, action)
	}
	return result, suppressed
}

func comparableComment(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), strings.ToLower(agentCommentPrefix)) {
		value = strings.TrimSpace(value[len(agentCommentPrefix):])
	}
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}
