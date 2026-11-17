package engine

import (
	"fmt"
	"maps"
	"sort"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// annotationBudgetDivisor bounds what an event's existing annotations may
// take of the evidence budget before its own evidence is cut: a quarter.
const annotationBudgetDivisor = 4

// fitEventData cuts an event that exceeds budget step by step, the evidence
// that costs the least first and the THOR reasons last, until its encoded
// size fits:
//
//  1. existing comments beyond a quarter of the budget, the oldest agent
//     comment first and then the oldest analyst comment, so annotations are
//     budgeted before the evidence;
//  2. detail and reference values longer than 1024 bytes, and detail lists
//     longer than 20 entries;
//  3. the same at 256 bytes and 5 entries;
//  4. references beyond the first 5;
//  5. the references;
//  6. detail fields, the largest first, so the small key fields such as the
//     command, path and hashes stay longest;
//  7. reason values longer than 256 bytes;
//  8. the reasons.
//
// Each step that changed the event leaves a note in its evidence notes, which
// count against the budget too, and fitEventData returns the notes.
func fitEventData(data *llm.EventData, budget int) []string {
	if encodedSize(*data) <= budget {
		return nil
	}
	var notes []string
	note := func(text string) {
		data.EvidenceNotes = append(data.EvidenceNotes[:len(data.EvidenceNotes):len(data.EvidenceNotes)], text)
		notes = append(notes, text)
	}
	over := func() bool { return encodedSize(*data) > budget }

	if text := limitExistingComments(data.Annotations, budget/annotationBudgetDivisor); text != "" {
		note(text)
	}
	for _, limit := range []struct{ text, list int }{{1024, 20}, {256, 5}} {
		if !over() {
			return notes
		}
		var changed bool
		if data.Details != nil {
			data.Details, _ = shortenEvidence(data.Details, limit.text, limit.list, &changed).(map[string]interface{})
		}
		data.References = shortenEvidence(data.References, limit.text, maxEvidenceArray, &changed)
		if changed {
			note(fmt.Sprintf("detail and reference values: long ones cut to %d bytes, detail lists to %d entries, to fit the evidence budget", limit.text, limit.list))
		}
	}
	if references, ok := data.References.([]interface{}); ok && over() && len(references) > 6 {
		var changed bool
		data.References = shortenEvidence(references, maxEvidenceString, 5, &changed)
		note(fmt.Sprintf("references: %d of %d kept to fit the evidence budget", 5, len(references)))
	}
	if over() && data.References != nil {
		data.References = nil
		note("references: omitted to fit the evidence budget")
	}
	if over() && len(data.Details) > 0 {
		dropDetailFields(data, over)
		notes = append(notes, data.EvidenceNotes[len(data.EvidenceNotes)-1])
	}
	if over() && data.Reasons != nil {
		var changed bool
		data.Reasons = shortenEvidence(data.Reasons, 256, maxEvidenceArray, &changed)
		if changed {
			note("reasons: long values cut to 256 bytes to fit the evidence budget")
		}
	}
	if over() && data.Reasons != nil {
		data.Reasons = nil
		note("reasons: omitted, this event alone exceeds the evidence budget")
	}
	return notes
}

// limitExistingComments drops existing comments until the annotations fit
// budget and returns a note, or "" when nothing was dropped.
func limitExistingComments(annotations *llm.ExistingAnnotations, budget int) string {
	if annotations == nil || encodedSize(annotations) <= budget {
		return ""
	}
	shown := len(annotations.Comments)
	for len(annotations.Comments) > 0 && encodedSize(annotations) > budget {
		drop := 0
		for index, comment := range annotations.Comments {
			if comment.Category == "agent" {
				drop = index
				break
			}
		}
		annotations.Comments = append(annotations.Comments[:drop:drop], annotations.Comments[drop+1:]...)
		annotations.OmittedCommentCount++
	}
	if dropped := shown - len(annotations.Comments); dropped > 0 {
		return fmt.Sprintf("existing comments: %d of %d shown omitted, the oldest first, to fit the evidence budget", dropped, shown)
	}
	return ""
}

// shortenEvidence cuts the strings of value to textLimit bytes and its lists
// to listLimit entries, and sets changed when it cut anything.
func shortenEvidence(value interface{}, textLimit, listLimit int, changed *bool) interface{} {
	switch typed := value.(type) {
	case string:
		if len(typed) > textLimit+len("[TRUNCATED]") {
			*changed = true
			return truncateText(typed, textLimit)
		}
		return typed
	case []interface{}:
		limit := len(typed)
		if limit > listLimit+1 || limit == listLimit+1 && typed[listLimit] != "[TRUNCATED_ARRAY]" {
			limit = listLimit
			*changed = true
		}
		result := make([]interface{}, 0, limit+1)
		for _, item := range typed[:limit] {
			result = append(result, shortenEvidence(item, textLimit, listLimit, changed))
		}
		if limit < len(typed) {
			result = append(result, "[TRUNCATED_ARRAY]")
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			result[key] = shortenEvidence(item, textLimit, listLimit, changed)
		}
		return result
	default:
		return value
	}
}

// dropDetailFields drops detail fields, the largest first, until over
// reports that the event fits, and notes how many it dropped.
func dropDetailFields(data *llm.EventData, over func() bool) {
	details := maps.Clone(data.Details)
	keys := make([]string, 0, len(details))
	sizes := make(map[string]int, len(details))
	for key, value := range details {
		keys = append(keys, key)
		sizes[key] = encodedSize(value)
	}
	sort.Slice(keys, func(i, j int) bool {
		if sizes[keys[i]] != sizes[keys[j]] {
			return sizes[keys[i]] > sizes[keys[j]]
		}
		return keys[i] < keys[j]
	})
	data.Details = details
	notes := data.EvidenceNotes[:len(data.EvidenceNotes):len(data.EvidenceNotes)]
	for dropped, key := range keys {
		delete(details, key)
		data.EvidenceNotes = append(notes, fmt.Sprintf("details: %d of %d fields omitted, the largest first, to fit the evidence budget", dropped+1, len(keys)))
		if !over() {
			return
		}
	}
}
