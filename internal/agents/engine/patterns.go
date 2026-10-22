package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
)

// PatternTracker detects and tracks repetitive patterns to avoid redundant work
type PatternTracker struct {
	patterns  map[string]*PatternInfo
	threshold int // Skip after N occurrences
	mu        sync.Mutex
}

// PatternInfo holds information about a detected pattern
type PatternInfo struct {
	Count     int    `json:"count"`
	FirstSeen string `json:"first_seen"` // First event ID
}

// Event represents a forensic event (simplified for pattern detection)
type Event struct {
	EventID    string                 `json:"event_id"`
	ObjectType string                 `json:"object_type"`
	TimeKind   string                 `json:"time_kind"`
	Title      string                 `json:"title"`
	Entity     string                 `json:"entity"`
	Score      float64                `json:"score"`
	RawObject  map[string]interface{} `json:"raw_object,omitempty"`
}

// NewPatternTracker creates a new pattern tracker
func NewPatternTracker(threshold int) *PatternTracker {
	if threshold <= 0 {
		threshold = 5 // Default: skip after 5 occurrences
	}
	return &PatternTracker{
		patterns:  make(map[string]*PatternInfo),
		threshold: threshold,
	}
}

// CheckAndTrack checks if an event matches a known pattern and tracks it
// Returns (shouldSkip, reason)
func (pt *PatternTracker) CheckAndTrack(event Event) (bool, string) {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	key := pt.generatePatternKey(event)

	info, exists := pt.patterns[key]
	if !exists {
		// First occurrence of this pattern
		pt.patterns[key] = &PatternInfo{
			Count:     1,
			FirstSeen: event.EventID,
		}
		return false, ""
	}

	// Update existing pattern
	info.Count++

	// Check if we should skip
	if info.Count > pt.threshold {
		return true, fmt.Sprintf(
			"Pattern seen %d times (threshold: %d). First analyzed in event %s.",
			info.Count, pt.threshold, info.FirstSeen,
		)
	}

	return false, ""
}

// generatePatternKey creates a unique key for a pattern
// Patterns are identified by object type, rule/title signature, and exact normalized entity.
func (pt *PatternTracker) generatePatternKey(event Event) string {
	parts := []string{
		event.ObjectType,
		pt.extractRuleSignature(event),
		pt.normalizePatternEntity(event.Entity),
	}

	// Create hash for consistent key length
	combined := strings.Join(parts, "|")
	hash := sha256.Sum256([]byte(combined))
	return hex.EncodeToString(hash[:8]) // Use first 8 bytes
}

func (pt *PatternTracker) normalizePatternEntity(entity string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(entity, "\\", "/")))
}

// extractRuleSignature extracts a rule or detection name from the event
func (pt *PatternTracker) extractRuleSignature(event Event) string {
	// Try to extract rule name from title
	title := event.Title

	// Common patterns in THOR titles:
	// "Rule: SomeName matched"
	// "[SomeRule] detected"
	// "Suspicious: description"

	if strings.HasPrefix(title, "Rule:") {
		parts := strings.SplitN(title, ":", 2)
		if len(parts) > 1 {
			rule := strings.TrimSpace(parts[1])
			// Take first word or until common suffixes
			for _, suffix := range []string{" matched", " detected", " found", " in "} {
				if idx := strings.Index(rule, suffix); idx > 0 {
					return strings.TrimSpace(rule[:idx])
				}
			}
			// A bare "Rule:" title has no name; fall through to the other signatures.
			if fields := strings.Fields(rule); len(fields) > 0 {
				return fields[0]
			}
		}
	}

	// Check raw object for rule fields
	if event.RawObject != nil {
		for _, key := range []string{"rule", "rulename", "rule_name", "sigma_rule", "yara_rule"} {
			if val, ok := event.RawObject[key]; ok {
				if s, ok := val.(string); ok && s != "" {
					return s
				}
			}
		}
	}

	// Fall back to first significant words of title
	words := strings.Fields(title)
	if len(words) > 2 {
		return strings.Join(words[:2], " ")
	}
	return title
}
