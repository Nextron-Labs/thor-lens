package storage

import (
	"fmt"
	"strings"
)

// Limits of the text stored with annotations and exclusion filters, in bytes
// of UTF-8 after surrounding blanks are trimmed. The web API and the MCP write
// tools apply them through the Normalize functions below, so neither stores a
// value that the other refuses.
const (
	MaxTagBytes              = 64
	MaxCommentBytes          = 10_000
	MaxBookmarkLabelBytes    = 256
	MaxSelectionNameBytes    = 128
	MaxExclusionPatternBytes = 1000
)

// InputLimitError is a value that a Normalize function refuses: a required
// value that is empty after trimming (Bytes is 0), or one longer than
// MaxBytes.
type InputLimitError struct {
	Input    string // what the value is, for example "tag"
	Bytes    int    // its length after trimming
	MaxBytes int
}

func (e *InputLimitError) Error() string {
	if e.Bytes == 0 {
		return e.Input + " is required"
	}
	return fmt.Sprintf("%s is %d bytes after trimming blanks; the limit is %d", e.Input, e.Bytes, e.MaxBytes)
}

// NormalizeTag trims a tag and requires 1 to MaxTagBytes bytes.
func NormalizeTag(tag string) (string, error) {
	return normalizeInput("tag", tag, MaxTagBytes, true)
}

// NormalizeComment trims a comment and requires 1 to MaxCommentBytes bytes.
func NormalizeComment(comment string) (string, error) {
	return normalizeInput("comment", comment, MaxCommentBytes, true)
}

// NormalizeBookmarkLabel trims a bookmark label and allows at most
// MaxBookmarkLabelBytes bytes. A bookmark may have no label.
func NormalizeBookmarkLabel(label string) (string, error) {
	return normalizeInput("bookmark label", label, MaxBookmarkLabelBytes, false)
}

// NormalizeSelectionName trims a selection name and requires 1 to
// MaxSelectionNameBytes bytes.
func NormalizeSelectionName(name string) (string, error) {
	return normalizeInput("selection name", name, MaxSelectionNameBytes, true)
}

// NormalizeExclusionPattern trims an exclusion pattern and requires 1 to
// MaxExclusionPatternBytes bytes.
func NormalizeExclusionPattern(pattern string) (string, error) {
	return normalizeInput("exclusion pattern", pattern, MaxExclusionPatternBytes, true)
}

func normalizeInput(input, value string, maxBytes int, required bool) (string, error) {
	value = strings.TrimSpace(value)
	if required && value == "" || len(value) > maxBytes {
		return "", &InputLimitError{Input: input, Bytes: len(value), MaxBytes: maxBytes}
	}
	return value, nil
}
