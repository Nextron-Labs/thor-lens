package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// These tests pin the relation ladders of the engine: the proof a
// score-shadow child gets, the order in which a queued child's lineage gives
// way to a stronger one, and how context links are ranked, described and
// admitted by deterministic discovery.

func TestScoreShadowProofOfEveryRelation(t *testing.T) {
	seed := seedAssignmentTestEvent("seed", "process", 0, `{"image":"/opt/acmetool/bin/acme-agent.exe","hash":"0123456789abcdef0123456789abcdef"}`)
	seed.Entity = "svc-acmetool"
	logSeed := seedAssignmentTestEvent("log-seed", "log line", 0, `{"line_index":100,"line":"GET /index.php"}`)
	logSeed.RawReferences = `[{"target_id":"File:/var/log/apache2/access.log","relation_name":"origin"}]`

	tests := []struct {
		name      string
		seed      mcpclient.Event
		candidate func() mcpclient.Event
	}{
		{"reference", seed, func() mcpclient.Event {
			candidate := seedAssignmentTestEvent("candidate", "file", 72*time.Hour, `{}`)
			candidate.RawReferences = `[{"target_id":"object-seed","relation_name":"parent"}]`
			return candidate
		}},
		{"object", seed, func() mcpclient.Event {
			candidate := seedAssignmentTestEvent("candidate", "file", 72*time.Hour, `{}`)
			candidate.ObjectID = seed.ObjectID
			return candidate
		}},
		{"source log", logSeed, func() mcpclient.Event {
			candidate := seedAssignmentTestEvent("candidate", "log line", 72*time.Hour, `{"line_index":104,"line":"GET /shell.php"}`)
			candidate.RawReferences = logSeed.RawReferences
			return candidate
		}},
		{"artifact path", seed, func() mcpclient.Event {
			return seedAssignmentTestEvent("candidate", "file", 72*time.Hour, `{"path":"/opt/acmetool/bin/acme-agent.exe"}`)
		}},
		{"entity", seed, func() mcpclient.Event {
			candidate := seedAssignmentTestEvent("candidate", "process", 72*time.Hour, `{}`)
			candidate.Entity = seed.Entity
			return candidate
		}},
		{"tool artifact", seed, func() mcpclient.Event {
			return seedAssignmentTestEvent("candidate", "file", 5*time.Minute, `{"md5":"0123456789ABCDEF0123456789ABCDEF"}`)
		}},
		{"time", seed, func() mcpclient.Event {
			return seedAssignmentTestEvent("candidate", "process", 5*time.Minute, `{}`)
		}},
		{"other scan", seed, func() mcpclient.Event {
			candidate := seedAssignmentTestEvent("candidate", "file", 0, `{"path":"/opt/acmetool/bin/acme-agent.exe"}`)
			candidate.ScanID = "other-scan"
			return candidate
		}},
		{"nothing", seed, func() mcpclient.Event {
			return seedAssignmentTestEvent("candidate", "process", 72*time.Hour, `{}`)
		}},
	}
	family := scenario.ScoreShadowCandidateFamily{ID: "acme"}
	var got []string
	for _, test := range tests {
		seed, candidate := test.seed, test.candidate()
		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, family)
		got = append(got, fmt.Sprintf("%s: %s strength=%d verified=%t temporal=%t", test.name,
			proof.RelationType, proof.Strength, proof.Verified, proof.TemporalOnly))
	}

	assertLineageGolden(t, got, []string{
		`reference: direct_reference strength=700 verified=true temporal=false`,
		`object: same_object strength=650 verified=true temporal=false`,
		`source log: same_source_log strength=600 verified=true temporal=false`,
		`artifact path: shared_artifact_path strength=550 verified=true temporal=false`,
		`entity: same_entity strength=450 verified=true temporal=false`,
		`tool artifact: tool_artifact strength=400 verified=true temporal=false`,
		`time: temporal_proximity strength=50 verified=false temporal=true`,
		`other scan: family_match strength=0 verified=false temporal=false`,
		`nothing: family_match strength=0 verified=false temporal=false`,
	})
}

// TestScoreShadowPromotionOrderOfRelations pins, for every pair of relation
// types, whether a new lineage replaces a queued child's lineage: one row per
// queued relation, one column per new relation, "+" where the new one wins.
func TestScoreShadowPromotionOrderOfRelations(t *testing.T) {
	relations := []string{
		scoreShadowRelationDirectReference, scoreShadowRelationSameObject, scoreShadowRelationSameSourceLog,
		scoreShadowRelationSharedArtifact, scoreShadowRelationSameEntity, scoreShadowRelationToolArtifact,
		scoreShadowRelationFamilyMatch, discoveryRelationLiteralMatch, "", scoreShadowRelationTemporal,
	}
	lineage := func(relationType string) Lineage {
		return Lineage{
			SeedEventID: "seed", ParentEventID: "parent", Relationship: "engine relationship",
			RelationType: relationType, EvidenceEventIDs: []string{"seed", "parent", "child"},
		}
	}
	var got []string
	for _, queuedRelation := range relations {
		var row strings.Builder
		for _, newRelation := range relations {
			queued := &TodoItem{EventID: "child", Lineage: lineage(queuedRelation)}
			if scoreShadowLineagePromotionIsStronger(queued, TodoItem{EventID: "child", Lineage: lineage(newRelation)}) {
				row.WriteByte('+')
			} else {
				row.WriteByte('.')
			}
		}
		label := queuedRelation
		if label == "" {
			label = "(none)"
		}
		got = append(got, fmt.Sprintf("%-23s %s", label, row.String()))
	}

	assertLineageGolden(t, got, []string{
		`direct_reference        ..........`,
		`same_object             +.........`,
		`same_source_log         ++........`,
		`shared_artifact_path    +++.......`,
		`same_entity             ++++......`,
		`tool_artifact           +++++.....`,
		`family_match            ++++++....`,
		`discovery_literal_match ++++++....`,
		`(none)                  ++++++....`,
		`temporal_proximity      +++++++++.`,
	})
}

// TestContextRelationLaddersOnDirectAndMatchedLinks pins how one context
// candidate is ranked and described as context of its parent, and whether
// deterministic discovery admits it as a direct reference, for each way the
// related-events search can mark it as linked.
func TestContextRelationLaddersOnDirectAndMatchedLinks(t *testing.T) {
	tests := []struct {
		name       string
		direct     bool
		matchTypes []string
		otherScan  bool
		sameObject bool
	}{
		{name: "direct", direct: true},
		{name: "direct from another scan", direct: true, otherScan: true},
		{name: "direct explicit reference from another scan", direct: true, matchTypes: []string{"reverse_reference"}, otherScan: true},
		{name: "direct shared container from another scan", direct: true, matchTypes: []string{"shared_reference_target"}, otherScan: true},
		{name: "direct shared container", direct: true, matchTypes: []string{"shared_reference_target"}},
		{name: "explicit reference from another scan", matchTypes: []string{"source_reference_target"}, otherScan: true},
		{name: "shared container", matchTypes: []string{"shared_reference_target"}},
		{name: "shared container and entity", matchTypes: []string{"shared_reference_target", "same_entity"}},
		{name: "entity match", matchTypes: []string{"same_entity"}},
		{name: "entity match from another scan", matchTypes: []string{"same_entity"}, otherScan: true},
		{name: "same object", sameObject: true},
		{name: "no link"},
	}
	policy := discoveryGatePolicy()
	parent := discoveryGateEvent("parent", `registry:HKCU\\CurrentVersion\\Run\\parent`)
	var got []string
	for _, test := range tests {
		candidate := discoveryGateEvent("child", `registry:HKCU\\CurrentVersion\\Run\\child`)
		candidate.Direct, candidate.MatchTypes = test.direct, test.matchTypes
		if test.otherScan {
			candidate.ScanID = "scan-b"
		}
		if test.sameObject {
			candidate.ObjectID = parent.ObjectID
		}
		engine := newDeterministicDiscoveryTestEngine(&discoveryGateMutationClient{}, discoveryGateModel(), policy)
		if !engine.queueDeterministicDiscoveryRoot(parent, policy.Families[0], policy.Families[0].Queries[0], -1000) {
			t.Fatal("queueDeterministicDiscoveryRoot() = false, want the admitted parent")
		}
		admitted := "refused"
		if admission, ok := engine.buildDeterministicDiscoveryDescendantAdmission(&parent, &candidate); ok {
			admitted = fmt.Sprintf("%s %d %q", admission.RelationType, admission.Strength, admission.Relationship)
		}
		got = append(got, fmt.Sprintf("%s: rank=%d %q; discovery %s", test.name,
			contextLinkStrength(&parent, &candidate), describeContextRelationship(&parent, &candidate), admitted))
	}

	assertLineageGolden(t, got, []string{
		`direct: rank=7 "direct/reference relationship to parent event parent"; discovery direct_reference 700 "direct/reference relationship to admitted parent event parent"`,
		`direct from another scan: rank=7 "direct/reference relationship to parent event parent"; discovery direct_reference 700 "direct/reference relationship to admitted parent event parent"`,
		`direct explicit reference from another scan: rank=7 "direct/reference relationship to parent event parent"; discovery direct_reference 700 "direct/reference relationship to admitted parent event parent"`,
		`direct shared container from another scan: rank=0 "shared characteristic across different source scans; not sufficient to establish a forensic relationship"; discovery refused`,
		`direct shared container: rank=7 "direct/reference relationship to parent event parent"; discovery direct_reference 700 "direct/reference relationship to admitted parent event parent"`,
		`explicit reference from another scan: rank=6 "direct/reference relationship to parent event parent"; discovery refused`,
		`shared container: rank=0 "shared evidence-container reference with parent event parent; not sufficient to establish a factual relationship"; discovery refused`,
		`shared container and entity: rank=6 "direct/reference relationship to parent event parent"; discovery refused`,
		`entity match: rank=6 "direct/reference relationship to parent event parent"; discovery refused`,
		`entity match from another scan: rank=0 "shared characteristic across different source scans; not sufficient to establish a forensic relationship"; discovery refused`,
		`same object: rank=4 "same underlying object as parent event parent"; discovery same_object 650 "same underlying object registry:HKCU\\\\CurrentVersion\\\\Run\\\\parent as seed parent"`,
		`no link: rank=1 "related context discovered from parent event parent"; discovery refused`,
	})
}
