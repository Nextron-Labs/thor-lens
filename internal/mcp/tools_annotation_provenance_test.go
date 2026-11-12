package mcp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The provenance fields of add_tag, add_comment, set_bookmark and
// apply_agent_annotation_bundle are bounded. Identifiers and machine-readable
// values (run_id, scenario_id, the event IDs, relation_type,
// candidate_family, severity, disposition, gate_version) take at most 128
// bytes of printable characters; relationship and reason at most 8,192
// bytes; evidence_event_ids at most 100 IDs. A value outside these limits is
// a tool error that names the argument, and nothing is written. Before, a
// multi-megabyte reason was stored, and every bounded read of the event
// failed afterwards.
func TestAnnotationProvenanceFieldsAreBounded(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	ids := func(count int) []any {
		values := make([]any, count)
		for index := range values {
			values[index] = fmt.Sprintf("%016x", index)
		}
		return values
	}
	addTag := func(tag, field string, value any) map[string]any {
		return map[string]any{"event_id": fileID, "tag": tag, "run_id": "run-1", "scenario_id": "case-review", field: value}
	}

	for _, accepted := range []struct {
		field string
		value any
	}{
		{"run_id", strings.Repeat("r", 128)},
		{"run_id", " " + strings.Repeat("r", 128) + " "},
		{"scenario_id", "Persistence review (v2)"},
		{"candidate_family", "persistence-prüfung"},
		{"seed_event_id", strings.Repeat("0", 16)},
		{"relationship", strings.Repeat("l", 8192)},
		{"reason", strings.Repeat("é", 4096)},
		{"reason", "Two lines:\nboth are kept."},
		{"evidence_event_ids", ids(100)},
	} {
		result := dispatchTool(t, handler, "add_tag", addTag("bounded", accepted.field, accepted.value))
		if result.IsError || result.RPCError != "" {
			t.Errorf("add_tag with %s of %d bytes failed: %s%s", accepted.field, len(fmt.Sprint(accepted.value)), result.Text, result.RPCError)
		}
	}

	for _, refused := range []struct {
		field string
		value any
	}{
		{"run_id", strings.Repeat("r", 129)},
		{"run_id", "run-1\nforged"},
		{"scenario_id", "case\u202ereview"},
		{"seed_event_id", "seed\x00"},
		{"parent_event_id", strings.Repeat("p", 129)},
		{"relation_type", "same\tobject"},
		{"candidate_family", strings.Repeat("ü", 65)},
		{"severity", "high\u200b"},
		{"disposition", "mali\ncious"},
		{"gate_version", strings.Repeat("v", 129)},
		{"relationship", strings.Repeat("l", 8193)},
		{"reason", strings.Repeat("x", 8193)},
		{"reason", strings.Repeat("x", 900*1024)},
		{"evidence_event_ids", ids(101)},
		{"evidence_event_ids", []any{fileID, ""}},
		{"evidence_event_ids", []any{fileID, "id\nforged"}},
		{"evidence_event_ids", []any{strings.Repeat("e", 129)}},
	} {
		result := dispatchTool(t, handler, "add_tag", addTag("refused", refused.field, refused.value))
		if !result.IsError || !strings.Contains(result.Text, refused.field) {
			t.Errorf("add_tag with %s %.40q (%d bytes) = %s, want a tool error naming %s",
				refused.field, fmt.Sprint(refused.value), len(fmt.Sprint(refused.value)), result.Text, refused.field)
		}
	}
	tags, err := handler.annotations.GetTags(fileID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range tags {
		if tag.Name == "refused" {
			t.Fatalf("a refused add_tag wrote its tag: %#v", tag)
		}
	}
}

// The other annotation tools share the provenance limits.
func TestAnnotationProvenanceLimitsApplyToEveryAnnotationTool(t *testing.T) {
	handler := newContractHandler(t)
	childID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	seedID := otherFixtureEvent(t, handler, childID)
	bundle := map[string]any{
		"event_id": childID, "tags": []any{"correlated"}, "comment": "Same source log as the seed.",
		"run_id": "run-1", "scenario_id": "score-shadow-correlation",
		"seed_event_id": seedID, "parent_event_id": seedID, "evidence_event_ids": []any{childID, seedID},
		"relationship": "same source log", "relation_type": "same_source_log", "candidate_family": "webshell",
		"severity": "high", "disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1,
	}
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"add_comment", map[string]any{"event_id": childID, "comment": "checked", "run_id": "run-1", "scenario_id": "case-review"}},
		{"set_bookmark", map[string]any{"event_id": childID, "label": "checked", "run_id": "run-1", "scenario_id": "case-review"}},
		{"apply_agent_annotation_bundle", bundle},
	} {
		for field, value := range map[string]any{
			"reason": strings.Repeat("x", 8193),
			"run_id": "run-1\r\nforged",
		} {
			args := map[string]any{"reason": "bounded"}
			for name, argument := range call.args {
				args[name] = argument
			}
			args[field] = value
			result := dispatchTool(t, handler, call.tool, args)
			if !result.IsError || !strings.Contains(result.Text, field) {
				t.Errorf("%s with an invalid %s = %s, want a tool error naming %s", call.tool, field, result.Text, field)
			}
		}
	}
	comments, err := handler.annotations.GetComments(childID)
	if err != nil {
		t.Fatal(err)
	}
	bookmarks, err := handler.annotations.GetBookmarkedEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	tags, err := handler.annotations.GetTags(childID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 0 || len(bookmarks) != 0 || len(tags) != 0 {
		t.Fatalf("refused calls wrote comments %#v, bookmarks %#v, tags %#v; want none", comments, bookmarks, tags)
	}
}
