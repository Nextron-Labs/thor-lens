package storage

import (
	"errors"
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

// ErrDotOnlyTag refuses a tag made of dots only. The web route that removes a
// tag from one event takes it as a path segment, and the browser and the
// router resolve the segment . or .. before the route sees it.
var ErrDotOnlyTag = errors.New("tag must not consist only of dots")

// NormalizeTag trims a tag and requires 1 to MaxTagBytes bytes that are not
// all dots.
func NormalizeTag(tag string) (string, error) {
	tag, err := normalizeInput("tag", tag, MaxTagBytes, true)
	if err == nil && strings.Trim(tag, ".") == "" {
		return "", ErrDotOnlyTag
	}
	return tag, err
}

// TrimTag trims a tag as NormalizeTag does, without its limits. Removing a
// tag and finding events by tag compare tags in this form, the requested tag
// and the stored ones, so a tag that an older version stored with blanks or
// over the limit is still removed and found.
func TrimTag(tag string) string {
	return trimBlanks(tag)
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

// blanks are the characters that trimBlanks removes around a value: those
// that unicode.IsSpace reports. SQL compares a stored value as trimBlanks
// leaves it with trim(value, blanks).
const blanks = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// trimBlanks removes the blanks around value.
func trimBlanks(value string) string {
	return strings.TrimSpace(value)
}

func normalizeInput(input, value string, maxBytes int, required bool) (string, error) {
	value = trimBlanks(value)
	if required && value == "" || len(value) > maxBytes {
		return "", &InputLimitError{Input: input, Bytes: len(value), MaxBytes: maxBytes}
	}
	return value, nil
}
