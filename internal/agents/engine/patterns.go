package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PatternTracker detects and tracks repetitive patterns to avoid redundant work
type PatternTracker struct {
	patterns  map[string]*PatternInfo
	threshold int // Skip after N occurrences
	mu        sync.RWMutex
}

// PatternInfo holds information about a detected pattern
type PatternInfo struct {
	Key         string    `json:"key"`
	Description string    `json:"description"`
	Count       int       `json:"count"`
	FirstSeen   string    `json:"first_seen"` // First event ID
	LastSeen    string    `json:"last_seen"`  // Most recent event ID
	EventIDs    []string  `json:"event_ids"`  // All event IDs (limited)
	SkipReason  string    `json:"skip_reason"`
	FirstSeenAt time.Time `json:"first_seen_at"`
}

// Event represents a forensic event (simplified for pattern detection)
type Event struct {
	EventID    string                 `json:"event_id"`
	ObjectType string                 `json:"object_type"`
	TimeKind   string                 `json:"time_kind"`
	Title      string                 `json:"title"`
	Entity     string                 `json:"entity"`
	Score      float64                `json:"score"`
	Timestamp  time.Time              `json:"ts"`
	Tags       []string               `json:"tags,omitempty"`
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
			Key:         key,
			Description: pt.generatePatternDescription(event),
			Count:       1,
			FirstSeen:   event.EventID,
			LastSeen:    event.EventID,
			EventIDs:    []string{event.EventID},
			FirstSeenAt: time.Now(),
		}
		return false, ""
	}

	// Update existing pattern
	info.Count++
	info.LastSeen = event.EventID
	if len(info.EventIDs) < 100 { // Limit stored event IDs
		info.EventIDs = append(info.EventIDs, event.EventID)
	}

	// Check if we should skip
	if info.Count > pt.threshold {
		info.SkipReason = fmt.Sprintf(
			"Pattern seen %d times (threshold: %d). First analyzed in event %s.",
			info.Count, pt.threshold, info.FirstSeen,
		)
		return true, info.SkipReason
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

// generatePatternDescription creates a human-readable description
func (pt *PatternTracker) generatePatternDescription(event Event) string {
	rule := pt.extractRuleSignature(event)
	path := pt.normalizePath(event.Entity)

	if rule != "" && path != "" {
		return fmt.Sprintf("%s in %s", rule, path)
	} else if rule != "" {
		return rule
	} else if path != "" {
		return fmt.Sprintf("%s activity in %s", event.ObjectType, path)
	}
	return event.ObjectType + " activity"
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

// normalizePath normalizes a file path to detect patterns
// e.g., /Users/john/Downloads/file.exe -> /Users/*/Downloads/*
func (pt *PatternTracker) normalizePath(entity string) string {
	if entity == "" {
		return ""
	}

	// Detect if it's a path
	if !strings.Contains(entity, "/") && !strings.Contains(entity, "\\") {
		return entity
	}

	// Normalize separators
	path := strings.ReplaceAll(entity, "\\", "/")

	// Get directory
	dir := filepath.Dir(path)

	// Normalize common user-specific paths
	normalizations := []struct {
		pattern string
		replace string
	}{
		{"/Users/", "/Users/*/"},
		{"/home/", "/home/*/"},
		{"C:/Users/", "C:/Users/*/"},
		{"/tmp/", "/tmp/"},
		{"/var/tmp/", "/var/tmp/"},
		{"/AppData/Local/Temp/", "/AppData/Local/Temp/"},
	}

	for _, n := range normalizations {
		if strings.Contains(dir, n.pattern) {
			// Find the part after the user directory
			idx := strings.Index(dir, n.pattern)
			if idx >= 0 {
				rest := dir[idx+len(n.pattern):]
				// Skip username (next path component)
				parts := strings.SplitN(rest, "/", 2)
				if len(parts) > 1 {
					return n.replace + parts[1] + "/*"
				}
				return n.replace + "*"
			}
		}
	}

	return dir + "/*"
}

// GetPattern returns info about a specific pattern
func (pt *PatternTracker) GetPattern(key string) *PatternInfo {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	return pt.patterns[key]
}

// GetAllPatterns returns all detected patterns
func (pt *PatternTracker) GetAllPatterns() map[string]*PatternInfo {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	result := make(map[string]*PatternInfo, len(pt.patterns))
	for k, v := range pt.patterns {
		result[k] = v
	}
	return result
}

// GetPatternsSummary returns a summary of patterns for reporting
func (pt *PatternTracker) GetPatternsSummary() []PatternInfo {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	result := make([]PatternInfo, 0, len(pt.patterns))
	for _, info := range pt.patterns {
		result = append(result, *info)
	}
	return result
}

// GetSkippedCount returns the total number of skipped events
func (pt *PatternTracker) GetSkippedCount() int {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	count := 0
	for _, info := range pt.patterns {
		if info.Count > pt.threshold {
			count += info.Count - pt.threshold
		}
	}
	return count
}

// SetThreshold updates the skip threshold
func (pt *PatternTracker) SetThreshold(threshold int) {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	pt.threshold = threshold
}

// GetThreshold returns the current skip threshold
func (pt *PatternTracker) GetThreshold() int {
	pt.mu.RLock()
	defer pt.mu.RUnlock()

	return pt.threshold
}
