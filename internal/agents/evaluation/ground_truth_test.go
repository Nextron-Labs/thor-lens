package evaluation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEvaluateRequiresDeclaredSeedAndExpectedFactualRelation(t *testing.T) {
	truth := &GroundTruth{
		Version:    1,
		CaseSource: "case.jsonl.gz",
		SeedObjects: []SeedObject{
			{ObjectID: "seed", Label: "seed", Score: 60},
			{ObjectID: "other-seed", Label: "other seed", Score: 80},
		},
		Targets: []Target{{
			ObjectID: "target", Group: "chain", Label: "target",
			ExpectedRelation:        "same Apache origin and web-shell endpoint",
			AcceptableSeedObjectIDs: []string{"seed"},
		}},
	}

	tests := []struct {
		name string
		link LinkEvidence
		want int
	}{
		{name: "declared factual link", link: LinkEvidence{SeedObjectID: "seed", Relationship: "same Apache source log", Reason: "web-shell command"}, want: 1},
		{name: "declared but unacceptable seed", link: LinkEvidence{SeedObjectID: "other-seed", Relationship: "same Apache source log", Reason: "web-shell command"}, want: 0},
		{name: "single generic shared token", link: LinkEvidence{SeedObjectID: "seed", Relationship: "same Apache registry setting"}, want: 0},
		{name: "explicitly unverified", link: LinkEvidence{SeedObjectID: "seed", Relationship: "temporal candidate; relationship requires verification", Reason: "Apache"}, want: 0},
		{name: "wrong relation", link: LinkEvidence{SeedObjectID: "seed", Relationship: "same registry key", Reason: "unrelated setting"}, want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report, err := Evaluate(truth, []Observation{{
				ObjectID: "target", Tags: []string{"correlated"}, Comments: []string{"factual comment"}, Links: []LinkEvidence{test.link},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if report.LinkedHits != test.want {
				t.Fatalf("linked hits = %d, want %d", report.LinkedHits, test.want)
			}
		})
	}
}

func TestGroundTruthRequiresExplicitAcceptableSeeds(t *testing.T) {
	tests := []struct {
		name  string
		seeds []string
		want  string
	}{
		{name: "missing mapping", want: "has no acceptable_seed_object_ids"},
		{name: "undeclared mapping", seeds: []string{"other"}, want: "undeclared acceptable seed"},
		{name: "duplicate mapping", seeds: []string{"seed", "seed"}, want: "repeats acceptable seed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			truth := &GroundTruth{
				Version:     1,
				CaseSource:  "case.jsonl.gz",
				SeedObjects: []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
				Targets: []Target{{
					ObjectID: "target", Group: "chain", Label: "target",
					ExpectedRelation: "same Apache origin", AcceptableSeedObjectIDs: test.seeds,
				}},
			}
			err := truth.Validate()
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate() error = %v, want error containing %q", err, test.want)
			}
		})
	}
}

func TestArnimGroundTruthFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "testdata", "audit", "arnim-laptop-score-shadow-ground-truth.yaml")
	truth, err := LoadGroundTruth(path)
	if err != nil {
		t.Fatalf("LoadGroundTruth() error = %v", err)
	}
	if got, want := len(truth.Targets), 17; got != want {
		t.Fatalf("targets = %d, want %d", got, want)
	}
	if got, want := len(truth.SeedObjects), 6; got != want {
		t.Fatalf("seeds = %d, want %d", got, want)
	}
	if got, want := len(truth.AllowedRelatedObjects), 11; got != want {
		t.Fatalf("allowed related objects = %d, want %d", got, want)
	}
}

func TestArnimGroundTruthPreservesVerifiedCurrentLinks(t *testing.T) {
	path := filepath.Join("..", "..", "..", "testdata", "audit", "arnim-laptop-score-shadow-ground-truth.yaml")
	truth, err := LoadGroundTruth(path)
	if err != nil {
		t.Fatalf("LoadGroundTruth() error = %v", err)
	}
	observations := []Observation{
		{
			ObjectID: "6c08ed35-2f31-41e7-90d0-dd828de7273e",
			Tags:     []string{"webshell-execution"},
			Comments: []string{"Apache access logs capture the silent installation of AnyDesk."},
			Links: []LinkEvidence{{
				SeedObjectID: "0055c2cc-4133-4fff-91d6-1c6f8bd53218",
				Relationship: "related_to_seed",
				Reason:       "WordPress web shell silently installed AnyDesk remote access software.",
				Comment:      "Apache access logs capture the silent installation of AnyDesk.",
			}},
		},
		{
			ObjectID: "000ae5bc-cd93-4b7f-8cbe-9a8d20941c16",
			Tags:     []string{"defense-evasion"},
			Comments: []string{"The web shell queried Get-MpPreference to verify the exclusion added by the seed."},
			Links: []LinkEvidence{{
				SeedObjectID: "65e72305-6efe-476c-8cd2-fd634809394d",
				Relationship: "log_neighborhood_of_compromise",
				Reason:       "Windows Defender exclusion paths queried through the web shell.",
				Comment:      "The web shell queried Get-MpPreference to verify the exclusion added by the seed.",
			}},
		},
		{
			ObjectID: "e893bb98-c2d2-4432-ae29-65124b246087",
			Tags:     []string{"reconnaissance"},
			Comments: []string{"The wp2shell endpoint ran net localgroup administrators before defense evasion."},
			Links: []LinkEvidence{{
				SeedObjectID: "65e72305-6efe-476c-8cd2-fd634809394d",
				Relationship: "log_neighborhood_of_compromise",
				Reason:       "Web shell group enumeration through the same endpoint.",
				Comment:      "The wp2shell endpoint ran net localgroup administrators before defense evasion.",
			}},
		},
	}

	report, err := Evaluate(truth, observations)
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if report.CandidateHits != 3 || report.LinkedHits != 3 {
		t.Fatalf("hits = candidate %d linked %d, want 3 and 3", report.CandidateHits, report.LinkedHits)
	}
}

func TestGroundTruthRejectsDuplicateAllowedRelatedObjects(t *testing.T) {
	tests := []struct {
		name    string
		allowed []AllowedRelatedObject
		want    string
	}{
		{
			name: "duplicate allowed object",
			allowed: []AllowedRelatedObject{
				{ObjectID: "related", Label: "first"},
				{ObjectID: "related", Label: "second"},
			},
			want: "allowed related and allowed related",
		},
		{
			name:    "allowed object duplicates target",
			allowed: []AllowedRelatedObject{{ObjectID: "target", Label: "related"}},
			want:    "allowed related and target",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			truth := &GroundTruth{
				Version:               1,
				CaseSource:            "case.jsonl.gz",
				SeedObjects:           []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
				AllowedRelatedObjects: test.allowed,
				Targets: []Target{{
					ObjectID: "target", Group: "chain", Label: "target",
					ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"},
				}},
			}
			err := truth.Validate()
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate() error = %v, want error containing %q", err, test.want)
			}
		})
	}
}

func TestEvaluateAllowsRelatedAnnotationsWithoutIncreasingRecall(t *testing.T) {
	truth := &GroundTruth{
		Version:               1,
		CaseSource:            "case.jsonl.gz",
		SeedObjects:           []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
		AllowedRelatedObjects: []AllowedRelatedObject{{ObjectID: "related", Label: "supporting evidence"}},
		Targets: []Target{{
			ObjectID: "target", Group: "chain", Label: "target",
			ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"},
		}},
	}
	report, err := Evaluate(truth, []Observation{
		{ObjectID: "related", Tags: []string{"correlated"}, Comments: []string{"Useful supporting evidence"}, Linked: true},
		{ObjectID: "noise", Tags: []string{"suspicious"}, Comments: []string{"Unsupported"}},
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if report.CandidateHits != 0 || report.LinkedHits != 0 || report.CandidateRecall != 0 || report.LinkedRecall != 0 {
		t.Fatalf("allowed related object changed recall metrics: %#v", report)
	}
	if report.UnrelatedAnnotations != 1 {
		t.Fatalf("unrelated annotations = %d, want 1", report.UnrelatedAnnotations)
	}
	if len(report.MissedObjectIDs) != 1 || report.MissedObjectIDs[0] != "target" {
		t.Fatalf("missed object IDs = %v, want [target]", report.MissedObjectIDs)
	}
}

func TestEvaluateCollapsesObjectRowsAndSeparatesLinkedHits(t *testing.T) {
	truth := &GroundTruth{
		Version:     1,
		CaseSource:  "case.jsonl.gz",
		SeedObjects: []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
		Targets: []Target{
			{ObjectID: "target-a", Group: "chain", Label: "A process child", ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"}},
			{ObjectID: "target-b", Group: "chain", Label: "B process child", ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"}},
		},
	}
	report, err := Evaluate(truth, []Observation{
		{ObjectID: "target-a", Tags: []string{"ai-correlated"}},
		{ObjectID: "target-a", Comments: []string{"Linked to seed"}, Links: []LinkEvidence{{
			SeedObjectID: "seed", Relationship: "same process chain", Reason: "process child",
		}}},
		{ObjectID: "target-b", Tags: []string{"needs-review"}, Comments: []string{"Nearby only"}},
		{ObjectID: "noise", Tags: []string{"suspicious"}, Comments: []string{"Unsupported"}},
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if report.CandidateHits != 2 || report.LinkedHits != 1 {
		t.Fatalf("hits = candidate %d linked %d, want 2 and 1", report.CandidateHits, report.LinkedHits)
	}
	if report.UnrelatedAnnotations != 1 {
		t.Fatalf("unrelated annotations = %d, want 1", report.UnrelatedAnnotations)
	}
	if got := report.Groups["chain"]; got.Targets != 2 || got.LinkedHits != 1 || got.Recall != 0.5 {
		t.Fatalf("group result = %#v", got)
	}
	if report.Passed {
		t.Fatal("report unexpectedly passed with one unrelated annotation and default maximum zero")
	}
}

const minimalGroundTruthYAML = `
version: 1
case_source: case.jsonl.gz
seed_objects:
  - object_id: seed
    label: seed
targets:
  - object_id: target
    group: chain
    label: target
    expected_relation: same process chain
    acceptable_seed_object_ids: [seed]
evaluation:
  success_criteria:
    minimum_target_recall: 0.5
`

func writeGroundTruthFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ground-truth.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadGroundTruthRejectsUnknownKeys(t *testing.T) {
	if _, err := LoadGroundTruth(writeGroundTruthFile(t, minimalGroundTruthYAML)); err != nil {
		t.Fatalf("LoadGroundTruth() rejected the valid baseline: %v", err)
	}
	tests := []struct {
		name string
		old  string
		new  string
		key  string // the misspelled key that the error must name
	}{
		{name: "misspelled success criterion", old: "minimum_target_recall", new: "minimum_target_recal", key: "minimum_target_recal"},
		{name: "unknown evaluation key", old: "evaluation:\n", new: "evaluation:\n  report_groups_seperately: true\n", key: "report_groups_seperately"},
		{name: "unknown target key", old: "    group: chain\n", new: "    group: chain\n    expected_realtion: x\n", key: "expected_realtion"},
		{name: "unknown top-level key", old: "version: 1\n", new: "version: 1\ndescripton: typo\n", key: "descripton"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			content := strings.Replace(minimalGroundTruthYAML, test.old, test.new, 1)
			if content == minimalGroundTruthYAML {
				t.Fatalf("test bug: %q not found in the baseline", test.old)
			}
			_, err := LoadGroundTruth(writeGroundTruthFile(t, content))
			if err == nil || !strings.Contains(err.Error(), test.key) {
				t.Fatalf("LoadGroundTruth() error = %v, want an error naming %q", err, test.key)
			}
		})
	}
}

// The committed example sets keys that Evaluate accepts but does not act on.
// Strict decoding must keep loading them, or ground-truth files written from
// the example would stop working.
func TestLoadGroundTruthStrictDecodingAcceptsCommittedFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "testdata", "audit", "arnim-laptop-score-shadow-ground-truth.yaml")
	truth, err := LoadGroundTruth(path)
	if err != nil {
		t.Fatalf("LoadGroundTruth() error = %v", err)
	}
	spec := truth.Evaluation
	if len(spec.EventHitRequires) != 2 || !spec.CollapseDuplicateTimeKinds || !spec.ReportGroupsSeparately {
		t.Fatalf("evaluation keys were not decoded: %#v", spec)
	}
}

func TestLoadGroundTruthEmptyFileIsRejectedByValidation(t *testing.T) {
	_, err := LoadGroundTruth(writeGroundTruthFile(t, ""))
	if err == nil || !strings.Contains(err.Error(), "unsupported ground-truth version") {
		t.Fatalf("LoadGroundTruth() error = %v, want an unsupported-version error", err)
	}
}

func TestEvaluateReportSerializesEmptyListsAsArrays(t *testing.T) {
	truth := &GroundTruth{
		Version:     1,
		CaseSource:  "case.jsonl.gz",
		SeedObjects: []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
		Targets: []Target{{
			ObjectID: "target", Group: "chain", Label: "target",
			ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"},
		}},
	}
	report, err := Evaluate(truth, []Observation{{
		ObjectID: "target", Tags: []string{"correlated"}, Comments: []string{"factual comment"},
		Links: []LinkEvidence{{SeedObjectID: "seed", Relationship: "same process chain", Reason: "process child"}},
	}})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if report.LinkedHits != 1 {
		t.Fatalf("linked hits = %d, want 1 so that nothing is missed or unlinked", report.LinkedHits)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	for _, key := range []string{"missed_object_ids", "unlinked_object_ids"} {
		if got := string(fields[key]); got != "[]" {
			t.Errorf("%s = %q, want []; report JSON: %s", key, got, encoded)
		}
	}
}

func TestEvaluateListsCandidateHitsWithoutExpectedLink(t *testing.T) {
	target := func(objectID string) Target {
		return Target{
			ObjectID: objectID, Group: "chain", Label: objectID + " process child",
			ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"seed"},
		}
	}
	truth := &GroundTruth{
		Version:     1,
		CaseSource:  "case.jsonl.gz",
		SeedObjects: []SeedObject{{ObjectID: "seed", Label: "seed", Score: 60}},
		Targets:     []Target{target("linked"), target("nearby-b"), target("wrong-seed"), target("nearby-a"), target("unseen")},
	}
	report, err := Evaluate(truth, []Observation{
		{ObjectID: "linked", Tags: []string{"correlated"}, Comments: []string{"Same chain"}, Links: []LinkEvidence{{
			SeedObjectID: "seed", Relationship: "same process chain", Reason: "process child",
		}}},
		// Candidate hits: tagged and commented, but without a satisfied link.
		{ObjectID: "nearby-b", Tags: []string{"needs-review"}, Comments: []string{"Nearby only"}},
		{ObjectID: "nearby-a", Tags: []string{"needs-review"}, Comments: []string{"Nearby only"}},
		{ObjectID: "wrong-seed", Tags: []string{"correlated"}, Comments: []string{"Same chain"}, Links: []LinkEvidence{{
			SeedObjectID: "other-seed", Relationship: "same process chain", Reason: "process child",
		}}},
		// Not a candidate: a tag alone does not make a hit.
		{ObjectID: "unseen", Tags: []string{"needs-review"}},
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if report.CandidateHits != 4 || report.LinkedHits != 1 {
		t.Fatalf("hits = candidate %d linked %d, want 4 and 1", report.CandidateHits, report.LinkedHits)
	}
	if want := []string{"nearby-a", "nearby-b", "wrong-seed"}; !slices.Equal(report.UnlinkedObjectIDs, want) {
		t.Fatalf("unlinked object IDs = %v, want %v", report.UnlinkedObjectIDs, want)
	}
	if want := []string{"unseen"}; !slices.Equal(report.MissedObjectIDs, want) {
		t.Fatalf("missed object IDs = %v, want %v", report.MissedObjectIDs, want)
	}
}

func TestEvaluateDoesNotCountRootSeedTriageAsUnrelatedCorrelation(t *testing.T) {
	truth := &GroundTruth{
		Version:     1,
		CaseSource:  "case.jsonl.gz",
		SeedObjects: []SeedObject{{ObjectID: "declared-seed", Label: "declared", Score: 60}},
		Targets: []Target{{
			ObjectID: "target", Group: "chain", Label: "target process child",
			ExpectedRelation: "same process chain", AcceptableSeedObjectIDs: []string{"declared-seed"},
		}},
	}
	report, err := Evaluate(truth, []Observation{
		{ObjectID: "other-root", RootSeed: true, Tags: []string{"false-positive"}, Comments: []string{"Benign root finding"}},
		{ObjectID: "unsupported-child", Tags: []string{"suspicious"}, Comments: []string{"Unsupported child"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.UnrelatedAnnotations != 1 {
		t.Fatalf("unrelated annotations = %d, want only unsupported child", report.UnrelatedAnnotations)
	}
}
