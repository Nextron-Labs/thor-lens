package mcp

import (
	"strings"
	"unicode"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// Agents spell one concept in several ways: cobalt-strike, cobaltstrike and
// CobaltStrike, or compromised-host and host-compromised. Each spelling is a
// tag of its own, so the Tags filter lists them apart and selecting one misses
// the events of the others. The MCP tools therefore store every tag they
// write, whatever its category, in one canonical form:
//
//   - in lower case;
//   - with its words joined by single hyphens: blanks, underscores and runs of
//     hyphens become one hyphen, and no hyphen starts or ends the tag. Dots,
//     colons and slashes stay, as in t1059.003 or case:not-relevant;
//   - with each word that agents write in more than one way in one spelling
//     (tagWordSpellings), so cobaltstrike-indicator becomes
//     cobalt-strike-indicator;
//   - without a trailing qualifier that adds nothing to what a tag already
//     says about its event (tagQualifiers), so that becomes cobalt-strike;
//   - as the preferred tag of a set of synonyms (tagSynonyms), so
//     host-compromised becomes compromised-host.
//
// The tables hold the variants that agents created in the test cases this
// rule was built from. Tags an analyst types in the web UI are stored as typed.

// tagWordSpellings maps a word, or a run of hyphen-joined words, to its one
// spelling. It matches whole words only.
var tagWordSpellings = map[string]string{
	"cobaltstrike": "cobalt-strike",
	"hack-tool":    "hacktool",
	"hktl":         "hacktool",
	"uacbypass":    "uac-bypass",
	"webshell":     "web-shell",
	"win-sx-s":     "winsxs",
	"xamp":         "xampp",
}

// tagWordSpellingWords is the most words a key of tagWordSpellings has.
const tagWordSpellingWords = 3

// tagQualifiers are trailing words that only say that the event relates to
// what the rest of the tag names, which tagging it already says. "context" is
// not one: in system-context or user-context it names an execution context.
var tagQualifiers = map[string]bool{
	"indicator":  true,
	"indicators": true,
	"linked":     true,
	"related":    true,
}

// tagSynonyms maps a whole tag to the preferred tag for the same finding.
// The -context tags are those where the word adds nothing to the tag.
var tagSynonyms = map[string]string{
	"cobalt-strike-context":       "cobalt-strike",
	"defensive-evasion":           "defense-evasion",
	"dll-hijacking":               "dll-hijack",
	"hacking-tools":               "hacktool",
	"host-compromise":             "compromised-host",
	"host-compromised":            "compromised-host",
	"post-exploitation-context":   "post-exploitation",
	"potential-persistence":       "persistence-potential",
	"remote-code-execution":       "rce",
	"system-compromise":           "compromised-system",
	"tampered-binary":             "binary-tampering",
	"tampered-driver":             "driver-tampering",
	"web-server-compromise":       "compromised-web-server",
	"web-shell-context":           "web-shell",
	"winlogon-compromise-context": "winlogon-compromise",
	"winlogon-context":            "winlogon",
}

// reuseTagHint tells agents, in the descriptions of the tools that add tags,
// how to keep the vocabulary small.
const reuseTagHint = "Call list_tags first and reuse a listed tag for the same finding rather than a new spelling. "

// canonicalTagHint also says what the stored tag is. add_tag spells the rules
// out; the other tools that add tags point to it (canonicalTagReference),
// because tools/list would repeat the rules for each of them.
const canonicalTagHint = reuseTagHint +
	"Tags are stored in canonical form: lower case, words joined by single hyphens, one spelling for a word written several ways " +
	"(CobaltStrike and cobaltstrike become cobalt-strike), no trailing -related, -linked or -indicator, " +
	"and one tag for synonyms (host-compromised becomes compromised-host)."

const canonicalTagReference = reuseTagHint + "Tags are stored in canonical form (see add_tag)."

// normalizeTagArgument checks the value of a tag argument as
// normalizeTextArgument does with storage.NormalizeTag. It returns the tag to
// store, the canonical form, and the trimmed tag that was sent.
func normalizeTagArgument(argument, value string) (tag, requested string, errResult *mcp.CallToolResult) {
	requested, errResult = normalizeTextArgument(argument, value, storage.NormalizeTag)
	if errResult != nil {
		return "", "", errResult
	}
	return canonicalTag(requested), requested, nil
}

// tagSpellings returns the stored tags that a tag argument of a tool that
// reads or removes tags matches: the tag as sent, trimmed, and its canonical
// form, so that an agent finds a tag by the spelling it sent to add_tag, and
// a tag an older version stored as sent too.
func tagSpellings(tag string) []string {
	tag = storage.TrimTag(tag)
	if canonical := canonicalTag(tag); canonical != tag {
		return []string{tag, canonical}
	}
	return []string{tag}
}

// canonicalTag returns the canonical form of a trimmed tag. A tag without
// one, made of separators only, or whose canonical form would exceed
// storage.MaxTagBytes, is returned as it is.
func canonicalTag(tag string) string {
	words := strings.FieldsFunc(strings.ToLower(tag), func(r rune) bool {
		return r == '-' || r == '_' || unicode.IsSpace(r)
	})
	words = respellTagWords(words)
	for len(words) > 1 && tagQualifiers[words[len(words)-1]] {
		words = words[:len(words)-1]
	}
	canonical := strings.Join(words, "-")
	if synonym, ok := tagSynonyms[canonical]; ok {
		canonical = synonym
	}
	if canonical == "" || len(canonical) > storage.MaxTagBytes {
		return tag
	}
	return canonical
}

// respellTagWords replaces each run of words that tagWordSpellings lists, the
// longest run first.
func respellTagWords(words []string) []string {
	respelled := make([]string, 0, len(words))
	for start := 0; start < len(words); {
		matched := false
		for length := min(tagWordSpellingWords, len(words)-start); length > 0 && !matched; length-- {
			spelling, ok := tagWordSpellings[strings.Join(words[start:start+length], "-")]
			if ok {
				respelled = append(respelled, strings.Split(spelling, "-")...)
				start += length
				matched = true
			}
		}
		if !matched {
			respelled = append(respelled, words[start])
			start++
		}
	}
	return respelled
}
