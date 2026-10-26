package importer

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The importer skips decoding a line when a look at its text proves that the
// decode cannot find what it is for. These checks are false only when the
// text certainly holds no such string, never for a line that encoding/json
// would read differently.

// mayHoldJSONString reports whether text, a JSON document, can hold a string
// whose decoded value is value, which is ASCII without quotes, backslashes or
// slashes. Such a string is written as value itself, or with some of its
// characters as \u escapes.
func mayHoldJSONString(text, value string) bool {
	return strings.Contains(text, value) || hasUnicodeEscapeOf(text, func(r rune) bool {
		return r < utf8.RuneSelf && strings.IndexByte(value, byte(r)) >= 0
	})
}

// mayHoldJSONKey reports whether text, a JSON document, can hold an object
// key that encoding/json matches to the struct field key, which is lower-case
// ASCII without quotes, backslashes or slashes. encoding/json matches keys to
// fields ignoring case, so such a key is written as key in any ASCII case,
// with a non-ASCII letter that folds to a letter of key, or with some of its
// characters as \u escapes.
func mayHoldJSONKey(text, key string) bool {
	return containsFoldASCII(text, key) || mayHoldSpelledJSONKey(text, key)
}

// mayHoldNonStringJSONMember reports whether text, a JSON document, can hold
// an object member whose key encoding/json matches to the struct field key,
// as in mayHoldJSONKey, and whose value is neither a string nor null.
// Decoding such a member into a string field fails.
func mayHoldNonStringJSONMember(text, key string) bool {
	if mayHoldSpelledJSONKey(text, key) {
		return true
	}
	for offset := 0; ; {
		i := indexFoldASCII(text[offset:], key)
		if i < 0 {
			return false
		}
		start := offset + i
		offset = start + 1
		// A member is the key in quotes, a colon and the value, with optional
		// whitespace between them.
		if start == 0 || text[start-1] != '"' {
			continue
		}
		value, ok := strings.CutPrefix(text[start+len(key):], `"`)
		if !ok {
			continue
		}
		if value, ok = strings.CutPrefix(strings.TrimLeft(value, jsonWhitespace), ":"); !ok {
			continue
		}
		if value = strings.TrimLeft(value, jsonWhitespace); value != "" && value[0] != '"' && value[0] != 'n' {
			return true
		}
	}
}

// jsonWhitespace holds the characters JSON allows between tokens.
const jsonWhitespace = " \t\n\r"

// mayHoldSpelledJSONKey reports whether text can hold an object key that
// encoding/json matches to key but that is not key in some ASCII case: one
// with a non-ASCII letter that folds to a letter of key, or with some of its
// characters as \u escapes.
func mayHoldSpelledJSONKey(text, key string) bool {
	for i := 0; i < len(key); i++ {
		if r, ok := asciiLetterFolds[key[i]]; ok && strings.ContainsRune(text, r) {
			return true
		}
	}
	return hasUnicodeEscapeOf(text, func(r rune) bool {
		for i := 0; i < len(key); i++ {
			if fold, ok := asciiLetterFolds[key[i]]; r == rune(key[i]) || r == unicode.ToUpper(rune(key[i])) || (ok && r == fold) {
				return true
			}
		}
		return false
	})
}

// indexFoldASCII returns the index of the first occurrence of key, which is
// lower-case ASCII, in text, ignoring the case of ASCII letters, or -1.
func indexFoldASCII(text, key string) int {
	firstLetters := key[:1] + strings.ToUpper(key[:1])
	for offset := 0; ; {
		i := strings.IndexAny(text[offset:], firstLetters)
		if i < 0 || len(text)-offset-i < len(key) {
			return -1
		}
		if equalFoldASCII(text[offset+i:offset+i+len(key)], key) {
			return offset + i
		}
		offset += i + 1
	}
}

// asciiLetterFolds holds, by the lower-case ASCII letter they fold to, the
// only non-ASCII runes whose Unicode case folding (unicode.SimpleFold, which
// encoding/json uses to match keys) reaches an ASCII letter.
var asciiLetterFolds = map[byte]rune{'k': 'K', 's': 'ſ'}

// containsFoldASCII reports whether text contains key, which is lower-case
// ASCII, ignoring the case of ASCII letters.
func containsFoldASCII(text, key string) bool {
	if strings.Contains(text, key) {
		return true
	}
	first := key[0]
	upper := byte(unicode.ToUpper(rune(first)))
	return containsFoldASCIIFrom(text, key, first) || upper != first && containsFoldASCIIFrom(text, key, upper)
}

// containsFoldASCIIFrom reports whether text holds key, ignoring the case of
// ASCII letters, at an occurrence of first.
func containsFoldASCIIFrom(text, key string, first byte) bool {
	for {
		i := strings.IndexByte(text, first)
		if i < 0 || len(text)-i < len(key) {
			return false
		}
		if equalFoldASCII(text[i:i+len(key)], key) {
			return true
		}
		text = text[i+1:]
	}
}

func equalFoldASCII(text, key string) bool {
	for i := 0; i < len(key); i++ {
		c := text[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != key[i] {
			return false
		}
	}
	return true
}

// hasUnicodeEscapeOf reports whether text holds a \u escape of a rune for
// which match is true. It also counts an escaped backslash followed by u,
// which can only make a caller decode a line it could have skipped.
func hasUnicodeEscapeOf(text string, match func(rune) bool) bool {
	for {
		i := strings.Index(text, `\u`)
		if i < 0 {
			return false
		}
		text = text[i+2:]
		if len(text) < 4 {
			continue
		}
		if value, err := strconv.ParseUint(text[:4], 16, 32); err == nil && match(rune(value)) {
			return true
		}
	}
}
