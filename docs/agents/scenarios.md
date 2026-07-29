# Scenario YAML Format

Scenarios define investigation workflows that query events, analyze them, and apply annotations (tags, comments, bookmarks).

## Scenario Structure

```yaml
name: "High Score Triage"
description: "Tag and bookmark events with high detection scores"
version: "1.0"

# Global limits for this scenario
limits:
  max_events_per_step: 200
  max_total_actions: 1000
  max_runtime: 10m
  max_steps: 50
  max_llm_calls: 40
  max_depth: 4
  skip_pattern_threshold: 5

# Tagging rules: map verdict → tags
tagging:
  suspicious:
    tags: ["suspicious", "high-score"]
    bookmark: true
  benign:
    tags: ["reviewed"]
  ioc:
    tags: ["ioc", "high-score"]
    bookmark: true
    comment: |
      ## Assessment
      
      **Verdict:** IOC
      **Confidence:** High
      
      High score IOC detected. Review related events for context.

# Steps pipeline
steps:
  - type: query
    name: "Find High Score Events"
    # ... step configuration
```

## Fields

### Top-Level Fields

- **name** (required): Scenario name
- **description** (optional): Human-readable description
- **version** (optional): Scenario version string
- **limits** (optional): Scenario-specific limits (overrides config defaults)
- **tagging** (optional): Mapping of verdicts to tag rules
- **steps** (required): Array of steps to execute

### Limits

```yaml
limits:
  max_events_per_step: 200
  max_total_actions: 1000
```

- **max_events_per_step**: Maximum events to process per step
- **max_total_actions**: Maximum total actions (tags/comments/bookmarks) for entire run
- **max_runtime**: Maximum wall-clock runtime (for example, `10m` or `1h`)
- **max_steps**: Maximum todo attempts, including skipped and failed work
- **max_llm_calls**: Maximum model calls for the run
- **max_depth**: Maximum number of relationship/context hops from a seed
- **skip_pattern_threshold**: Repetition threshold used to suppress duplicate findings

### Tagging Rules

Tagging rules map verdict values to actions:

```yaml
tagging:
  suspicious:
    tags: ["suspicious", "high-score"]
    bookmark: true
  ioc:
    tags: ["ioc", "high-score"]
    bookmark: true
    comment: "Markdown comment text"
```

- **tags**: Array of tags to apply
- **bookmark**: Boolean, whether to bookmark the event
- **comment**: Optional markdown comment text (supports template variables)

## Step Types

### Query Step

Fetches events from the MCP server.

```yaml
- type: query
  name: "Find High Score Events"
  mcp_tool: "get_high_score_events"
  params:
    min_score: 70
    limit: 100
  output_var: "high_score_events"
```

**Fields:**
- **mcp_tool** (required): MCP tool name (e.g., `search_events`, `get_high_score_events`)
- **params** (required): Parameters to pass to MCP tool
- **output_var** (required): Variable name to store results

**Available MCP Tools:**
- `search_events` - Search with filters
- `get_high_score_events` - Get high-score events
- `get_events_by_ids` - Get events by IDs
- `get_events_around_time` - Temporal correlation

### Expand Step

Expands context around events (e.g., get related events).

```yaml
- type: expand
  name: "Get Event Context"
  input_var: "high_score_events"
  mcp_tool: "get_events_around_time"
  params:
    window_minutes: 30
    limit: 10
  per_event: true
  output_var: "expanded_context"
```

**Fields:**
- **input_var** (required): Variable name containing event IDs
- **mcp_tool** (required): MCP tool to use for expansion
- **params** (required): Parameters (can reference event data)
- **per_event** (optional): If `true`, run for each event separately
- **output_var** (required): Variable name to store results

### Decide Step

Classifies events using deterministic rules or LLM.

**LLM-based:**

```yaml
- type: decide
  name: "Classify Events"
  input_var: "high_score_events"
  method: "llm"
  llm:
    provider: "ollama"
    prompt: |
      Analyze this forensic timeline event and classify it as:
      - suspicious: Malicious or highly suspicious activity
      - ioc: Indicator of compromise
      - benign: Normal system activity
      
      Event details:
      {{.EventDetails}}
      
      Return JSON with: event_id, verdict, rationale, confidence (0-1)
    schema:
      type: object
      properties:
        event_id:
          type: string
        verdict:
          type: string
          enum: [suspicious, ioc, benign]
        rationale:
          type: string
        confidence:
          type: number
          minimum: 0
          maximum: 1
      required: [event_id, verdict, rationale, confidence]
    max_events: 50
    redaction:
      strip_hostnames: true
      strip_usernames: true
  output_var: "verdicts"
```

**Deterministic:**

```yaml
- type: decide
  name: "Classify Events"
  input_var: "high_score_events"
  method: "deterministic"
  deterministic:
    rules:
      - condition: "score > 90"
        verdict: "suspicious"
      - condition: "object_type == 'Process' AND entity matches '.*powershell.*'"
        verdict: "suspicious"
  output_var: "verdicts"
```

**Fields:**
- **input_var** (required): Variable containing events to classify
- **method** (required): `"llm"` or `"deterministic"`
- **llm** (required if method=llm): LLM configuration
- **deterministic** (required if method=deterministic): Rule configuration
- **output_var** (required): Variable name to store verdicts

### Act Step

Applies tags, comments, and bookmarks based on verdicts.

```yaml
- type: act
  name: "Apply Tags and Bookmarks"
  input_var: "verdicts"
  actions:
    - when: "verdict == 'suspicious'"
      tags: ["suspicious", "high-score"]
      bookmark: true
    - when: "verdict == 'ioc'"
      tags: ["ioc", "high-score"]
      bookmark: true
      comment: |
        ## Assessment
        
        **Verdict:** {{.Verdict}}
        **Confidence:** {{.Confidence}}
        
        ### Rationale
        {{.Rationale}}
  max_actions: 200
```

**Fields:**
- **input_var** (required): Variable containing verdicts/actions
- **actions** (required): Array of action rules
- **max_actions** (optional): Maximum actions to apply (safety limit)

**Action Rules:**
- **when** (required): Condition expression (e.g., `"verdict == 'suspicious'"`)
- **tags** (optional): Array of tags to apply
- **bookmark** (optional): Boolean, whether to bookmark
- **comment** (optional): Markdown comment text (supports template variables)

### Report Step

Generates a summary report.

```yaml
- type: report
  name: "Generate Summary"
  format: "markdown"
  output_file: "reports/high-score-triage-{{.RunID}}.md"
  template: |
    # High Score Triage Report
    
    Run ID: {{.RunID}}
    Timestamp: {{.Timestamp}}
    
    ## Summary
    - Events analyzed: {{.EventsAnalyzed}}
    - Suspicious: {{.CountSuspicious}}
    - IOCs: {{.CountIOC}}
    
    ## Actions Taken
    {{range .Actions}}
    - {{.Type}}: {{.EventID}} → {{.Details}}
    {{end}}
```

**Fields:**
- **format** (optional): `"markdown"` or `"json"` (default: markdown)
- **output_file** (required): Output file path (relative to scenario directory)
- **template** (optional): Custom template (uses Go template syntax)

## Template Variables

Comments and reports support template variables:

- `{{.RunID}}` - Unique run identifier
- `{{.Timestamp}}` - Execution timestamp
- `{{.Verdict}}` - Verdict from decide step
- `{{.Rationale}}` - Rationale from decide step
- `{{.Confidence}}` - Confidence score
- `{{.EventID}}` - Event ID
- `{{.EventsAnalyzed}}` - Total events analyzed
- `{{.Actions}}` - Array of actions taken

## Example: Complete Scenario

```yaml
name: "High Score Triage"
description: "Tag and bookmark events with high detection scores"
version: "1.0"

limits:
  max_events_per_step: 100
  max_total_actions: 500

tagging:
  suspicious:
    tags: ["suspicious", "high-score"]
    bookmark: true

steps:
  - type: query
    name: "Find High Score Events"
    mcp_tool: "get_high_score_events"
    params:
      min_score: 70
      limit: 100
    output_var: "high_score_events"

  - type: decide
    name: "Classify Events"
    input_var: "high_score_events"
    method: "llm"
    llm:
      provider: "ollama"
      prompt: |
        Analyze this event and classify as suspicious, ioc, or benign.
        Event: {{.EventDetails}}
      schema:
        type: object
        properties:
          event_id: {type: string}
          verdict: {type: string, enum: [suspicious, ioc, benign]}
          rationale: {type: string}
        required: [event_id, verdict, rationale]
    output_var: "verdicts"

  - type: act
    name: "Apply Tags"
    input_var: "verdicts"
    actions:
      - when: "verdict == 'suspicious'"
        tags: ["suspicious", "high-score"]
        bookmark: true

  - type: report
    name: "Generate Summary"
    format: "markdown"
    output_file: "reports/high-score-triage-{{.RunID}}.md"
```

## Validation

Use the `validate` command to check scenario syntax:

```bash
thorlens-agents validate --scenario ./scenarios/my-scenario.yaml
```
