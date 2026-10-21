package evaluation

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// GroundTruth is a stable, object-based expectation set for an agent run.
// Source object IDs are used because timeline event IDs include case-specific
// timestamp normalization choices.
type GroundTruth struct {
	Version               int                    `yaml:"version"`
	CaseSource            string                 `yaml:"case_source"`
	Description           string                 `yaml:"description"`
	SeedObjects           []SeedObject           `yaml:"seed_objects"`
	AllowedRelatedObjects []AllowedRelatedObject `yaml:"allowed_related_objects"`
	Targets               []Target               `yaml:"targets"`
	Evaluation            EvaluationSpec         `yaml:"evaluation"`
}

type SeedObject struct {
	ObjectID string `yaml:"object_id"`
	Label    string `yaml:"label"`
	Score    int    `yaml:"score"`
}

// AllowedRelatedObject is legitimate supporting evidence that an agent may
// annotate without it counting as an unrelated annotation. It is not a target
// and therefore never contributes to recall or group hits.
type AllowedRelatedObject struct {
	ObjectID string `yaml:"object_id"`
	Label    string `yaml:"label"`
}

// Target is an object the agent is expected to annotate and to link to one of
// its acceptable seeds. ExpectedScore is accepted so existing ground-truth
// files keep loading under strict decoding, but Evaluate does not read it.
type Target struct {
	ObjectID                string   `yaml:"object_id"`
	Group                   string   `yaml:"group"`
	Label                   string   `yaml:"label"`
	ExpectedScore           int      `yaml:"expected_score"`
	ExpectedRelation        string   `yaml:"expected_relation"`
	AcceptableSeedObjectIDs []string `yaml:"acceptable_seed_object_ids"`
}

// EvaluationSpec holds the success criteria. EventHitRequires,
// CollapseDuplicateTimeKinds and ReportGroupsSeparately are accepted so
// existing ground-truth files keep loading under strict decoding, but Evaluate
// does not read them: a candidate hit always needs a tag and a comment, rows
// are always collapsed by object ID, and groups are always reported separately.
type EvaluationSpec struct {
	EventHitRequires           []string        `yaml:"event_hit_requires"`
	CollapseDuplicateTimeKinds bool            `yaml:"collapse_duplicate_time_kinds_by_object_id"`
	ReportGroupsSeparately     bool            `yaml:"report_groups_separately"`
	SuccessCriteria            SuccessCriteria `yaml:"success_criteria"`
}

type SuccessCriteria struct {
	RequiredGroups                      []string `yaml:"required_groups"`
	MinimumGroupsWithHits               int      `yaml:"minimum_groups_with_hits"`
	MinimumTargetRecall                 float64  `yaml:"minimum_target_recall"`
	MaximumUnrelatedBaselineAnnotations int      `yaml:"maximum_unrelated_baseline_annotations"`
}

func LoadGroundTruth(path string) (*GroundTruth, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ground truth: %w", err)
	}
	var truth GroundTruth
	// Decode strictly: a misspelled success criterion would otherwise load as
	// zero, and a run without annotations would pass --require-success.
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	// An empty file is io.EOF here; like yaml.Unmarshal before, leave it to Validate.
	if err := decoder.Decode(&truth); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse ground truth: %w", err)
	}
	if err := truth.Validate(); err != nil {
		return nil, err
	}
	return &truth, nil
}

func (g *GroundTruth) Validate() error {
	if g == nil {
		return fmt.Errorf("ground truth is nil")
	}
	if g.Version != 1 {
		return fmt.Errorf("unsupported ground-truth version %d", g.Version)
	}
	if strings.TrimSpace(g.CaseSource) == "" {
		return fmt.Errorf("case_source is required")
	}
	if len(g.SeedObjects) == 0 {
		return fmt.Errorf("at least one seed object is required")
	}
	if len(g.Targets) == 0 {
		return fmt.Errorf("at least one target is required")
	}

	seen := make(map[string]string, len(g.SeedObjects)+len(g.AllowedRelatedObjects)+len(g.Targets))
	seedIDs := make(map[string]struct{}, len(g.SeedObjects))
	for _, seed := range g.SeedObjects {
		if err := validateObject("seed", seed.ObjectID, seed.Label, seen); err != nil {
			return err
		}
		seedIDs[strings.TrimSpace(seed.ObjectID)] = struct{}{}
	}
	for _, related := range g.AllowedRelatedObjects {
		if err := validateObject("allowed related", related.ObjectID, related.Label, seen); err != nil {
			return err
		}
	}
	groups := make(map[string]struct{})
	for _, target := range g.Targets {
		if err := validateObject("target", target.ObjectID, target.Label, seen); err != nil {
			return err
		}
		if strings.TrimSpace(target.Group) == "" {
			return fmt.Errorf("target %q has no group", target.ObjectID)
		}
		if strings.TrimSpace(target.ExpectedRelation) == "" {
			return fmt.Errorf("target %q has no expected_relation", target.ObjectID)
		}
		if len(target.AcceptableSeedObjectIDs) == 0 {
			return fmt.Errorf("target %q has no acceptable_seed_object_ids", target.ObjectID)
		}
		acceptableSeeds := make(map[string]struct{}, len(target.AcceptableSeedObjectIDs))
		for _, seedObjectID := range target.AcceptableSeedObjectIDs {
			seedObjectID = strings.TrimSpace(seedObjectID)
			if _, declared := seedIDs[seedObjectID]; !declared {
				return fmt.Errorf("target %q references undeclared acceptable seed %q", target.ObjectID, seedObjectID)
			}
			if _, duplicate := acceptableSeeds[seedObjectID]; duplicate {
				return fmt.Errorf("target %q repeats acceptable seed %q", target.ObjectID, seedObjectID)
			}
			acceptableSeeds[seedObjectID] = struct{}{}
		}
		groups[target.Group] = struct{}{}
	}
	for _, group := range g.Evaluation.SuccessCriteria.RequiredGroups {
		if _, ok := groups[group]; !ok {
			return fmt.Errorf("required group %q has no targets", group)
		}
	}
	if recall := g.Evaluation.SuccessCriteria.MinimumTargetRecall; recall < 0 || recall > 1 {
		return fmt.Errorf("minimum_target_recall must be between 0 and 1")
	}
	return nil
}

func validateObject(kind, objectID, label string, seen map[string]string) error {
	objectID = strings.TrimSpace(objectID)
	if objectID == "" {
		return fmt.Errorf("%s object_id is required", kind)
	}
	if strings.TrimSpace(label) == "" {
		return fmt.Errorf("%s %q has no label", kind, objectID)
	}
	if previous, exists := seen[objectID]; exists {
		return fmt.Errorf("object_id %q appears more than once (%s and %s)", objectID, previous, kind)
	}
	seen[objectID] = kind
	return nil
}

// Observation collapses one or more timeline rows for a source object. A
// candidate hit requires both a tag and a comment. Linked should be set only
// after the comment has been checked to state a factual seed/chain relation.
type Observation struct {
	ObjectID string
	Tags     []string
	Comments []string
	Links    []LinkEvidence
	// Linked is retained for source compatibility with early evaluator callers,
	// but cannot bypass the target's explicit seed and relationship checks.
	Linked   bool
	RootSeed bool
}

// LinkEvidence is the machine-auditable lineage recorded with an agent
// comment. SeedObjectID is resolved from the run's case timeline rather than
// trusting an event ID or prose supplied by the model.
type LinkEvidence struct {
	SeedObjectID string
	Relationship string
	Reason       string
	Comment      string
}

type GroupResult struct {
	Targets       int     `json:"targets"`
	CandidateHits int     `json:"candidate_hits"`
	LinkedHits    int     `json:"linked_hits"`
	Recall        float64 `json:"recall"`
}

// Report is the result of Evaluate. MissedObjectIDs lists targets without both
// a tag and a comment. UnlinkedObjectIDs lists candidate hits whose comments do
// not satisfy the target's seed and relation check; they are why linked recall
// can fall short of candidate recall.
type Report struct {
	Targets              int                    `json:"targets"`
	CandidateHits        int                    `json:"candidate_hits"`
	LinkedHits           int                    `json:"linked_hits"`
	CandidateRecall      float64                `json:"candidate_recall"`
	LinkedRecall         float64                `json:"linked_recall"`
	UnrelatedAnnotations int                    `json:"unrelated_annotations"`
	Groups               map[string]GroupResult `json:"groups"`
	MissedObjectIDs      []string               `json:"missed_object_ids"`
	UnlinkedObjectIDs    []string               `json:"unlinked_object_ids"`
	GroupsWithLinkedHits int                    `json:"groups_with_linked_hits"`
	Passed               bool                   `json:"passed"`
	FailureReasons       []string               `json:"failure_reasons,omitempty"`
}

// Evaluate collapses duplicate observations by source object and reports both
// annotation candidates and human-validated factual links.
func Evaluate(truth *GroundTruth, observations []Observation) (Report, error) {
	if err := truth.Validate(); err != nil {
		return Report{}, err
	}
	byObject := make(map[string]Observation, len(observations))
	for _, observation := range observations {
		if strings.TrimSpace(observation.ObjectID) == "" {
			continue
		}
		merged := byObject[observation.ObjectID]
		merged.ObjectID = observation.ObjectID
		merged.Tags = append(merged.Tags, observation.Tags...)
		merged.Comments = append(merged.Comments, observation.Comments...)
		merged.Links = append(merged.Links, observation.Links...)
		merged.Linked = merged.Linked || observation.Linked
		merged.RootSeed = merged.RootSeed || observation.RootSeed
		byObject[observation.ObjectID] = merged
	}

	// The ID lists start empty, not nil, so that the JSON report has [] not null.
	report := Report{
		Targets:           len(truth.Targets),
		Groups:            make(map[string]GroupResult),
		MissedObjectIDs:   []string{},
		UnlinkedObjectIDs: []string{},
	}
	targetIDs := make(map[string]struct{}, len(truth.Targets))
	seedIDs := make(map[string]struct{}, len(truth.SeedObjects))
	allowedRelatedIDs := make(map[string]struct{}, len(truth.AllowedRelatedObjects))
	for _, seed := range truth.SeedObjects {
		seedIDs[seed.ObjectID] = struct{}{}
	}
	for _, related := range truth.AllowedRelatedObjects {
		allowedRelatedIDs[related.ObjectID] = struct{}{}
	}
	for _, target := range truth.Targets {
		targetIDs[target.ObjectID] = struct{}{}
		group := report.Groups[target.Group]
		group.Targets++
		observation, exists := byObject[target.ObjectID]
		candidate := exists && len(observation.Tags) > 0 && len(observation.Comments) > 0
		if candidate {
			report.CandidateHits++
			group.CandidateHits++
		} else {
			report.MissedObjectIDs = append(report.MissedObjectIDs, target.ObjectID)
		}
		linked := candidate && observationHasExpectedLink(target, observation)
		if linked {
			report.LinkedHits++
			group.LinkedHits++
		} else if candidate {
			report.UnlinkedObjectIDs = append(report.UnlinkedObjectIDs, target.ObjectID)
		}
		report.Groups[target.Group] = group
	}
	for objectID, observation := range byObject {
		if len(observation.Tags) == 0 && len(observation.Comments) == 0 {
			continue
		}
		if _, target := targetIDs[objectID]; target {
			continue
		}
		if _, seed := seedIDs[objectID]; seed {
			continue
		}
		if _, allowed := allowedRelatedIDs[objectID]; allowed {
			continue
		}
		// Root annotations are ordinary triage of the scenario's THOR seed
		// backlog, including useful false-positive dispositions. The unrelated
		// metric is intended to measure unsupported child correlations.
		if observation.RootSeed {
			continue
		}
		report.UnrelatedAnnotations++
	}
	if report.Targets > 0 {
		report.CandidateRecall = float64(report.CandidateHits) / float64(report.Targets)
		report.LinkedRecall = float64(report.LinkedHits) / float64(report.Targets)
	}
	for name, group := range report.Groups {
		if group.Targets > 0 {
			group.Recall = float64(group.LinkedHits) / float64(group.Targets)
			report.Groups[name] = group
		}
		if group.LinkedHits > 0 {
			report.GroupsWithLinkedHits++
		}
	}
	criteria := truth.Evaluation.SuccessCriteria
	if report.LinkedRecall < criteria.MinimumTargetRecall {
		report.FailureReasons = append(report.FailureReasons,
			fmt.Sprintf("linked recall %.3f is below %.3f", report.LinkedRecall, criteria.MinimumTargetRecall))
	}
	if report.GroupsWithLinkedHits < criteria.MinimumGroupsWithHits {
		report.FailureReasons = append(report.FailureReasons,
			fmt.Sprintf("%d groups have linked hits; need %d", report.GroupsWithLinkedHits, criteria.MinimumGroupsWithHits))
	}
	for _, required := range criteria.RequiredGroups {
		if report.Groups[required].LinkedHits == 0 {
			report.FailureReasons = append(report.FailureReasons,
				fmt.Sprintf("required group %q has no linked hits", required))
		}
	}
	if report.UnrelatedAnnotations > criteria.MaximumUnrelatedBaselineAnnotations {
		report.FailureReasons = append(report.FailureReasons,
			fmt.Sprintf("%d unrelated annotated objects exceeds maximum %d", report.UnrelatedAnnotations, criteria.MaximumUnrelatedBaselineAnnotations))
	}
	report.Passed = len(report.FailureReasons) == 0
	sort.Strings(report.MissedObjectIDs)
	sort.Strings(report.UnlinkedObjectIDs)
	return report, nil
}

func observationHasExpectedLink(target Target, observation Observation) bool {
	acceptableSeedIDs := make(map[string]struct{}, len(target.AcceptableSeedObjectIDs))
	for _, seedObjectID := range target.AcceptableSeedObjectIDs {
		acceptableSeedIDs[strings.TrimSpace(seedObjectID)] = struct{}{}
	}
	for _, link := range observation.Links {
		if _, acceptableSeed := acceptableSeedIDs[strings.TrimSpace(link.SeedObjectID)]; !acceptableSeed {
			continue
		}
		if relationshipIsUnverified(link.Relationship) {
			continue
		}
		if expectedRelationMatches(
			target.ExpectedRelation,
			target.Label,
			strings.Join([]string{link.Relationship, link.Reason, link.Comment}, " "),
		) {
			return true
		}
	}
	return false
}

func relationshipIsUnverified(relationship string) bool {
	normalized := strings.ToLower(strings.TrimSpace(relationship))
	if normalized == "" {
		return true
	}
	for _, marker := range []string{
		"requires verification", "needs verification", "possible relationship",
		"unverified", "generic related context", "relationship unknown",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

var relationWords = regexp.MustCompile(`[a-z0-9]+`)

var relationStopWords = map[string]struct{}{
	"a": {}, "an": {}, "and": {}, "as": {}, "at": {}, "by": {}, "for": {}, "from": {},
	"in": {}, "of": {}, "on": {}, "or": {}, "the": {}, "through": {}, "to": {}, "with": {},
	"same": {}, "follows": {}, "following": {}, "created": {}, "event": {}, "seed": {}, "score": {},
	"related": {}, "relationship": {}, "activity": {}, "candidate": {},
}

func significantRelationTokens(value string) map[string]struct{} {
	tokens := make(map[string]struct{})
	for _, token := range relationWords.FindAllString(strings.ToLower(value), -1) {
		if len(token) < 3 {
			continue
		}
		if _, stop := relationStopWords[token]; stop {
			continue
		}
		tokens[token] = struct{}{}
	}
	return tokens
}

// expectedRelationMatches requires more than one generic shared word. At
// least one term must come from the declared relationship and at least two
// distinct terms must match across that relationship and the concrete target
// label. The explicit seed allowlist supplies the other half of the linkage.
func expectedRelationMatches(expected, targetLabel, evidence string) bool {
	expectedTokens := significantRelationTokens(expected)
	targetTokens := significantRelationTokens(expected + " " + targetLabel)
	evidenceTokens := significantRelationTokens(evidence)

	expectedMatches := 0
	for token := range expectedTokens {
		if _, present := evidenceTokens[token]; present {
			expectedMatches++
		}
	}
	totalMatches := 0
	for token := range targetTokens {
		if _, present := evidenceTokens[token]; present {
			totalMatches++
		}
	}
	return expectedMatches >= 1 && totalMatches >= 2
}
