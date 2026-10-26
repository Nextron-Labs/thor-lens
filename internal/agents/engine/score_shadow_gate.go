package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

const scoreShadowGateVersion = "score-shadow-v1"

type scoreShadowAnnotationBundleClient interface {
	ApplyAgentAnnotationBundle(
		context.Context,
		string,
		[]string,
		string,
		bool,
		string,
		mcpclient.AnnotationProvenance,
	) error
}

type scoreShadowAnnotationBundle struct {
	tags       []string
	comment    string
	bookmark   bool
	provenance mcpclient.AnnotationProvenance
}

// scoreShadowAnnotationBundleAllowed is the fail-closed gate for the atomic
// annotation bundle of a score-shadow child. Its caller, investigateEvent,
// has already applied analysisMutationAllowed, so the confidence, severity
// and verdict thresholds hold here; the gate checks what only a score-shadow
// child needs: an engine-verified lineage, a structured claim that repeats
// it exactly, and a tag and comment pair.
func (e *Engine) scoreShadowAnnotationBundleAllowed(
	todo *TodoItem,
	event *mcpclient.Event,
	analysis *llm.Analysis,
	actionPlan *llm.ActionPlan,
) (scoreShadowAnnotationBundle, bool, string) {
	if e.scoreShadowPolicy() == nil || todo == nil || event == nil || analysis == nil || actionPlan == nil {
		return scoreShadowAnnotationBundle{}, false, "score-shadow annotation context is incomplete"
	}
	if e.isScoreShadowRootSeed(todo, event) {
		return scoreShadowAnnotationBundle{}, false, "root seeds use the normal annotation path"
	}
	severity := strings.ToLower(strings.TrimSpace(analysis.Severity))
	disposition := strings.ToLower(strings.TrimSpace(analysis.Disposition))
	if e.scoreShadowAnalysisConcludesRoutine(todo, event, analysis, actionPlan) {
		return scoreShadowAnnotationBundle{}, false, "Analysis or action plan affirmatively concludes the activity is benign, routine, expected, or a false positive"
	}
	if strings.TrimSpace(todo.CandidateFamily) == "" {
		return scoreShadowAnnotationBundle{}, false, "Score-shadow child has no deterministic candidate family"
	}
	if !isVerifiedScoreShadowRelation(todo.RelationType) {
		return scoreShadowAnnotationBundle{}, false,
			fmt.Sprintf("Score-shadow child relation type %q is not an engine-verified relation", todo.RelationType)
	}
	if strings.TrimSpace(todo.Relationship) == "" {
		return scoreShadowAnnotationBundle{}, false, "Score-shadow child has no engine-owned relationship fact"
	}

	expectedParent := strings.TrimSpace(todo.ParentEventID)
	if expectedParent == "" {
		expectedParent = strings.TrimSpace(todo.SeedEventID)
	}
	expectedEvidence := canonicalEvidenceEventIDs(todo.SeedEventID, expectedParent, event.EventID)
	if reason := e.scoreShadowClaimMismatch(analysis.Correlation, todo, expectedParent, expectedEvidence); reason != "" {
		return scoreShadowAnnotationBundle{}, false, reason
	}
	tags, comment, bookmark, reason := collectScoreShadowBundleActions(actionPlan.Actions, event.EventID)
	if reason != "" {
		return scoreShadowAnnotationBundle{}, false, reason
	}
	if _, ok := e.mcpClient.(scoreShadowAnnotationBundleClient); !ok {
		return scoreShadowAnnotationBundle{}, false, "Forensic client does not support atomic score-shadow annotation bundles"
	}

	return scoreShadowAnnotationBundle{
		tags:     tags,
		comment:  comment,
		bookmark: bookmark,
		provenance: mcpclient.AnnotationProvenance{
			RunID:            e.state.RunID,
			ScenarioID:       e.state.ScenarioID,
			SeedEventID:      todo.SeedEventID,
			ParentEventID:    expectedParent,
			Relationship:     todo.Relationship,
			RelationType:     todo.RelationType,
			EvidenceEventIDs: expectedEvidence,
			CandidateFamily:  todo.CandidateFamily,
			Severity:         severity,
			Disposition:      disposition,
			GateVersion:      scoreShadowGateVersion,
			Reason:           strings.TrimSpace(analysis.Summary),
		},
	}, true, ""
}

// scoreShadowClaimMismatch returns why the model's structured claim does not
// repeat the engine proof of todo exactly, or "" when it does. expectedParent
// is the child's parent, or its seed when it has none, and expectedEvidence
// the seed, parent and child event IDs.
func (e *Engine) scoreShadowClaimMismatch(
	claim *llm.CorrelationAssessment,
	todo *TodoItem,
	expectedParent string,
	expectedEvidence []string,
) string {
	if claim == nil {
		return "Analysis has no structured correlation claim"
	}
	if !strings.EqualFold(strings.TrimSpace(claim.Verdict), "verified") {
		return fmt.Sprintf("Analysis correlation verdict %q is not verified", claim.Verdict)
	}
	// Fields are compared in lineage order, so a claim with several wrong
	// fields always names the same one.
	for _, field := range []struct{ name, got, want string }{
		{"seed_event_id", strings.TrimSpace(claim.SeedEventID), strings.TrimSpace(todo.SeedEventID)},
		{"parent_event_id", strings.TrimSpace(claim.ParentEventID), expectedParent},
		{"relation_type", strings.TrimSpace(claim.RelationType), strings.TrimSpace(todo.RelationType)},
		// Compare the exact proof shown to the model; the unredacted proof is
		// retained as engine-owned provenance. Never redact a model claim
		// before comparing, which could conceal a fabricated relationship.
		{"relationship", normalizeClaimText(claim.Relationship), normalizeClaimText(e.redactLLMText(todo.Relationship))},
	} {
		if field.got == "" || field.got != field.want {
			return fmt.Sprintf("Structured correlation %s does not exactly match the engine proof", field.name)
		}
	}
	if !sameCanonicalEventIDSet(claim.EvidenceEventIDs, expectedEvidence) || !sameCanonicalEventIDSet(todo.EvidenceEventIDs, expectedEvidence) {
		return "Structured correlation evidence_event_ids do not exactly match the engine-approved evidence set"
	}
	return ""
}

// collectScoreShadowBundleActions turns the proposed actions for eventID into
// the parts of one atomic bundle: the distinct tags in sorted order, the one
// analyst-facing comment, and whether to bookmark. reason says why the actions
// cannot form a bundle, or is "" when they can.
func collectScoreShadowBundleActions(actions []llm.Action, eventID string) (tags []string, comment string, bookmark bool, reason string) {
	tags = make([]string, 0)
	seenTags := make(map[string]struct{})
	modelComment := ""
	commentCount := 0
	bookmarkCount := 0
	for _, action := range actions {
		normalized, err := normalizeAction(action, eventID)
		if err != nil {
			return nil, "", false, "Invalid annotation proposal: " + err.Error()
		}
		switch normalized.Type {
		case "tag":
			tag := normalized.Value.(string)
			if _, duplicate := seenTags[tag]; !duplicate {
				seenTags[tag] = struct{}{}
				tags = append(tags, tag)
			}
		case "comment":
			commentCount++
			modelComment = strings.TrimSpace(strings.TrimPrefix(normalized.Value.(string), agentCommentPrefix))
		case "bookmark":
			bookmarkCount++
			bookmark = true
		}
	}
	if len(tags) == 0 || commentCount != 1 || modelComment == "" {
		return nil, "", false, "A verified score-shadow annotation requires at least one tag and exactly one non-empty comment"
	}
	if bookmarkCount > 1 {
		return nil, "", false, "A score-shadow annotation may contain at most one bookmark proposal"
	}
	sort.Strings(tags)
	comment = agentCommentPrefix + modelComment
	if len(comment) > maxCommentLength {
		return nil, "", false, fmt.Sprintf("Analyst-facing comment exceeds %d characters", maxCommentLength)
	}
	return tags, comment, bookmark, ""
}

func (e *Engine) applyScoreShadowAnnotationBundle(
	ctx context.Context,
	eventID string,
	bundle scoreShadowAnnotationBundle,
) error {
	actionCount := len(bundle.tags) + 1
	if bundle.bookmark {
		actionCount++
	}
	if err := e.ensureActionBundleBudget(actionCount); err != nil {
		return err
	}
	if e.dryRun {
		e.debugLog("Dry run: skipping atomic score-shadow annotation bundle for event %s", eventID)
		return nil
	}
	client, ok := e.mcpClient.(scoreShadowAnnotationBundleClient)
	if !ok {
		return fmt.Errorf("atomic score-shadow annotation bundle is unavailable")
	}
	err := client.ApplyAgentAnnotationBundle(ctx, eventID, bundle.tags, bundle.comment, bundle.bookmark, "", bundle.provenance)
	if errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
		// An earlier attempt of this run already annotated the child. Its
		// bundle stands; this one is neither applied nor a failure.
		e.thinkingLog.AddWithContext(PhaseSkipping, "Score-shadow annotations not added", err.Error(), eventID, "")
		e.state.IncrementStat("mcp_calls")
		return nil
	}
	if err != nil {
		return err
	}
	for range len(bundle.tags) {
		e.state.IncrementStat("tags_applied")
	}
	e.state.IncrementStat("comments_added")
	if bundle.bookmark {
		e.state.IncrementStat("bookmarks_set")
	}
	e.state.IncrementStat("mcp_calls")
	return nil
}

func (e *Engine) ensureActionBundleBudget(count int) error {
	stats := e.state.GetStats()
	actions := stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
	if count < 0 || actions+count > e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}
	return nil
}

func normalizeClaimText(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func sameCanonicalEventIDSet(left, right []string) bool {
	canonical := func(values []string) []string {
		seen := make(map[string]struct{}, len(values))
		result := make([]string, 0, len(values))
		for _, value := range values {
			value = strings.ToLower(strings.TrimSpace(value))
			if value == "" {
				continue
			}
			if _, duplicate := seen[value]; duplicate {
				continue
			}
			seen[value] = struct{}{}
			result = append(result, value)
		}
		sort.Strings(result)
		return result
	}
	left = canonical(left)
	right = canonical(right)
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
