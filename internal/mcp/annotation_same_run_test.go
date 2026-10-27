package mcp

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// sameRunFixture holds a child event and two possible seeds for it.
type sameRunFixture struct {
	handler             *Handler
	child, seedA, seedB string
}

func newSameRunFixture(t *testing.T) sameRunFixture {
	t.Helper()
	line := func(path string) string {
		escaped := strings.ReplaceAll(path, `\`, `\\`)
		return `{"id":"file:` + escaped + `","object":{"type":"file","path":"` + escaped + `"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`
	}
	handler := newContractHandlerFromContent(t, strings.Join([]string{
		line(`C:\Temp\child.exe`), line(`C:\Temp\seed-a.exe`), line(`C:\Temp\seed-b.exe`),
	}, "\n")+"\n", "")
	return sameRunFixture{
		handler: handler,
		child:   eventIDForObject(t, handler, `file:C:\Temp\child.exe`),
		seedA:   eventIDForObject(t, handler, `file:C:\Temp\seed-a.exe`),
		seedB:   eventIDForObject(t, handler, `file:C:\Temp\seed-b.exe`),
	}
}

func (f sameRunFixture) bundle(seed, tag, comment string, bookmark bool) map[string]any {
	return map[string]any{
		"event_id": f.child, "tags": []any{tag}, "comment": comment, "bookmark": bookmark,
		"run_id": "run-1", "scenario_id": "score-shadow-correlation",
		"seed_event_id": seed, "parent_event_id": seed,
		"relationship": "same source log", "relation_type": "same_source_log",
		"evidence_event_ids": []any{f.child, seed},
		"candidate_family":   "apache-webshell", "severity": "high", "disposition": "suspicious",
		"gate_version": storage.AnnotationGateScoreShadowV1, "reason": "Verified correlated activity",
	}
}

func TestApplyAgentAnnotationBundleToolReportsSameRunRetryAndConflict(t *testing.T) {
	f := newSameRunFixture(t)
	call := func(arguments map[string]any) (bool, map[string]any) {
		t.Helper()
		result := dispatchTool(t, f.handler, "apply_agent_annotation_bundle", arguments)
		if result.RPCError != "" {
			t.Fatalf("apply_agent_annotation_bundle RPC error: %s", result.RPCError)
		}
		return result.IsError, decodeJSONObject(t, result.Text)
	}

	first := f.bundle(f.seedA, "first-tag", "Reached from seed A.", false)
	isError, reply := call(first)
	if isError {
		t.Fatalf("first bundle failed: %#v", reply)
	}
	assertJSONSubset(t, "first bundle", reply, map[string]any{"success": true, "comment_added": true, "status": "applied"})

	// A repeated delivery of the same bundle changes nothing and says so.
	isError, reply = call(first)
	if isError {
		t.Fatalf("identical retry failed: %#v", reply)
	}
	assertJSONSubset(t, "identical retry", reply, map[string]any{"success": true, "comment_added": false, "status": "already_applied"})

	// The same run reaches the child from another seed with another tag,
	// comment and a bookmark. Nothing of it is written, and the caller is told.
	isError, reply = call(f.bundle(f.seedB, "second-tag", "Reached from seed B.", true))
	if !isError {
		t.Fatalf("bundle from a second seed reported success although it was not written: %#v", reply)
	}
	assertJSONSubset(t, "second seed", reply, map[string]any{"status": "conflict", "comment_added": false})

	tags, err := f.handler.annotations.GetTags(f.child)
	if err != nil || len(tags) != 1 || tags[0].Name != "first-tag" {
		t.Fatalf("tags = %#v, err = %v; want only first-tag", tags, err)
	}
	comments, err := f.handler.annotations.GetComments(f.child)
	if err != nil || len(comments) != 1 || comments[0].Comment != "Reached from seed A." {
		t.Fatalf("comments = %#v, err = %v; want only the first comment", comments, err)
	}
	if annotations, err := f.handler.annotations.GetEventAnnotations(f.child); err != nil || len(annotations.Bookmarks) != 0 {
		t.Fatalf("annotations = %#v, err = %v; want no bookmark", annotations, err)
	}
}

func TestAddCommentToolReportsSameRunRetryAndConflict(t *testing.T) {
	f := newSameRunFixture(t)
	call := func(comment string, withRun bool) (bool, map[string]any) {
		t.Helper()
		arguments := map[string]any{"event_id": f.child, "comment": comment}
		if withRun {
			arguments["run_id"], arguments["scenario_id"] = "run-1", "case-review"
		}
		result := dispatchTool(t, f.handler, "add_comment", arguments)
		if result.RPCError != "" {
			t.Fatalf("add_comment RPC error: %s", result.RPCError)
		}
		return result.IsError, decodeJSONObject(t, result.Text)
	}

	isError, reply := call("First note.", true)
	if isError {
		t.Fatalf("first comment failed: %#v", reply)
	}
	assertJSONSubset(t, "first comment", reply, map[string]any{"success": true, "comment_added": true, "status": "applied"})

	isError, reply = call("First note.", true)
	if isError {
		t.Fatalf("identical retry failed: %#v", reply)
	}
	assertJSONSubset(t, "identical retry", reply, map[string]any{"success": true, "comment_added": false, "status": "already_applied"})

	isError, reply = call("A second, different note.", true)
	if !isError {
		t.Fatalf("different comment from the same run reported success although it was not written: %#v", reply)
	}
	assertJSONSubset(t, "different comment", reply, map[string]any{"status": "conflict", "comment_added": false})

	// Without run provenance every comment is added, as before.
	for _, comment := range []string{"Unattributed note.", "Unattributed note."} {
		isError, reply = call(comment, false)
		if isError {
			t.Fatalf("unattributed comment failed: %#v", reply)
		}
		assertJSONSubset(t, "unattributed comment", reply, map[string]any{"success": true, "comment_added": true, "status": "applied"})
	}

	comments, err := f.handler.annotations.GetComments(f.child)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, comment := range comments {
		texts = append(texts, comment.Comment)
	}
	if strings.Join(texts, "|") != "First note.|Unattributed note.|Unattributed note." {
		t.Fatalf("comments = %q, want the first run comment and both unattributed ones", texts)
	}
}

// The agent worker reaches the server through mcpclient and counts what it
// annotated from the client's answer. A comment or bundle that the server did
// not add must not come back from the client as a plain success.
func TestBuiltInMCPClientReportsCommentsTheServerDidNotAdd(t *testing.T) {
	f := newSameRunFixture(t)
	endpoint := httptest.NewServer(f.handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)
	ctx := t.Context()

	client.SetAnnotationProvenance(mcpclient.AnnotationProvenance{RunID: "run-1", ScenarioID: "case-review"})
	if err := client.AddComment(ctx, f.seedA, "First note."); err != nil {
		t.Fatalf("AddComment(first) error = %v", err)
	}
	for _, comment := range []string{"First note.", "A second, different note."} {
		if err := client.AddComment(ctx, f.seedA, comment); !errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
			t.Errorf("AddComment(%q) again from the same run error = %v, want ErrAnnotationNotApplied", comment, err)
		}
	}

	apply := func(seed, comment string) error {
		return client.ApplyAgentAnnotationBundle(ctx, f.child, []string{"correlated"}, comment, false, "", mcpclient.AnnotationProvenance{
			RunID: "run-2", ScenarioID: "score-shadow-correlation", SeedEventID: seed, ParentEventID: seed,
			Relationship: "same source log", RelationType: "same_source_log", EvidenceEventIDs: []string{f.child, seed},
			CandidateFamily: "apache-webshell", Severity: "high", Disposition: "suspicious",
			GateVersion: storage.AnnotationGateScoreShadowV1, Reason: "Verified correlated activity",
		})
	}
	if err := apply(f.seedA, "Reached from seed A."); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle(first) error = %v", err)
	}
	if err := apply(f.seedA, "Reached from seed A."); !errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
		t.Errorf("ApplyAgentAnnotationBundle(identical retry) error = %v, want ErrAnnotationNotApplied", err)
	}
	if err := apply(f.seedB, "Reached from seed B."); !errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
		t.Errorf("ApplyAgentAnnotationBundle(second seed) error = %v, want ErrAnnotationNotApplied", err)
	}
	// A rejected bundle is still an ordinary failure.
	if err := apply(f.child, "Seed equals the child."); err == nil || errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
		t.Errorf("ApplyAgentAnnotationBundle(invalid lineage) error = %v, want a failure other than ErrAnnotationNotApplied", err)
	}
}
