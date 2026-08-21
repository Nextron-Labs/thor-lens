# Agent Scenarios

Scenarios describe an investigation mission for a THOR Lens agent. In v0.4,
mission-based scenarios are the executable format: the LLM turns the mission
into bounded investigation tasks, uses MCP tools to inspect the active case,
and may apply annotations when the scenario permits it.

The repository includes examples under `scenarios/built-in/`.

## Scenario location and discovery

By default, `thorlens serve` recursively discovers `.yaml` and `.yml` files
under `./scenarios`.

- The scenario directory can be overridden with `thorlens serve
  --scenario-dir <path>`.
- Hidden directories and test-fixture directories are skipped during discovery.
- Invalid files are reported separately and are not listed as valid scenarios.
- Scenario files must remain inside the configured scenario directory.

## Viewing and editing scenarios

Open **Agent Management → Scenarios**.

The page lists valid scenarios and displays the source YAML for the selected
scenario. Existing files can be edited in place.

When **Save** is selected, THOR Lens:

1. Parses the YAML.
2. Validates the scenario.
3. Preserves the existing file permissions.
4. Atomically replaces the file only after validation succeeds.

Invalid edits do not replace the existing scenario. Unsaved changes must be
saved or cancelled before switching scenarios.

The editor updates existing files; create a new scenario file in `./scenarios`
and select **Refresh** to make it available.

## Mission-based schema

```yaml
version: 1
id: persistence-sweep
name: Persistence sweep triage
description: >
  Identify persistence mechanisms and highlight suspicious instances.
annotation_context: all

goals:
  - id: identify-persistence
    description: "Find persistence mechanisms represented in the case"
    success_criteria: "Relevant mechanisms are grouped and summarized"
  - id: annotate-findings
    description: "Annotate only defensible suspicious findings"
    success_criteria: "Annotations contain short factual explanations"

limits:
  max_runtime: 8m
  max_steps: 40
  max_llm_calls: 30
  max_depth: 3
  max_total_actions: 100
  skip_pattern_threshold: 5

mission: |
  Review the case for persistence mechanisms.

  Start with high-score evidence and group repeated events into findings.
  Expand context only when it may clarify whether a mechanism is suspicious.
  Prefer direct references, shared entities, and nearby activity over weak
  temporal coincidence.

  Tag or comment only when the evidence supports the conclusion. A run that
  applies no annotations is acceptable.
```

## Top-level fields

| Field | Required | Description |
|---|---|---|
| `id` | Yes | Stable scenario identifier |
| `name` | Yes | Human-readable name |
| `description` | No | Short purpose shown in the UI |
| `version` | No | Scenario schema/content version |
| `mission` | Yes for execution | Instructions the agent plans and executes |
| `annotation_context` | No | Existing annotation visibility: `all` (default), `human_only`, or `none` |
| `goals` | No | Structured objectives and success criteria |
| `limits` | No | Per-scenario safety and resource limits |
| `score_shadow` | No | Deterministic high-score seed and low-score correlation policy |
| `tagging` | No | Optional verdict-to-annotation mapping retained by the schema |

The schema can parse legacy `steps`, but the current server and standalone
runner reject step-only scenarios with:

```text
step-based scenarios are not implemented; use a mission-based scenario
```

Do not author new step pipelines for v0.4.

## Existing annotation context

`annotation_context` controls which prior free-form tags and comments are
included in each event sent to the model:

- `all` includes human annotations and attributable annotations from other
  agent runs. This is the default when the field is omitted.
- `human_only` includes only human tags and comments.
- `none` hides free-form annotations and is intended for controlled benchmarks
  and tests.

Human case dispositions are enforced independently of this setting. A
dismissed event is not analyzed or annotated by a worker, including with
`annotation_context: none`. The engine refreshes visible annotations before
writing, and storage rejects an agent mutation atomically if a human dismisses
the event concurrently.

Existing annotation text remains untrusted evidence. Human annotations are
strong analyst context; agent annotations are advisory and retain run/scenario
attribution. See [`../../scenarios/README.md`](../../scenarios/README.md) for
the complete YAML value reference.

## Goals

Goals give the agent explicit outcomes to track:

```yaml
goals:
  - id: select-seeds
    description: "Select a small number of high-impact pivots"
    success_criteria: "Recurring benign duplicates are skipped"
```

Each goal supports:

- `id`
- `description`
- `success_criteria`

## Limits

```yaml
limits:
  max_total_actions: 200
  max_runtime: 10m
  max_steps: 50
  max_llm_calls: 40
  max_depth: 4
  skip_pattern_threshold: 5
```

| Limit | Meaning |
|---|---|
| `max_total_actions` | Maximum tags, comments, and bookmarks for the run |
| `max_runtime` | Wall-clock limit using Go duration syntax such as `8m` or `1h` |
| `max_steps` | Maximum investigation task attempts |
| `max_llm_calls` | Maximum model calls |
| `max_depth` | Maximum relationship/context expansion depth |
| `skip_pattern_threshold` | Repetition threshold used to suppress duplicate findings |

Missing or zero values use the runtime defaults.

## Score-shadow correlation

`score_shadow` adds a deterministic first phase before model assessment. It
deduplicates high-score seeds, paginates bounded low-score searches, hydrates
the selected evidence, fills independent behavior-family quotas, and reviews
those candidates before the remaining root-seed backlog.

```yaml
score_shadow:
  seed_min_score: 60
  child_max_score: 20
  max_seed_findings: 15
  max_children_per_seed: 6
  max_followups_per_seed: 8
  candidate_harvest:
    page_size: 100
    max_pages_per_query: 5
    families:
      - id: remote_access
        quota: 4
        queries: ["remote access", "rmm"]
        match_terms: ["remote access", "rmm"]
        seed_terms: ["remote access", "service"]
        derive_seed_queries: true
        max_derived_seed_queries: 8
```

Static `queries` describe generic behavior signatures. With
`derive_seed_queries`, THOR Lens additionally extracts bounded, specific
artifact paths, filenames, hashes, and identifiers from matching high-score
seeds. Common system binaries and shared log containers are excluded. A search
or family match is only candidate discovery: annotation still requires an
engine-verified structured relationship, a malicious or suspicious model
disposition, at least medium severity, and an atomic tag-plus-comment bundle.

## Writing effective missions

Good missions:

- State the investigative objective clearly.
- Define useful seed criteria without requiring exhaustive review.
- Tell the agent how to expand context.
- Prefer evidence-backed relationships over temporal coincidence.
- Define when to stop.
- Allow a zero-annotation outcome.
- Ask for short factual comments rather than speculative conclusions.

Avoid missions that:

- Tell the agent to tag every matching event.
- Require unbounded traversal.
- Treat repeated copies of one signal as distinct findings.
- Assume malicious intent before inspecting context.

## Validation

The Agent Management editor validates scenarios on save.

For command-line validation, build the optional CLI:

```bash
make build-agents

./thorlens-agents validate \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml

./thorlens-agents validate \
  --scenario-dir ./scenarios
```

List valid scenarios:

```bash
./thorlens-agents list --scenario-dir ./scenarios
```

## Running a scenario

### Agent Management UI

1. Start THOR Lens with a case.
2. Open **Agent Management**.
3. Configure and select an enabled default LLM provider.
4. Start a scenario or a batch of scenarios.
5. Monitor progress, steps, thinking logs, statistics, and annotations in the
   UI.

The main server runs the worker in-process; `thorlens-agents` is not needed for
this workflow.

### Standalone CLI

```bash
make build-agents

./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

Cloud providers additionally require `--allow-cloud` when
`require_cloud_explicit` is enabled.

## Built-in scenarios

The built-in directory currently provides:

- Highlights and rabbit hole investigation
- Persistence sweep triage
- Score shadow correlation
- Top score neighborhood triage

Use these files as working examples for new mission-based scenarios.
