package scenario

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Scenario represents a complete investigation scenario
type Scenario struct {
	ID          string             `yaml:"id" json:"id"`
	Name        string             `yaml:"name" json:"name"`
	Description string             `yaml:"description" json:"description"`
	Version     string             `yaml:"version" json:"version"`
	Limits      *ScenarioLimits    `yaml:"limits,omitempty" json:"limits,omitempty"`
	Goals       []ScenarioGoal     `yaml:"goals,omitempty" json:"goals,omitempty"`
	Mission     string             `yaml:"mission,omitempty" json:"mission,omitempty"`
	Tagging     map[string]TagRule `yaml:"tagging,omitempty" json:"tagging,omitempty"`
	Steps       []Step             `yaml:"steps,omitempty" json:"steps,omitempty"`
}

// ScenarioGoal represents a specific objective to achieve
type ScenarioGoal struct {
	ID              string `yaml:"id" json:"id"`
	Description     string `yaml:"description" json:"description"`
	SuccessCriteria string `yaml:"success_criteria" json:"success_criteria"`
}

// ScenarioLimits holds limits specific to this scenario
type ScenarioLimits struct {
	MaxEventsPerStep     int    `yaml:"max_events_per_step" json:"max_events_per_step"`
	MaxTotalActions      int    `yaml:"max_total_actions" json:"max_total_actions"`
	MaxRuntime           string `yaml:"max_runtime,omitempty" json:"max_runtime,omitempty"` // e.g., "8m", "1h"
	MaxSteps             int    `yaml:"max_steps,omitempty" json:"max_steps,omitempty"`
	MaxLLMCalls          int    `yaml:"max_llm_calls,omitempty" json:"max_llm_calls,omitempty"`
	MaxDepth             int    `yaml:"max_depth,omitempty" json:"max_depth,omitempty"`                           // how deep to follow links/references/entities
	SkipPatternThreshold int    `yaml:"skip_pattern_threshold,omitempty" json:"skip_pattern_threshold,omitempty"` // Skip after N similar findings
}

// ParseMaxRuntime parses the max_runtime string into a time.Duration
func (sl *ScenarioLimits) ParseMaxRuntime() (time.Duration, error) {
	if sl == nil || sl.MaxRuntime == "" {
		return 0, nil
	}
	return time.ParseDuration(sl.MaxRuntime)
}

// TagRule defines how to tag events based on verdict
type TagRule struct {
	Tags     []string `yaml:"tags"`
	Bookmark bool     `yaml:"bookmark,omitempty"`
	Comment  string   `yaml:"comment,omitempty"`
}

// Step represents a single step in the scenario pipeline
type Step struct {
	Type      string                 `yaml:"type"` // query, expand, decide, act, report
	Name      string                 `yaml:"name"`
	InputVar  string                 `yaml:"input_var,omitempty"`
	OutputVar string                 `yaml:"output_var,omitempty"`
	MCPTool   string                 `yaml:"mcp_tool,omitempty"`
	Params    map[string]interface{} `yaml:"params,omitempty"`
	PerEvent  bool                   `yaml:"per_event,omitempty"`
	Method    string                 `yaml:"method,omitempty"` // llm or deterministic

	// LLM-based decision
	LLM *LLMStepConfig `yaml:"llm,omitempty"`

	// Deterministic rules
	Deterministic *DeterministicStepConfig `yaml:"deterministic,omitempty"`

	// Action configuration
	Actions    []ActionRule `yaml:"actions,omitempty"`
	MaxActions int          `yaml:"max_actions,omitempty"`

	// Report configuration
	Format     string `yaml:"format,omitempty"` // markdown or json
	OutputFile string `yaml:"output_file,omitempty"`
	Template   string `yaml:"template,omitempty"`
}

// LLMStepConfig holds LLM-specific configuration
type LLMStepConfig struct {
	Provider  string                 `yaml:"provider"`
	Prompt    string                 `yaml:"prompt"`
	Schema    map[string]interface{} `yaml:"schema"`
	MaxEvents int                    `yaml:"max_events,omitempty"`
	Redaction *RedactionConfig       `yaml:"redaction,omitempty"`
}

// RedactionConfig holds redaction settings for LLM
type RedactionConfig struct {
	StripHostnames bool `yaml:"strip_hostnames"`
	StripUsernames bool `yaml:"strip_usernames"`
	StripPaths     bool `yaml:"strip_paths"`
	StripIPs       bool `yaml:"strip_ips"`
}

// DeterministicStepConfig holds deterministic rule configuration
type DeterministicStepConfig struct {
	Rules []DeterministicRule `yaml:"rules"`
}

// DeterministicRule defines a single deterministic rule
type DeterministicRule struct {
	Condition string `yaml:"condition"`
	Verdict   string `yaml:"verdict"`
}

// ActionRule defines when and how to apply actions
type ActionRule struct {
	When     string   `yaml:"when"`
	Tags     []string `yaml:"tags,omitempty"`
	Bookmark bool     `yaml:"bookmark,omitempty"`
	Comment  string   `yaml:"comment,omitempty"`
}

// ScenarioInfo represents metadata about a scenario (for API responses)
type ScenarioInfo struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Steps       int    `json:"steps"`
}

// LoadScenario loads a scenario from a YAML file
func LoadScenario(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read scenario file: %w", err)
	}

	return ParseScenario(data)
}

// ParseScenario parses scenario YAML content.
func ParseScenario(data []byte) (*Scenario, error) {
	var scenario Scenario
	if err := yaml.Unmarshal(data, &scenario); err != nil {
		return nil, fmt.Errorf("failed to parse scenario YAML: %w", err)
	}

	return &scenario, nil
}

// Validate performs basic validation on the scenario
func (s *Scenario) Validate() error {
	if s.ID == "" {
		return fmt.Errorf("scenario id is required")
	}

	if s.Name == "" {
		return fmt.Errorf("scenario name is required")
	}

	// Scenario must have either mission OR steps (or both, but at least one)
	hasMission := s.Mission != ""
	hasSteps := len(s.Steps) > 0

	if !hasMission && !hasSteps {
		return fmt.Errorf("scenario must have either a 'mission' field or 'steps' array (or both)")
	}

	// If mission is present, validate max_runtime is reasonable
	if hasMission && s.Limits != nil && s.Limits.MaxRuntime != "" {
		_, err := s.Limits.ParseMaxRuntime()
		if err != nil {
			return fmt.Errorf("invalid max_runtime format: %w", err)
		}
	}

	// If steps are present, validate them
	if !hasSteps {
		return nil // Mission-based scenario, skip step validation
	}

	validStepTypes := map[string]bool{
		"query":  true,
		"expand": true,
		"decide": true,
		"act":    true,
		"report": true,
	}

	for i, step := range s.Steps {
		if step.Type == "" {
			return fmt.Errorf("step %d: type is required", i+1)
		}

		if !validStepTypes[step.Type] {
			return fmt.Errorf("step %d: invalid type '%s' (must be one of: query, expand, decide, act, report)", i+1, step.Type)
		}

		if step.Name == "" {
			return fmt.Errorf("step %d: name is required", i+1)
		}

		// Type-specific validation
		switch step.Type {
		case "query":
			if step.MCPTool == "" {
				return fmt.Errorf("step %d (%s): mcp_tool is required for query steps", i+1, step.Name)
			}
			if step.OutputVar == "" {
				return fmt.Errorf("step %d (%s): output_var is required for query steps", i+1, step.Name)
			}

		case "expand":
			if step.InputVar == "" {
				return fmt.Errorf("step %d (%s): input_var is required for expand steps", i+1, step.Name)
			}
			if step.MCPTool == "" {
				return fmt.Errorf("step %d (%s): mcp_tool is required for expand steps", i+1, step.Name)
			}
			if step.OutputVar == "" {
				return fmt.Errorf("step %d (%s): output_var is required for expand steps", i+1, step.Name)
			}

		case "decide":
			if step.InputVar == "" {
				return fmt.Errorf("step %d (%s): input_var is required for decide steps", i+1, step.Name)
			}
			if step.OutputVar == "" {
				return fmt.Errorf("step %d (%s): output_var is required for decide steps", i+1, step.Name)
			}
			if step.Method == "" {
				return fmt.Errorf("step %d (%s): method is required for decide steps (llm or deterministic)", i+1, step.Name)
			}
			if step.Method == "llm" && step.LLM == nil {
				return fmt.Errorf("step %d (%s): llm config is required when method is 'llm'", i+1, step.Name)
			}
			if step.Method == "deterministic" && step.Deterministic == nil {
				return fmt.Errorf("step %d (%s): deterministic config is required when method is 'deterministic'", i+1, step.Name)
			}

		case "act":
			if step.InputVar == "" {
				return fmt.Errorf("step %d (%s): input_var is required for act steps", i+1, step.Name)
			}
			if len(step.Actions) == 0 {
				return fmt.Errorf("step %d (%s): actions are required for act steps", i+1, step.Name)
			}

		case "report":
			if step.OutputFile == "" {
				return fmt.Errorf("step %d (%s): output_file is required for report steps", i+1, step.Name)
			}
		}
	}

	return nil
}
