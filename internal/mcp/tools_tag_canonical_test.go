package mcp

import (
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// agentTagNames returns the names of the tags an event carries in category,
// sorted.
func agentTagNames(t *testing.T, handler *Handler, eventID, category string) []string {
	t.Helper()
	tags, err := handler.annotations.GetTags(eventID)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tag := range tags {
		if tag.Category == category {
			names = append(names, tag.Name)
		}
	}
	slices.Sort(names)
	return names
}

// TestAddTagStoresTheCanonicalForm pins that add_tag stores the spelling
// variants an agent produces as one tag, and says which tag it stored when
// that is not what was sent: lower case, words joined by single hyphens, one
// spelling for a word agents write several ways, no qualifier such as
// -indicator, and one tag for synonyms. The variants come from the tags agents
// created in the local test cases. A trailing "context" is not a qualifier:
// system-context and user-context name an execution context.
func TestAddTagStoresTheCanonicalForm(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)

	for _, step := range []struct {
		sent, stored string
		added        bool
	}{
		{"cobalt-strike", "cobalt-strike", true},
		{"CobaltStrike", "cobalt-strike", false},
		{"cobaltstrike", "cobalt-strike", false},
		{" Cobalt_Strike ", "cobalt-strike", false},
		{"Cobalt  Strike", "cobalt-strike", false},
		{"cobaltstrike-indicator", "cobalt-strike", false},
		{"cobalt-strike-related", "cobalt-strike", false},
		{"cobalt-strike-context", "cobalt-strike", false},
		{"System Context", "system-context", true},
		{"user_context", "user-context", true},
		{"host-compromised", "compromised-host", true},
		{"Compromised Host", "compromised-host", false},
		{"--WebShell--", "web-shell", true},
		{"webshell-activity", "web-shell-activity", true},
		{"HKTL", "hacktool", true},
		{"hack-tool", "hacktool", false},
		{"T1059.003", "t1059.003", true},
		// Separators only: there is no canonical form, so it is kept.
		{"--", "--", true},
	} {
		want := map[string]any{"success": true, "tag": step.stored, "added": step.added}
		if requested := strings.TrimSpace(step.sent); requested != step.stored {
			want["requested_tag"] = requested
		}
		result := dispatchTool(t, handler, "add_tag", map[string]any{"event_id": fileID, "tag": step.sent})
		if result.IsError || result.RPCError != "" {
			t.Fatalf("add_tag %q failed: %s%s", step.sent, result.Text, result.RPCError)
		}
		reply := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "add_tag "+step.sent, reply, want)
		if _, present := reply["requested_tag"]; present && want["requested_tag"] == nil {
			t.Errorf("add_tag %q: reply names requested_tag %v although it stored the tag as sent", step.sent, reply["requested_tag"])
		}
		if message, _ := reply["message"].(string); want["requested_tag"] != nil && !strings.Contains(message, step.stored) {
			t.Errorf("add_tag %q: message %q does not name the stored tag %q", step.sent, message, step.stored)
		}
	}

	want := []string{"--", "cobalt-strike", "compromised-host", "hacktool", "system-context", "t1059.003", "user-context", "web-shell", "web-shell-activity"}
	if got := agentTagNames(t, handler, fileID, storage.AnnotationCategoryAgent); !slices.Equal(got, want) {
		t.Errorf("agent tags = %q, want %q", got, want)
	}

	// The canonical form does not depend on the category: an MCP client
	// writes every tag, also one it files as the analyst's.
	callAddTool(t, handler, "human category", "add_tag",
		map[string]any{"event_id": fileID, "tag": "Host Compromised", "category": "human"},
		map[string]any{"tag": "compromised-host", "requested_tag": "Host Compromised", "category": "human", "added": true})
	if got := agentTagNames(t, handler, fileID, storage.AnnotationCategoryHuman); !slices.Equal(got, []string{"compromised-host"}) {
		t.Errorf("human tags = %q, want compromised-host", got)
	}
}

// TestBulkAddTagAndBundleStoreTheCanonicalForm pins the same rule for the
// other two tools that add tags.
func TestBulkAddTagAndBundleStoreTheCanonicalForm(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)
	if err := handler.annotations.AddTag(fileID, "cobalt-strike", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	result := dispatchTool(t, handler, "bulk_add_tag", map[string]any{"event_ids": []any{fileID, otherID}, "tag": "CobaltStrike"})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("bulk_add_tag failed: %s%s", result.Text, result.RPCError)
	}
	assertJSONSubset(t, "bulk_add_tag", decodeJSONObject(t, result.Text), map[string]any{
		"tag": "cobalt-strike", "requested_tag": "CobaltStrike", "applied_count": 1.0, "unchanged_count": 1.0,
		"results": []any{
			map[string]any{"event_id": fileID, "status": "unchanged"},
			map[string]any{"event_id": otherID, "status": "applied"},
		},
	})
	for _, eventID := range []string{fileID, otherID} {
		if got := agentTagNames(t, handler, eventID, storage.AnnotationCategoryAgent); !slices.Equal(got, []string{"cobalt-strike"}) {
			t.Errorf("agent tags of %s = %q, want cobalt-strike", eventID, got)
		}
	}

	// The bundle stores each canonical tag once, in the order first sent.
	arguments := withArguments(bundleArguments(otherID, fileID, "run-canonical"), map[string]any{
		"tags": []any{"CobaltStrike", "cobalt-strike", "Host Compromised"},
	})
	callAddTool(t, handler, "bundle", "apply_agent_annotation_bundle", arguments, map[string]any{
		"status":         "applied",
		"tags":           []any{"cobalt-strike", "compromised-host"},
		"requested_tags": []any{"CobaltStrike", "cobalt-strike", "Host Compromised"},
	})
	if got := agentTagNames(t, handler, otherID, storage.AnnotationCategoryAgent); !slices.Equal(got, []string{"cobalt-strike", "compromised-host"}) {
		t.Errorf("agent tags of %s = %q, want cobalt-strike and compromised-host", otherID, got)
	}
	// A repeated delivery of the same bundle is recognised as such.
	callAddTool(t, handler, "bundle repeat", "apply_agent_annotation_bundle", arguments, map[string]any{"status": "already_applied"})
}

// TestTagReadsAndRemovalAcceptTheSpellingThatWasSent pins that an agent finds
// and removes a tag with the spelling it sent to add_tag, although add_tag
// stored the canonical form. A tag an older version stored in another
// spelling is still found and removed with that spelling, and only with it:
// the stored tags are not rewritten.
func TestTagReadsAndRemovalAcceptTheSpellingThatWasSent(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)
	for _, tag := range []string{"cobalt-strike", "web-shell"} {
		if err := handler.annotations.AddTag(fileID, tag, storage.AnnotationCategoryAgent); err != nil {
			t.Fatal(err)
		}
	}
	// An older version stored the agent's spelling.
	if err := handler.annotations.AddTag(otherID, "CobaltStrike", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	found := func(logic string, tags ...any) []string {
		t.Helper()
		result := dispatchTool(t, handler, "get_events_by_tags", map[string]any{"tags": tags, "logic": logic})
		if result.IsError || result.RPCError != "" {
			t.Fatalf("get_events_by_tags %v failed: %s%s", tags, result.Text, result.RPCError)
		}
		events, _ := decodeJSONObject(t, result.Text)["events"].([]any)
		ids := []string{}
		for _, event := range events {
			id, _ := event.(map[string]any)["event_id"].(string)
			ids = append(ids, id)
		}
		slices.Sort(ids)
		return ids
	}
	both := []string{fileID, otherID}
	slices.Sort(both)
	for _, test := range []struct {
		logic string
		tags  []any
		want  []string
	}{
		{"or", []any{"CobaltStrike"}, both},
		{"or", []any{"cobalt-strike"}, []string{fileID}},
		{"or", []any{"cobaltstrike", "webshell"}, []string{fileID}},
		{"and", []any{"CobaltStrike", "WebShell"}, []string{fileID}},
		{"and", []any{"cobalt-strike", "web-shell"}, []string{fileID}},
		// A blank tag is ignored, as before.
		{"and", []any{"CobaltStrike", " "}, both},
	} {
		if got := found(test.logic, test.tags...); !slices.Equal(got, test.want) {
			t.Errorf("get_events_by_tags %v (%s) = %q, want %q", test.tags, test.logic, got, test.want)
		}
	}

	callAddTool(t, handler, "remove the canonical form", "remove_tag",
		map[string]any{"event_id": fileID, "tag": "WebShell"}, map[string]any{"removed": true, "status": "removed"})
	callAddTool(t, handler, "remove an older spelling", "remove_tag",
		map[string]any{"event_id": otherID, "tag": "CobaltStrike"}, map[string]any{"removed": true, "status": "removed"})
	if got := agentTagNames(t, handler, fileID, storage.AnnotationCategoryAgent); !slices.Equal(got, []string{"cobalt-strike"}) {
		t.Errorf("agent tags of %s = %q, want cobalt-strike", fileID, got)
	}
	if got := agentTagNames(t, handler, otherID, storage.AnnotationCategoryAgent); len(got) != 0 {
		t.Errorf("agent tags of %s = %q, want none", otherID, got)
	}
}

// TestTagToolsTellAgentsToReuseListedTags pins that the tools that add tags
// point agents at list_tags and say that the stored tag can differ from the
// one sent.
func TestTagToolsTellAgentsToReuseListedTags(t *testing.T) {
	tools := listToolsOverRPC(t, newContractHandler(t))
	for _, name := range []string{"list_tags", "add_tag", "bulk_add_tag", "apply_agent_annotation_bundle"} {
		var description string
		for _, tool := range tools {
			if tool.Name == name {
				description = tool.Description
			}
		}
		if !strings.Contains(description, "list_tags") && name != "list_tags" || !strings.Contains(description, "reuse") {
			t.Errorf("%s description %q does not tell agents to reuse the tags list_tags lists", name, description)
		}
		if name != "list_tags" && !strings.Contains(description, "canonical") {
			t.Errorf("%s description %q does not say that tags are stored in canonical form", name, description)
		}
	}
}
