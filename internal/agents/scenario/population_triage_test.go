package scenario

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
)

const populationTriageScenario = `
id: hosts
name: Hosts
mission: Triage the hosts.
population_triage:
  seed_min_score: 60
`

func TestPopulationTriagePolicyIsParsedStrictly(t *testing.T) {
	scenario, err := ParseScenario([]byte(populationTriageScenario + `  max_findings: 25
  rare_max_hosts: 3
  common_min_share: 0.75
  max_events_per_finding: 4
  max_common_findings: 5
`))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	policy := scenario.PopulationTriage
	if policy == nil || policy.SeedMinScore != 60 || policy.MaxFindings != 25 || policy.RareMaxHosts != 3 ||
		policy.CommonMinShare != 0.75 || policy.MaxEventsPerFinding != 4 || policy.MaxCommonFindings != 5 {
		t.Fatalf("population_triage = %+v", policy)
	}

	if _, err := ParseScenario([]byte(populationTriageScenario + "  rare_hosts: 2\n")); err == nil || !strings.Contains(err.Error(), "rare_hosts") {
		t.Fatalf("a misspelled field parsed: %v", err)
	}
}

func TestPopulationTriageValidationNamesTheField(t *testing.T) {
	valid := func() *Scenario {
		return &Scenario{ID: "hosts", Name: "Hosts", Mission: "Triage the hosts.", PopulationTriage: &PopulationTriageConfig{SeedMinScore: 60}}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("a policy with defaults is invalid: %v", err)
	}
	for name, test := range map[string]struct {
		change func(*Scenario)
		want   string
	}{
		"no seed score":        {func(s *Scenario) { s.PopulationTriage.SeedMinScore = 0 }, "population_triage.seed_min_score must be between 1 and 100"},
		"seed score above 100": {func(s *Scenario) { s.PopulationTriage.SeedMinScore = 101 }, "population_triage.seed_min_score must be between 1 and 100"},
		"negative findings":    {func(s *Scenario) { s.PopulationTriage.MaxFindings = -1 }, "population_triage.max_findings must be between 0 and 500"},
		"too many findings":    {func(s *Scenario) { s.PopulationTriage.MaxFindings = 501 }, "population_triage.max_findings must be between 0 and 500"},
		"too many rare hosts":  {func(s *Scenario) { s.PopulationTriage.RareMaxHosts = 51 }, "population_triage.rare_max_hosts must be between 0 and 50"},
		"too many events":      {func(s *Scenario) { s.PopulationTriage.MaxEventsPerFinding = 11 }, "population_triage.max_events_per_finding must be between 0 and 10"},
		"too many common":      {func(s *Scenario) { s.PopulationTriage.MaxCommonFindings = 101 }, "population_triage.max_common_findings must be between 0 and 100"},
		"share above one":      {func(s *Scenario) { s.PopulationTriage.CommonMinShare = 1.5 }, "population_triage.common_min_share must be between 0 and 1"},
		"negative share":       {func(s *Scenario) { s.PopulationTriage.CommonMinShare = -0.1 }, "population_triage.common_min_share must be between 0 and 1"},
		"share not a number":   {func(s *Scenario) { s.PopulationTriage.CommonMinShare = math.NaN() }, "population_triage.common_min_share must be between 0 and 1"},
		"with score shadow": {func(s *Scenario) { s.ScoreShadow = &ScoreShadowConfig{SeedMinScore: 60, ChildMaxScore: 20} },
			"population_triage excludes score_shadow and deterministic_discovery"},
		"with deterministic discovery": {func(s *Scenario) {
			s.DeterministicDiscovery = &DeterministicDiscoveryConfig{Families: []DeterministicDiscoveryFamily{{
				ID: "f", Quota: 1, Queries: []DeterministicDiscoveryQuery{{Text: "x"}}, MatchTerms: []string{"x"},
			}}}
		}, "population_triage excludes score_shadow and deterministic_discovery"},
	} {
		scenario := valid()
		test.change(scenario)
		if err := scenario.Validate(); err == nil || err.Error() != test.want {
			t.Errorf("%s: Validate() = %v, want %q", name, err, test.want)
		}
	}
}

// The built-in scenario states the policy it relies on and tells the model
// how to read prevalence in both directions.
func TestBuiltInMultiHostTriageScenario(t *testing.T) {
	scenario, err := LoadScenario(filepath.Join("..", "..", "..", "scenarios", "built-in", "multi-host-outlier-triage.yaml"))
	if err != nil {
		t.Fatalf("LoadScenario() error = %v", err)
	}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	policy := scenario.PopulationTriage
	if policy == nil || policy.SeedMinScore != 60 || policy.MaxFindings != 40 || policy.RareMaxHosts != 2 || policy.CommonMinShare != 0.5 {
		t.Fatalf("built-in population_triage = %+v", policy)
	}
	mission := strings.ToLower(scenario.Mission)
	for _, rule := range []string{
		"it does not say that this event is malicious in this environment",
		"common does not mean harmless and rare does not mean malicious",
		"do not tag a finding only because it is rare",
		"do not guess how common it is",
		"that is an acceptable result",
	} {
		if !strings.Contains(mission, rule) {
			t.Errorf("built-in mission does not include %q", rule)
		}
	}
}
