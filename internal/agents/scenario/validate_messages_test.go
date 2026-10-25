package scenario

import "testing"

// The tables in this file, in deterministic_discovery_test.go and in
// score_shadow_test.go pin every message Validate returns, byte for byte.
// Each case breaks one rule of an otherwise valid scenario.

// assertValidateError fails the test unless Validate returns exactly want.
func assertValidateError(t *testing.T, scenario *Scenario, want string) {
	t.Helper()
	err := scenario.Validate()
	if err == nil || err.Error() != want {
		t.Fatalf("Validate() error = %v, want %q", err, want)
	}
}

func validMissionScenario() *Scenario {
	return &Scenario{ID: "mission", Name: "Mission", Mission: "Review the case."}
}

func TestValidateScenarioMessages(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Scenario)
		wantErr string
	}{
		{
			name:    "no id",
			mutate:  func(s *Scenario) { s.ID = "" },
			wantErr: "scenario id is required",
		},
		{
			name:    "no name",
			mutate:  func(s *Scenario) { s.Name = "" },
			wantErr: "scenario name is required",
		},
		{
			name:    "unknown annotation context",
			mutate:  func(s *Scenario) { s.AnnotationContext = "strong_context" },
			wantErr: "annotation_context must be one of: all, human_only, none",
		},
		{
			name: "both candidate policies",
			mutate: func(s *Scenario) {
				s.ScoreShadow = &ScoreShadowConfig{}
				s.DeterministicDiscovery = &DeterministicDiscoveryConfig{}
			},
			wantErr: "score_shadow and deterministic_discovery are mutually exclusive",
		},
		{
			name:    "no mission",
			mutate:  func(s *Scenario) { s.Mission = "" },
			wantErr: "scenario must have a 'mission' field",
		},
		{
			name:    "max_runtime that does not parse",
			mutate:  func(s *Scenario) { s.Limits = &ScenarioLimits{MaxRuntime: "not-a-duration"} },
			wantErr: `invalid max_runtime format: time: invalid duration "not-a-duration"`,
		},
		{
			name:    "max_runtime without a unit",
			mutate:  func(s *Scenario) { s.Limits = &ScenarioLimits{MaxRuntime: "10"} },
			wantErr: `invalid max_runtime format: time: missing unit in duration "10"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scenario := validMissionScenario()
			test.mutate(scenario)
			assertValidateError(t, scenario, test.wantErr)
		})
	}
}

// Every runner refuses a scenario without a mission, and the mission engine
// does not run steps, so steps alone are not a runnable scenario.
func TestValidateRefusesStepsWithoutAMission(t *testing.T) {
	stepsOnly := validLegacyStepsScenario()
	stepsOnly.Mission = ""
	assertValidateError(t, stepsOnly, "step-based scenarios are not implemented; use a mission-based scenario")

	scoreShadowSteps := validScoreShadowScenario()
	scoreShadowSteps.Mission = ""
	scoreShadowSteps.Steps = validLegacyStepsScenario().Steps
	assertValidateError(t, scoreShadowSteps, "step-based scenarios are not implemented; use a mission-based scenario")
}

// max_runtime is checked whenever it is set, not only beside a mission.
func TestValidateChecksMaxRuntimeWithoutAMission(t *testing.T) {
	stepsOnly := validLegacyStepsScenario()
	stepsOnly.Mission = ""
	stepsOnly.Limits = &ScenarioLimits{MaxTotalActions: 10, MaxRuntime: "not-a-duration"}
	assertValidateError(t, stepsOnly, `invalid max_runtime format: time: invalid duration "not-a-duration"`)

	noMission := validMissionScenario()
	noMission.Mission = ""
	noMission.Limits = &ScenarioLimits{MaxRuntime: "not-a-duration"}
	assertValidateError(t, noMission, `invalid max_runtime format: time: invalid duration "not-a-duration"`)
}

// Goal IDs follow the rule of family IDs: required, and unique ignoring case
// and surrounding whitespace.
func TestValidateGoalIDs(t *testing.T) {
	tests := []struct {
		name    string
		goals   []ScenarioGoal
		wantErr string
	}{
		{
			name:    "no id",
			goals:   []ScenarioGoal{{Description: "Find persistence"}},
			wantErr: "goals[0].id is required",
		},
		{
			name:    "blank id",
			goals:   []ScenarioGoal{{ID: "find"}, {ID: " \t"}},
			wantErr: "goals[1].id is required",
		},
		{
			name:    "duplicate id",
			goals:   []ScenarioGoal{{ID: "find"}, {ID: "report"}, {ID: "find"}},
			wantErr: `goal id "find" is duplicated`,
		},
		{
			name:    "duplicate ignoring case and blanks",
			goals:   []ScenarioGoal{{ID: "find"}, {ID: " FIND "}},
			wantErr: `goal id " FIND " is duplicated`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scenario := validMissionScenario()
			scenario.Goals = test.goals
			assertValidateError(t, scenario, test.wantErr)
		})
	}

	scenario := validMissionScenario()
	scenario.Goals = []ScenarioGoal{{ID: "find"}, {ID: "find-more"}, {ID: "report"}}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() with distinct goal IDs error = %v", err)
	}
}

// Zero and negative durations select the runtime default, so they validate.
func TestValidateAcceptsMaxRuntimeThatSelectsTheDefault(t *testing.T) {
	for _, maxRuntime := range []string{"", "0s", "-5m", "10m", "1h30m"} {
		scenario := validMissionScenario()
		scenario.Limits = &ScenarioLimits{MaxRuntime: maxRuntime}
		if err := scenario.Validate(); err != nil {
			t.Errorf("Validate() with max_runtime %q error = %v", maxRuntime, err)
		}
	}
}

// validLegacyStepsScenario holds a mission and one valid step of each legacy
// type. The mission engine does not run steps, but Validate still checks them.
func validLegacyStepsScenario() *Scenario {
	scenario := validMissionScenario()
	scenario.Steps = []Step{
		{Type: "query", Name: "find", MCPTool: "search_events", OutputVar: "events"},
		{Type: "expand", Name: "widen", InputVar: "events", MCPTool: "get_events_around_time", OutputVar: "context"},
		{Type: "decide", Name: "judge", InputVar: "context", OutputVar: "verdicts", Method: "llm", LLM: &LLMStepConfig{}},
		{Type: "act", Name: "tag", InputVar: "verdicts", Actions: []ActionRule{{When: "suspicious", Tags: []string{"suspicious"}}}},
		{Type: "report", Name: "write", OutputFile: "report.md"},
	}
	return scenario
}

func TestValidateAcceptsValidLegacyStepsBesideAMission(t *testing.T) {
	scenario := validLegacyStepsScenario()
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	scenario.Steps[2].Method = "deterministic"
	scenario.Steps[2].LLM = nil
	scenario.Steps[2].Deterministic = &DeterministicStepConfig{}
	if err := scenario.Validate(); err != nil {
		t.Fatalf("Validate() with a deterministic decide step error = %v", err)
	}
}

func TestValidateLegacyStepMessages(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Scenario)
		wantErr string
	}{
		{
			name:    "no type",
			mutate:  func(s *Scenario) { s.Steps[0].Type = "" },
			wantErr: "step 1: type is required",
		},
		{
			name:    "unknown type",
			mutate:  func(s *Scenario) { s.Steps[1].Type = "search" },
			wantErr: "step 2: invalid type 'search' (must be one of: query, expand, decide, act, report)",
		},
		{
			name:    "no name",
			mutate:  func(s *Scenario) { s.Steps[4].Name = "" },
			wantErr: "step 5: name is required",
		},
		{
			name:    "query without mcp_tool",
			mutate:  func(s *Scenario) { s.Steps[0].MCPTool = "" },
			wantErr: "step 1 (find): mcp_tool is required for query steps",
		},
		{
			name:    "query without output_var",
			mutate:  func(s *Scenario) { s.Steps[0].OutputVar = "" },
			wantErr: "step 1 (find): output_var is required for query steps",
		},
		{
			name:    "expand without input_var",
			mutate:  func(s *Scenario) { s.Steps[1].InputVar = "" },
			wantErr: "step 2 (widen): input_var is required for expand steps",
		},
		{
			name:    "expand without mcp_tool",
			mutate:  func(s *Scenario) { s.Steps[1].MCPTool = "" },
			wantErr: "step 2 (widen): mcp_tool is required for expand steps",
		},
		{
			name:    "expand without output_var",
			mutate:  func(s *Scenario) { s.Steps[1].OutputVar = "" },
			wantErr: "step 2 (widen): output_var is required for expand steps",
		},
		{
			name:    "decide without input_var",
			mutate:  func(s *Scenario) { s.Steps[2].InputVar = "" },
			wantErr: "step 3 (judge): input_var is required for decide steps",
		},
		{
			name:    "decide without output_var",
			mutate:  func(s *Scenario) { s.Steps[2].OutputVar = "" },
			wantErr: "step 3 (judge): output_var is required for decide steps",
		},
		{
			name:    "decide without method",
			mutate:  func(s *Scenario) { s.Steps[2].Method = "" },
			wantErr: "step 3 (judge): method is required for decide steps (llm or deterministic)",
		},
		{
			name:    "llm decide without llm config",
			mutate:  func(s *Scenario) { s.Steps[2].LLM = nil },
			wantErr: "step 3 (judge): llm config is required when method is 'llm'",
		},
		{
			name:    "deterministic decide without deterministic config",
			mutate:  func(s *Scenario) { s.Steps[2].Method = "deterministic" },
			wantErr: "step 3 (judge): deterministic config is required when method is 'deterministic'",
		},
		{
			name:    "act without input_var",
			mutate:  func(s *Scenario) { s.Steps[3].InputVar = "" },
			wantErr: "step 4 (tag): input_var is required for act steps",
		},
		{
			name:    "act without actions",
			mutate:  func(s *Scenario) { s.Steps[3].Actions = nil },
			wantErr: "step 4 (tag): actions are required for act steps",
		},
		{
			name:    "report without output_file",
			mutate:  func(s *Scenario) { s.Steps[4].OutputFile = "" },
			wantErr: "step 5 (write): output_file is required for report steps",
		},
		{
			// A mission's limits are checked before its steps.
			name: "max_runtime before steps",
			mutate: func(s *Scenario) {
				s.Limits = &ScenarioLimits{MaxRuntime: "soon"}
				s.Steps[0].Type = ""
			},
			wantErr: `invalid max_runtime format: time: invalid duration "soon"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scenario := validLegacyStepsScenario()
			test.mutate(scenario)
			assertValidateError(t, scenario, test.wantErr)
		})
	}
}
