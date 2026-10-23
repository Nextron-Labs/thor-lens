package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

func (e *Engine) toolRequestFromTodo(todo *TodoItem, query string) (llm.ToolRequest, error) {
	if todo != nil && todo.Metadata != nil {
		if raw, ok := todo.Metadata["tool_request"]; ok {
			switch typed := raw.(type) {
			case llm.ToolRequest:
				return typed, nil
			case *llm.ToolRequest:
				if typed != nil {
					return *typed, nil
				}
			default:
				encoded, err := json.Marshal(raw)
				if err == nil {
					var request llm.ToolRequest
					if json.Unmarshal(encoded, &request) == nil && request.Tool != "" {
						return request, nil
					}
				}
			}
			return llm.ToolRequest{}, fmt.Errorf("invalid structured tool request")
		}
	}
	if strings.TrimSpace(query) == "" {
		return llm.ToolRequest{Tool: "get_high_score_events", Arguments: map[string]interface{}{
			"min_score": 70,
			"limit":     defaultHighScorePageSize,
		}}, nil
	}
	return parseToolRequestString(query)
}

func parseToolRequestString(query string) (llm.ToolRequest, error) {
	query = strings.TrimSpace(query)
	open := strings.IndexByte(query, '(')
	close := strings.LastIndex(query, ")")
	if open <= 0 || close < open || close != len(query)-1 {
		return llm.ToolRequest{}, fmt.Errorf("unsupported query %q", query)
	}
	request := llm.ToolRequest{
		Tool:      strings.ToLower(strings.TrimSpace(query[:open])),
		Arguments: make(map[string]interface{}),
	}
	parts, err := splitQueryArguments(query[open+1 : close])
	if err != nil {
		return llm.ToolRequest{}, fmt.Errorf("invalid query %q: %w", query, err)
	}
	for _, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return llm.ToolRequest{}, fmt.Errorf("invalid query argument %q", part)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if key == "" || value == "" {
			return llm.ToolRequest{}, fmt.Errorf("invalid query argument %q", part)
		}
		if _, duplicate := request.Arguments[key]; duplicate {
			return llm.ToolRequest{}, fmt.Errorf("duplicate query argument %q", key)
		}
		if value[0] == '\'' || value[0] == '"' {
			if len(value) < 2 || value[len(value)-1] != value[0] {
				return llm.ToolRequest{}, fmt.Errorf("unbalanced quoted value for %q", key)
			}
			value = value[1 : len(value)-1]
		} else if value[len(value)-1] == '\'' || value[len(value)-1] == '"' {
			return llm.ToolRequest{}, fmt.Errorf("unbalanced quoted value for %q", key)
		}
		// Values stay text: normalizeToolRequest converts each one to the type
		// of its argument, so an unquoted all-digit event ID stays an ID.
		request.Arguments[key] = value
	}
	return request, nil
}

func splitQueryArguments(value string) ([]string, error) {
	parts := make([]string, 0)
	start := 0
	var quote byte
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\'', '"':
			if quote == 0 {
				quote = value[i]
			} else if quote == value[i] {
				quote = 0
			}
		case ',':
			if quote == 0 {
				if part := strings.TrimSpace(value[start:i]); part != "" {
					parts = append(parts, part)
				}
				start = i + 1
			}
		case '(', ')':
			if quote == 0 {
				return nil, fmt.Errorf("unexpected parenthesis")
			}
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unbalanced quote")
	}
	if part := strings.TrimSpace(value[start:]); part != "" {
		parts = append(parts, part)
	}
	return parts, nil
}

var allowedToolArguments = map[string]map[string]struct{}{
	"get_high_score_events":     {"min_score": {}, "limit": {}},
	"search_events":             {"query": {}, "min_score": {}, "max_score": {}, "include_untimed": {}, "object_type": {}, "from": {}, "to": {}, "sort_by": {}, "sort_descending": {}, "limit": {}},
	"get_event":                 {"event_id": {}},
	"get_events_around_time":    {"event_id": {}, "window_minutes": {}, "max_score": {}, "limit": {}},
	"find_related_events":       {"event_id": {}, "time_window_minutes": {}, "max_score": {}, "limit": {}},
	"get_log_line_neighborhood": {"event_id": {}, "radius": {}, "limit": {}},
	"get_case_info":             {},
}

// toolArgumentKind is the value type of an allow-listed tool argument.
type toolArgumentKind int

const (
	stringToolArgument toolArgumentKind = iota
	intToolArgument
	boolToolArgument
)

// toolArgumentKinds gives the type of every argument in allowedToolArguments.
// An argument name has the same type in every tool that accepts it.
var toolArgumentKinds = map[string]toolArgumentKind{
	"event_id": stringToolArgument, "query": stringToolArgument, "object_type": stringToolArgument,
	"from": stringToolArgument, "to": stringToolArgument, "sort_by": stringToolArgument,
	"min_score": intToolArgument, "max_score": intToolArgument, "limit": intToolArgument,
	"window_minutes": intToolArgument, "time_window_minutes": intToolArgument, "radius": intToolArgument,
	"include_untimed": boolToolArgument, "sort_descending": boolToolArgument,
}

// maxExactJSONInteger bounds the integers that a JSON number decoded into a
// float64 is known to hold exactly.
const maxExactJSONInteger = 1 << 53

// coerceToolArgument converts a parsed or JSON-decoded value to the type of
// its argument. It does not guess: a value it cannot convert exactly is an
// error, never a different value.
func coerceToolArgument(kind toolArgumentKind, value interface{}) (interface{}, error) {
	switch kind {
	case stringToolArgument:
		switch typed := value.(type) {
		case string:
			return typed, nil
		case int:
			return strconv.Itoa(typed), nil
		case float64:
			// A structured response may carry an ID as a JSON number. Keep it
			// only while the float64 still holds that exact integer.
			if typed == math.Trunc(typed) && math.Abs(typed) < maxExactJSONInteger {
				return strconv.FormatInt(int64(typed), 10), nil
			}
		}
		return nil, fmt.Errorf("must be a string")
	case intToolArgument:
		switch typed := value.(type) {
		case int:
			return typed, nil
		case float64:
			if typed == math.Trunc(typed) && math.Abs(typed) < maxExactJSONInteger {
				return int(typed), nil
			}
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
				return parsed, nil
			}
		}
		return nil, fmt.Errorf("must be an integer")
	default:
		switch typed := value.(type) {
		case bool:
			return typed, nil
		case string:
			if parsed, err := strconv.ParseBool(strings.TrimSpace(typed)); err == nil {
				return parsed, nil
			}
		}
		return nil, fmt.Errorf("must be true or false")
	}
}

func normalizeToolRequest(request llm.ToolRequest, todo *TodoItem) (llm.ToolRequest, error) {
	request.Tool = strings.ToLower(strings.TrimSpace(request.Tool))
	allowed, ok := allowedToolArguments[request.Tool]
	if !ok {
		return llm.ToolRequest{}, fmt.Errorf("tool %q is not allow-listed for agent follow-ups", request.Tool)
	}
	if request.Arguments == nil {
		request.Arguments = make(map[string]interface{})
	}
	normalized := make(map[string]interface{}, len(request.Arguments))
	for key, value := range request.Arguments {
		key = strings.ToLower(strings.TrimSpace(key))
		if _, ok := allowed[key]; !ok {
			return llm.ToolRequest{}, fmt.Errorf("argument %q is not allowed for %s", key, request.Tool)
		}
		if value == nil {
			continue // a JSON null reads as an omitted argument
		}
		coerced, err := coerceToolArgument(toolArgumentKinds[key], value)
		if err != nil {
			return llm.ToolRequest{}, fmt.Errorf("%s.%s %v", request.Tool, key, err)
		}
		normalized[key] = coerced
	}
	request.Arguments = normalized

	if toolRequiresEventID(request.Tool) && strings.TrimSpace(toolStringArgument(request, "event_id", "")) == "" {
		fallback := ""
		if todo != nil {
			fallback = todo.ParentEventID
			if fallback == "" && todo.EventID != "" {
				fallback = todo.EventID
			}
		}
		if fallback == "" {
			return llm.ToolRequest{}, fmt.Errorf("%s requires event_id", request.Tool)
		}
		request.Arguments["event_id"] = fallback
	}
	return request, nil
}

func toolRequiresEventID(tool string) bool {
	switch tool {
	case "get_event", "get_events_around_time", "find_related_events", "get_log_line_neighborhood":
		return true
	default:
		return false
	}
}

func toolStringArgument(request llm.ToolRequest, name, fallback string) string {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text != "" {
			return text
		}
	}
	return fallback
}

func toolIntArgument(request llm.ToolRequest, name string, fallback int) int {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return fallback
}

func toolBoolArgument(request llm.ToolRequest, name string, fallback bool) bool {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return fallback
}

func boundedToolLimit(request llm.ToolRequest, fallback int) int {
	limit := toolIntArgument(request, "limit", fallback)
	if limit < 1 {
		limit = fallback
	}
	return min(limit, maxFollowUpResults)
}

func looksLikeToolRequest(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	for tool := range allowedToolArguments {
		if strings.HasPrefix(value, tool+"(") {
			return true
		}
	}
	return false
}
