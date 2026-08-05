package engine

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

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

	prioritized := prioritizeContextEvents(event, contextEvents)
	if policy := e.scoreShadowPolicy(); policy != nil {
		prioritized = stratifyScoreShadowContext(prioritized, maxEvents, float64(policy.ChildMaxScore))
	}
	contextData := make([]llm.EventData, 0, min(len(prioritized), maxEvents))
	for i := range prioritized {
		if len(contextData) >= maxEvents {
			break
		}
		candidate := e.prepareEventData(&prioritized[i])
		size := encodedSize(candidate)
		if used+size > maxBytes {
			// One unusually large event must not hide all later evidence.
			continue
		}
		contextData = append(contextData, candidate)
		used += size
	}
	return primary, contextData
}

// ensureLineageEvidence reserves existing context capacity for the exact root
// seed and immediate parent of a score-shadow child. Their IDs alone are not
// enough for the model to compare concrete commands, paths, users, and other
// pivots, and re-fetching them wastes a follow-up call. Required lineage rows
// are moved to the front without increasing the configured event/token caps.
func (e *Engine) ensureLineageEvidence(primary llm.EventData, context []llm.EventData, todo *TodoItem) []llm.EventData {
	if e.scoreShadowPolicy() == nil || todo == nil {
		return context
	}

	requiredIDs := make([]string, 0, 2)
	seenIDs := map[string]struct{}{primary.EventID: {}}
	for _, eventID := range []string{todo.SeedEventID, todo.ParentEventID} {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			continue
		}
		if _, seen := seenIDs[eventID]; seen {
			continue
		}
		seenIDs[eventID] = struct{}{}
		requiredIDs = append(requiredIDs, eventID)
	}
	if len(requiredIDs) == 0 {
		return context
	}

	existing := make(map[string]llm.EventData, len(context))
	for _, candidate := range context {
		if candidate.EventID != "" {
			existing[candidate.EventID] = candidate
		}
	}
	type evidenceCandidate struct {
		data     llm.EventData
		required bool
	}
	candidates := make([]evidenceCandidate, 0, len(context)+len(requiredIDs))
	added := map[string]struct{}{primary.EventID: {}}
	for _, eventID := range requiredIDs {
		candidate, ok := existing[eventID]
		if !ok {
			cached, cachedOK := e.eventCache[eventID]
			if !cachedOK {
				continue
			}
			candidate = e.prepareEventData(&cached)
		}
		candidates = append(candidates, evidenceCandidate{data: candidate, required: true})
		added[eventID] = struct{}{}
	}
	for _, candidate := range context {
		if _, seen := added[candidate.EventID]; seen {
			continue
		}
		added[candidate.EventID] = struct{}{}
		candidates = append(candidates, evidenceCandidate{data: candidate})
	}

	maxEvents, maxBytes := e.evidenceLimits()
	used := encodedSize(primary)
	result := make([]llm.EventData, 0, min(maxEvents, len(candidates)))
	for _, candidate := range candidates {
		if len(result) >= maxEvents {
			break
		}
		data := candidate.data
		size := encodedSize(data)
		if used+size > maxBytes && candidate.required {
			// Preserve the identifying lineage fields when one unusually rich
			// event would otherwise displace the lineage entirely.
			data.Details = nil
			data.Reasons = nil
			data.References = nil
			size = encodedSize(data)
		}
		if used+size > maxBytes {
			continue
		}
		result = append(result, data)
		used += size
	}
	return result
}

// stratifyScoreShadowContext reserves a bounded portion of the existing event
// budget for score-shadow candidates. It does not increase the raw candidate,
// event, or token limits; it prevents a dense set of higher-score neighbors
// from crowding all low-score evidence out of the model input.
func stratifyScoreShadowContext(ranked []mcpclient.Event, maxEvents int, childMaxScore float64) []mcpclient.Event {
	if len(ranked) == 0 || maxEvents <= 0 {
		return ranked
	}
	low := make([]mcpclient.Event, 0, len(ranked))
	other := make([]mcpclient.Event, 0, len(ranked))
	for _, event := range ranked {
		if event.Score >= 0 && event.Score <= childMaxScore {
			low = append(low, event)
		} else {
			other = append(other, event)
		}
	}
	if len(low) == 0 || len(other) == 0 {
		return ranked
	}

	lowReserve := max(1, maxEvents/2)
	lowReserve = min(lowReserve, len(low))
	result := make([]mcpclient.Event, 0, len(ranked))
	result = append(result, low[:lowReserve]...)
	result = append(result, other...)
	result = append(result, low[lowReserve:]...)
	return result
}

// prioritizeContextEvents de-duplicates and ranks evidence before the LLM cap
// is applied. Strongly linked and high-score events are preferred, temporal
// sides are interleaved, and one representative of each finding group is shown
// before repetitive members of an already represented group.
func prioritizeContextEvents(primary *mcpclient.Event, events []mcpclient.Event) []mcpclient.Event {
	if primary == nil || len(events) == 0 {
		return nil
	}

	deduped := make([]mcpclient.Event, 0, len(events))
	seenIDs := make(map[string]struct{}, len(events))
	for _, event := range events {
		if event.EventID == "" || event.EventID == primary.EventID {
			continue
		}
		if _, exists := seenIDs[event.EventID]; exists {
			continue
		}
		seenIDs[event.EventID] = struct{}{}
		deduped = append(deduped, event)
	}

	ranks := make(map[string]contextEventRank, len(deduped))
	primaryRefs := eventReferenceSet(primary)
	for i := range deduped {
		ranks[deduped[i].EventID] = buildContextEventRank(primary, &deduped[i], primaryRefs)
	}
	less := func(left, right *mcpclient.Event) bool {
		return contextRankLess(ranks[left.EventID], ranks[right.EventID])
	}
	sort.SliceStable(deduped, func(i, j int) bool { return less(&deduped[i], &deduped[j]) })

	groups := make(map[string]bool, len(deduped))
	representatives := make([]mcpclient.Event, 0, len(deduped))
	duplicates := make([]mcpclient.Event, 0)
	for _, event := range deduped {
		key := eventGroupKey(event)
		if groups[key] {
			duplicates = append(duplicates, event)
			continue
		}
		groups[key] = true
		representatives = append(representatives, event)
	}

	result := interleaveTemporalSides(primary, representatives, less)
	result = append(result, interleaveTemporalSides(primary, duplicates, less)...)
	return result
}

type contextEventRank struct {
	linkStrength int
	highSignal   bool
	distance     time.Duration
	score        float64
	eventID      string
}

func buildContextEventRank(primary, candidate *mcpclient.Event, primaryRefs map[string]struct{}) contextEventRank {
	return contextEventRank{
		linkStrength: contextLinkStrengthWithRefs(primary, candidate, primaryRefs, eventReferenceSet(candidate)),
		highSignal:   candidate.Score >= 70,
		distance:     contextTimeDistance(primary, candidate),
		score:        candidate.Score,
		eventID:      candidate.EventID,
	}
}

func contextRankLess(left, right contextEventRank) bool {
	if left.linkStrength != right.linkStrength {
		return left.linkStrength > right.linkStrength
	}
	if left.highSignal != right.highSignal {
		return left.highSignal
	}
	if left.distance != right.distance {
		return left.distance < right.distance
	}
	if left.score != right.score {
		return left.score > right.score
	}
	return left.eventID < right.eventID
}

func interleaveTemporalSides(primary *mcpclient.Event, ranked []mcpclient.Event, less func(*mcpclient.Event, *mcpclient.Event) bool) []mcpclient.Event {
	if len(ranked) < 2 || primary.Timestamp.IsZero() || primary.TimeKind == "UNTIMED" || primary.TsPrecision == "none" {
		return ranked
	}

	before := make([]mcpclient.Event, 0, len(ranked)/2)
	after := make([]mcpclient.Event, 0, len(ranked)/2)
	neutral := make([]mcpclient.Event, 0)
	for _, event := range ranked {
		if event.Timestamp.IsZero() || event.TimeKind == "UNTIMED" || event.TsPrecision == "none" || event.Timestamp.Equal(primary.Timestamp) {
			neutral = append(neutral, event)
		} else if event.Timestamp.Before(primary.Timestamp) {
			before = append(before, event)
		} else {
			after = append(after, event)
		}
	}

	result := make([]mcpclient.Event, 0, len(ranked))
	beforeIndex, afterIndex, neutralIndex := 0, 0, 0
	beforeCount, afterCount := 0, 0
	for len(result) < len(ranked) {
		// Keep both temporal sides visible when both are available. Directly
		// linked evidence can still jump the alternation below.
		if beforeIndex < len(before) && afterIndex < len(after) {
			if beforeCount > afterCount {
				result = append(result, after[afterIndex])
				afterIndex++
				afterCount++
				continue
			}
			if afterCount > beforeCount {
				result = append(result, before[beforeIndex])
				beforeIndex++
				beforeCount++
				continue
			}
		}

		choice := 0 // 1=before, 2=after, 3=neutral
		var best *mcpclient.Event
		if beforeIndex < len(before) {
			best = &before[beforeIndex]
			choice = 1
		}
		if afterIndex < len(after) && (best == nil || less(&after[afterIndex], best)) {
			best = &after[afterIndex]
			choice = 2
		}
		if neutralIndex < len(neutral) && (best == nil || less(&neutral[neutralIndex], best)) {
			choice = 3
		}
		switch choice {
		case 1:
			result = append(result, before[beforeIndex])
			beforeIndex++
			beforeCount++
		case 2:
			result = append(result, after[afterIndex])
			afterIndex++
			afterCount++
		case 3:
			result = append(result, neutral[neutralIndex])
			neutralIndex++
		default:
			return result
		}
	}
	return result
}

func contextTimeDistance(primary, candidate *mcpclient.Event) time.Duration {
	const farAway = time.Duration(1<<63 - 1)
	if primary.Timestamp.IsZero() || candidate.Timestamp.IsZero() ||
		primary.TimeKind == "UNTIMED" || candidate.TimeKind == "UNTIMED" ||
		primary.TsPrecision == "none" || candidate.TsPrecision == "none" {
		return farAway
	}
	distance := candidate.Timestamp.Sub(primary.Timestamp)
	if distance < 0 {
		return -distance
	}
	return distance
}

func contextLinkStrength(primary, candidate *mcpclient.Event) int {
	if primary == nil || candidate == nil {
		return 0
	}
	return contextLinkStrengthWithRefs(primary, candidate, eventReferenceSet(primary), eventReferenceSet(candidate))
}

func contextLinkStrengthWithRefs(primary, candidate *mcpclient.Event, primaryRefs, candidateRefs map[string]struct{}) int {
	if candidate.Direct {
		return 7
	}
	if len(candidate.MatchTypes) > 0 {
		// A shared evidence-container target (for example Security.evtx) can
		// connect tens of thousands of unrelated records. Keep that metadata
		// visible to the model, but never rank it as a factual relationship by
		// itself or fall through to the generic shared-reference bonus below.
		if hasOnlySharedContainerMatch(candidate.MatchTypes) {
			return 0
		}
		return 6
	}
	if referencesEvent(candidateRefs, primary) || referencesEvent(primaryRefs, candidate) {
		return 5
	}
	if primary.ObjectID != "" && strings.EqualFold(primary.ObjectID, candidate.ObjectID) {
		return 4
	}
	if entitiesMatchSpecifically(primary, candidate) {
		return 3
	}
	for value := range primaryRefs {
		if _, ok := candidateRefs[value]; ok {
			return 2
		}
	}
	if primary.Hostname != "" && strings.EqualFold(primary.Hostname, candidate.Hostname) {
		return 1
	}
	return 0
}

// entitiesMatchSpecifically rejects the EventLog fallback where entity is only
// the computer name. A shared host is useful temporal context, but it is not a
// factual process, user, path, or attack-chain relationship.
func entitiesMatchSpecifically(primary, candidate *mcpclient.Event) bool {
	if primary == nil || candidate == nil {
		return false
	}
	entity := normalizeEvidenceKey(primary.Entity)
	if entity == "" || entity != normalizeEvidenceKey(candidate.Entity) {
		return false
	}
	for _, hostname := range []string{primary.Hostname, candidate.Hostname} {
		if normalizedHost := normalizeEvidenceKey(hostname); normalizedHost != "" && entity == normalizedHost {
			return false
		}
	}
	return true
}

func hasOnlySharedContainerMatch(matchTypes []string) bool {
	if len(matchTypes) == 0 {
		return false
	}
	for _, matchType := range matchTypes {
		if !strings.EqualFold(strings.TrimSpace(matchType), "shared_reference_target") {
			return false
		}
	}
	return true
}

func referencesEvent(references map[string]struct{}, event *mcpclient.Event) bool {
	for _, value := range []string{event.EventID, event.ObjectID, event.Entity} {
		if normalized := normalizeEvidenceKey(value); normalized != "" {
			if _, ok := references[normalized]; ok {
				return true
			}
		}
	}
	return false
}

func eventReferenceSet(event *mcpclient.Event) map[string]struct{} {
	result := make(map[string]struct{})
	collectReferenceStrings(parseRawJSON(event.RawReferences), result)
	return result
}

func collectReferenceStrings(value interface{}, result map[string]struct{}) {
	collectReferenceValue(value, result, true)
}

// collectReferenceValue mirrors the MCP reference contract: bare strings in
// legacy arrays and explicit target_id values are identifiers. Descriptive
// strings such as relation_name must not make unrelated events look linked.
func collectReferenceValue(value interface{}, result map[string]struct{}, acceptBareString bool) {
	switch typed := value.(type) {
	case string:
		if acceptBareString {
			if normalized := normalizeEvidenceKey(typed); len(normalized) >= 4 {
				result[normalized] = struct{}{}
			}
		}
	case []interface{}:
		for _, item := range typed {
			collectReferenceValue(item, result, acceptBareString)
		}
	case map[string]interface{}:
		for key, item := range typed {
			if strings.EqualFold(key, "target_id") {
				collectReferenceValue(item, result, true)
				continue
			}
			if nested, ok := item.([]interface{}); ok {
				collectReferenceValue(nested, result, false)
			}
		}
	}
}

func normalizeEvidenceKey(value string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(value, "\\", "/")))
}

func eventGroupKey(event mcpclient.Event) string {
	if objectID := normalizeEvidenceKey(event.ObjectID); objectID != "" {
		return "object:" + objectID
	}
	return strings.Join([]string{
		normalizeEvidenceKey(event.ObjectType),
		normalizeEvidenceKey(event.Title),
		normalizeEvidenceKey(event.Entity),
	}, "|")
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
