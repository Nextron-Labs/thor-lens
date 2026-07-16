package engine

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

const (
	defaultContextEvents  = 10
	defaultContextTokens  = 8000
	charsPerTokenEstimate = 4
	maxEvidenceString     = 4096
	maxEvidenceArray      = 100
	maxEvidenceFields     = 200
	maxEvidenceDepth      = 8
)

var (
	ipv4Pattern        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	windowsUserPattern = regexp.MustCompile(`(?i)([A-Z]:\\Users\\)[^\\\s]+`)
	unixUserPattern    = regexp.MustCompile(`(?i)(/(?:home|Users)/)[^/\s]+`)
	windowsPathPattern = regexp.MustCompile(`(?i)[A-Z]:\\[^\r\n\t"']+`)
)

func (e *Engine) buildLLMEvidence(event *mcpclient.Event, contextEvents []mcpclient.Event) (llm.EventData, []llm.EventData) {
	primary := e.prepareEventData(event)
	maxEvents, maxBytes := e.evidenceLimits()
	used := encodedSize(primary)
	if used > maxBytes {
		primary.Details = nil
		primary.Reasons = nil
		primary.References = nil
		used = encodedSize(primary)
	}

	contextData := make([]llm.EventData, 0, min(len(contextEvents), maxEvents))
	for i := range contextEvents {
		if len(contextData) >= maxEvents {
			break
		}
		if contextEvents[i].EventID == event.EventID {
			continue
		}
		candidate := e.prepareEventData(&contextEvents[i])
		size := encodedSize(candidate)
		if used+size > maxBytes {
			break
		}
		contextData = append(contextData, candidate)
		used += size
	}
	return primary, contextData
}

func (e *Engine) evidenceLimits() (int, int) {
	maxEvents := defaultContextEvents
	maxTokens := defaultContextTokens
	if e.config != nil {
		if e.config.DefaultLimits.MaxEventsPerExpansion > 0 {
			maxEvents = e.config.DefaultLimits.MaxEventsPerExpansion
		}
		if e.config.DefaultLimits.MaxContextTokens > 0 {
			maxTokens = e.config.DefaultLimits.MaxContextTokens
		}
	}
	return maxEvents, maxTokens * charsPerTokenEstimate
}

func (e *Engine) prepareEventData(event *mcpclient.Event) llm.EventData {
	timestamp := ""
	if event.TimeKind != "UNTIMED" && event.TsPrecision != "none" && !event.Timestamp.IsZero() {
		timestamp = event.Timestamp.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	tags := make([]string, 0, len(event.Tags))
	for _, tag := range event.Tags {
		if tag.Name != "" {
			tags = append(tags, tag.Name)
		}
	}
	data := llm.EventData{
		EventID:     event.EventID,
		Timestamp:   timestamp,
		TsPrecision: event.TsPrecision,
		ObjectType:  event.ObjectType,
		TimeKind:    event.TimeKind,
		Title:       event.Title,
		Entity:      event.Entity,
		Score:       event.Score,
		Hostname:    event.Hostname,
		Level:       event.Level,
		Tags:        tags,
		Details:     parseRawObject(event.RawObject),
		Reasons:     parseRawJSON(event.RawReasons),
		References:  parseRawJSON(event.RawReferences),
	}
	data.Title = truncateEvidenceText(data.Title)
	data.Entity = truncateEvidenceText(data.Entity)
	data.Hostname = truncateEvidenceText(data.Hostname)
	data.Level = truncateEvidenceText(data.Level)
	data.Details, _ = limitEvidenceValue(data.Details, 0).(map[string]interface{})
	data.Reasons = limitEvidenceValue(data.Reasons, 0)
	data.References = limitEvidenceValue(data.References, 0)
	if e.config != nil {
		redactEventData(&data, e.config.Safety.Redaction)
	}
	return data
}

func truncateEvidenceText(value string) string {
	if len(value) <= maxEvidenceString {
		return value
	}
	return value[:maxEvidenceString] + "[TRUNCATED]"
}

func parseRawJSON(raw string) interface{} {
	if raw == "" || raw == "null" {
		return nil
	}
	var result interface{}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return raw
	}
	return result
}

func limitEvidenceValue(value interface{}, depth int) interface{} {
	if depth >= maxEvidenceDepth {
		return "[TRUNCATED_DEPTH]"
	}
	switch typed := value.(type) {
	case string:
		if len(typed) > maxEvidenceString {
			return typed[:maxEvidenceString] + "[TRUNCATED]"
		}
		return typed
	case []interface{}:
		limit := min(len(typed), maxEvidenceArray)
		result := make([]interface{}, 0, limit+1)
		for i := 0; i < limit; i++ {
			result = append(result, limitEvidenceValue(typed[i], depth+1))
		}
		if len(typed) > limit {
			result = append(result, "[TRUNCATED_ARRAY]")
		}
		return result
	case map[string]interface{}:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > maxEvidenceFields {
			keys = keys[:maxEvidenceFields]
		}
		result := make(map[string]interface{}, len(keys)+1)
		for _, key := range keys {
			result[key] = limitEvidenceValue(typed[key], depth+1)
		}
		if len(typed) > len(keys) {
			result["_truncated_fields"] = len(typed) - len(keys)
		}
		return result
	default:
		return value
	}
}

func redactEventData(data *llm.EventData, cfg agentconfig.RedactionConfig) {
	hostname := data.Hostname
	if cfg.StripHostnames {
		data.Hostname = "[REDACTED_HOSTNAME]"
	}
	data.Title = redactString(data.Title, hostname, cfg)
	data.Entity = redactString(data.Entity, hostname, cfg)
	if cfg.StripPaths && looksLikePath(data.Entity) {
		data.Entity = "[REDACTED_PATH]"
	}
	data.Details, _ = redactEvidenceValue(data.Details, "", hostname, cfg).(map[string]interface{})
	data.Reasons = redactEvidenceValue(data.Reasons, "", hostname, cfg)
	data.References = redactEvidenceValue(data.References, "", hostname, cfg)
}

func redactEvidenceValue(value interface{}, key, hostname string, cfg agentconfig.RedactionConfig) interface{} {
	normalizedKey := strings.ToLower(key)
	if cfg.StripHostnames && (strings.Contains(normalizedKey, "hostname") || normalizedKey == "host" || normalizedKey == "computername") {
		return "[REDACTED_HOSTNAME]"
	}
	if cfg.StripUsernames && (strings.Contains(normalizedKey, "username") || normalizedKey == "user") {
		return "[REDACTED_USER]"
	}
	if cfg.StripPaths && (strings.Contains(normalizedKey, "path") || strings.Contains(normalizedKey, "directory")) {
		return "[REDACTED_PATH]"
	}
	switch typed := value.(type) {
	case string:
		return redactString(typed, hostname, cfg)
	case []interface{}:
		result := make([]interface{}, len(typed))
		for i := range typed {
			result[i] = redactEvidenceValue(typed[i], key, hostname, cfg)
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{}, len(typed))
		for nestedKey, nestedValue := range typed {
			result[nestedKey] = redactEvidenceValue(nestedValue, nestedKey, hostname, cfg)
		}
		return result
	default:
		return value
	}
}

func redactString(value, hostname string, cfg agentconfig.RedactionConfig) string {
	if cfg.StripHostnames && hostname != "" {
		pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(hostname))
		value = pattern.ReplaceAllString(value, "[REDACTED_HOSTNAME]")
	}
	if cfg.StripUsernames {
		value = windowsUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
		value = unixUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
	}
	if cfg.StripPaths {
		value = windowsPathPattern.ReplaceAllString(value, "[REDACTED_PATH]")
	}
	if cfg.StripIPs {
		value = ipv4Pattern.ReplaceAllString(value, "[REDACTED_IP]")
	}
	return value
}

func looksLikePath(value string) bool {
	return strings.Contains(value, "\\") || strings.HasPrefix(value, "/")
}

func encodedSize(value interface{}) int {
	data, _ := json.Marshal(value)
	return len(data)
}
