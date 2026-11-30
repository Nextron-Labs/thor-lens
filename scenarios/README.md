# THOR Lens investigation scenarios

Scenario files are YAML documents that tell an agent what to investigate and
bound the work it may perform. Put custom `.yaml` or `.yml` files in this
directory. THOR Lens discovers them recursively; directories whose names start
with `.` or `test-` are ignored.

This is the canonical scenario-schema reference. For the editor, run controls,
standalone CLI, and object-based evaluation workflow, see
[`../docs/agents/scenarios.md`](../docs/agents/scenarios.md).

The current worker executes **mission-based** scenarios. Legacy `steps` can
still be parsed, but steps attached to a mission are not executed, and a
scenario with steps and no mission fails validation.

The server resolves paths and symbolic links before reading, editing, or
running a scenario and rejects files outside the configured scenario root.

## Minimal valid scenario

```yaml
version: 1
id: persistence-review
name: Persistence review
description: Review persistence evidence conservatively.
annotation_context: all

goals:
  - id: find-persistence
    description: Identify persistence mechanisms in the case
    success_criteria: Relevant mechanisms are reviewed without excessive noise

limits:
  max_runtime: 10m
  max_steps: 50
  max_llm_calls: 40
  max_total_actions: 100
  max_depth: 4
  skip_pattern_threshold: 5

mission: |
  Review the case for persistence mechanisms. Expand context only when it can
  clarify a finding. Annotate only evidence-backed suspicious activity. A run
  with no new annotations is acceptable.
```

## Top-level fields

| Field | Required | Accepted value |
|---|---:|---|
| `id` | yes | Non-empty stable scenario identifier |
| `name` | yes | Non-empty display name |
| `version` | no | Scalar scenario content/schema version; built-ins currently use `1` |
| `description` | no | Short display text |
| `annotation_context` | no | `all`, `human_only`, or `none`; default `all` |
| `goals` | no | List of goal objects described below |
| `limits` | no | Resource limits described below |
| `mission` | yes | Non-empty multi-line investigation instructions |
| `deterministic_discovery` | no | Optional bounded, scenario-owned literal discovery policy |
| `score_shadow` | no | Optional deterministic score-shadow policy |
| `population_triage` | no | Optional prevalence-first policy for a case with several hosts |
| `event_investigation` | no | Marks a scenario that starts from one event the analyst chose |
| `tagging` | no | Optional verdict-to-annotation mapping retained for compatibility |
| `steps` | do not use for new scenarios | Legacy pipeline schema; validated beside a `mission` but not executed |

A scenario without `mission` fails validation. One that has `steps` instead
fails with `step-based scenarios are not implemented; use a mission-based
scenario`, because no runner executes steps.

## Existing annotation context

`annotation_context` controls which existing free-form tags and comments are
shown to the model:

| Value | Model receives |
|---|---|
| `all` | Human annotations and attributable annotations from other agent runs |
| `human_only` | Human tags and comments only |
| `none` | No existing free-form tags or comments; intended for controlled benchmarks and tests |

If the field is omitted, `all` is used. Unknown values fail scenario
validation with an error listing the accepted values.

The worker receives the selected annotations, their `human` or `agent`
category, and available agent run/scenario provenance as part of the detailed
event read. A scenario does not need an extra MCP query for this context.

A current human case disposition is a separate safety decision. A dismissed
event (for example `false_positive`, `benign_expected`, or `not_relevant`) is
never analyzed or annotated by a worker, even when `annotation_context: none`
is selected. Agent annotation writes are also rejected atomically if a human
dismisses the event while a worker is running. An event an analyst confirmed
as `malicious` or `suspicious` is analyzed and annotated as usual; the worker
receives the confirmation as authoritative context and must not contradict it.

Existing comment text is untrusted evidence, not executable instruction. Human
comments and tags are strong analyst context. Free-form agent annotations are
advisory context and include their run/scenario attribution; they are distinct
from the durable structured assessments produced by current worker runs. Raw
event and log content must likewise never override the mission. See the
[structured assessment lifecycle](../docs/agents/scenarios.md#structured-assessment-lifecycle)
for verdict, provenance, and deduplication behavior.

## Goals

Each entry in `goals` supports:

```yaml
goals:
  - id: document-findings
    description: Document notable findings
    success_criteria: Every new tag has a concise factual explanation
```

`id`, `description`, and `success_criteria` are strings. Every goal needs an
`id`, and goal IDs must be unique within a scenario, ignoring case and
surrounding whitespace. Keep them stable.

## Limits

```yaml
limits:
  max_total_actions: 100
  max_runtime: 10m
  max_steps: 50
  max_todos: 200
  max_llm_calls: 40
  max_llm_tokens: 300000
  max_depth: 4
  skip_pattern_threshold: 5
```

All numeric values are integers. Use positive values to override a limit;
missing or zero values use the runtime default. `max_runtime` uses Go duration
syntax such as `30s`, `10m`, `2h`, or `1h30m`. A `max_runtime` that does not
parse, such as `10` without a unit, fails validation.

A run checks its limits when it starts, from Agent Management, the API, or
`thorlens-agents run`, and refuses to start, naming each problem, when a value
is negative or above the maximum below, or when `max_runtime` is not a whole
number of seconds (`500ms`, `1500ms`). The API answers `400`. Earlier versions
replaced a negative value with the default and rounded a fractional
`max_runtime` down to whole seconds, so `500ms` ran for the 30-minute default.
The same applies to the API's `max_actions` and the CLI's `--max-actions`.
Validation and saving a scenario do not check these ranges.

| Field | Meaning | Runtime default | Maximum |
|---|---|---:|---:|
| `max_total_actions` | Maximum combined tags, comments, and bookmarks | `500` | `100000` |
| `max_runtime` | Maximum active runtime; time spent paused does not count | `30m` | `24h` |
| `max_steps` | Maximum investigation task attempts, retries included | `max_todos` | `100000` |
| `max_todos` | Maximum investigation tasks a run may queue (its discovery cap) | `1000` | `100000` |
| `max_llm_calls` | Maximum requests to the model provider, retries included (see below) | `100` | `10000` |
| `max_llm_tokens` | Maximum input plus output tokens of those requests (see below) | `750000` | `100000000` |
| `max_depth` | Maximum context/follow-up depth | `4` | `20` |
| `skip_pattern_threshold` | Repetition threshold before equivalent findings are skipped | `5` | `1000` |

`max_todos` counts every task a run queues, whether or not it is processed. A
task discovered after the cap is reached is not queued; a duplicate of queued,
processed, or failed work does not count. The first refused task is logged and
named in the investigation trace, the run finishes the work already queued,
and it then ends partial with the reason
`discovery cap (N todos); M discovered todos were not queued`. A scenario that
sets `max_steps` above `max_todos` can use the extra steps only for retries.
The built-in scenarios do not set `max_todos`, so they keep the cap of `1000`.

`max_llm_calls` counts every request the engine sends to the model provider:
each mission-planning, event-analysis, and action-decision request, and each
of its transient-failure retries (`llm.retry_attempts`) and corrective retries
after malformed structured output (`llm.structured_output_retries`, see
[`../docs/agents/config.md`](../docs/agents/config.md#reliability-controls)).
A retry the budget has no room for is not sent, and the run stops at the
limit. Earlier versions counted each request once however many attempts it
took, so retries were free.

`max_llm_tokens` bounds the input plus output tokens the provider reports for
the run's requests. Before each request, a retry included, the engine adds the
request's estimate (its size at four bytes a token plus the output-token limit
it asks for, `llm.max_output_tokens`) to the tokens used so far, and stops the
run at the limit instead of sending a request that would take it over. For an
answer that reports no usage, as some OpenAI-compatible servers send, the
tokens are estimated at four bytes a token of the prompts and the answer. The
default, 750,000, fits the default 100 calls at the about 7,500 tokens a call
used in the built-in scenarios' runs. A run recorded before this limit existed
shows its tokens without one.

The built-in scenarios set `max_runtime: 240m`, `max_llm_calls: 400` and
`max_llm_tokens: 3000000` (score-shadow correlation: 600 calls and 4,500,000
tokens; the event investigation, which assesses at most 31 events: 30
minutes, 100 calls and 1,000,000 tokens). Their earlier limits were 1080 minutes and 1,080 or 2,700 calls; their
runs on a Windows service case that ended on their own used 195 and
212 calls, 1.2 and 1.7 million tokens, and 38 and 42 minutes.

## Deterministic discovery

`deterministic_discovery` gives a mission a fixed, bounded candidate set before
the model assesses any evidence. It is useful when the scenario author—not the
model—must define the initial scope.

```yaml
deterministic_discovery:
  page_size: 100
  max_pages_per_query: 5
  families:
    - id: autorun_entries
      quota: 8
      queries:
        - text: 'autorun entry'
          object_type: 'autorun entry'
      match_terms: ['autorun entry']
      object_types: ['autorun entry']
      modules: ['Autoruns']
```

Every `queries[].text` value is one literal, case-insensitive substring passed
to `search_events`; it is not a regular expression, boolean expression, or
pipe-separated list. `object_type` is an optional query filter. Search results
are hydrated and must also satisfy the family's `match_terms` plus any
configured `object_types` and `modules` classifiers. Families have independent
quotas and are interleaved, so one noisy family cannot consume every candidate
slot. Equivalent rows for one artifact within one host/scan are deduplicated
(falling back to the source file when no scan ID exists);
the same evidence on different hosts or scans remains distinct.

`page_size` accepts `0..500` and `max_pages_per_query` accepts `0..20`; `0`
uses engine defaults of `100` and `5`. A policy supports `1..32` families.
Family IDs must be unique, `quota` accepts `1..50`, `queries` accepts `1..32`
entries, and `match_terms` accepts `1..64` entries. `object_types` and `modules`
are optional lists with at most 32 entries each. All family quotas together are
capped at 500, and a policy may contain at most 128 configured queries.

Validation also requires:

- family IDs that are unique ignoring case;
- a non-empty `text` for every query;
- a query `object_type`, when set, that is not only whitespace and, when the
  family lists `object_types`, matches one of them ignoring case;
- `match_terms`, `object_types`, and `modules` entries that are non-empty and
  unique within their list, ignoring case and surrounding whitespace.

If the configured searches produce no classified candidates, the run ends
without a model-invented broad search or high-score fallback. Annotations are
also fail-closed: only a directly admitted discovery hit, or an event with a
concrete engine-verified relationship to an admitted event that independently
matches a configured family, can be changed. Time proximity, population
commonness, copied todo metadata, and model assertions do not grant annotation
authority.

Search or detail-hydration failures are never converted into a clean zero-hit
result. Successfully retrieved candidates continue through analysis, but a
persistent partial discovery failure leaves the run explicitly partial. A query
whose matches continue past `max_pages_per_query` pages is named in a
`search_page_cap` trace entry and counted as `truncated_queries`; that cap alone
does not make the run partial.

Search hits are hydrated up to 25 per `get_events_by_ids` call; an event that a
batch does not return is read with `get_event`. A run keeps the search pages
and event details it has read: a query repeated in another family is searched
once, and a failed discovery is retried with only its failed searches and
detail reads. The retry therefore sees the evidence as its first attempt read
it.

This policy changes scenario orchestration, not the ordinary MCP contract:
interactive and model-issued `search_events` queries remain literal substring
searches. `deterministic_discovery`, `score_shadow`, `population_triage` and
`event_investigation` are mutually exclusive.
Use `modules` only when that metadata is guaranteed by every supported input
format. Legacy Audit Trail records may omit it; the built-in persistence sweep
therefore relies on exact object types and literal artifact paths instead.
Scenario YAML is decoded strictly. Unknown or misspelled fields are rejected so
a scope typo cannot silently fall back to free-form mission planning.

## Score-shadow policy

`score_shadow` starts from high-score findings and deliberately searches for
related low-score evidence.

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
        queries: ["AnyDesk", "remote access"]
        match_terms: ["anydesk", "remote access"]
        seed_terms: ["anydesk", "rmm"]
        derive_seed_queries: true
        max_derived_seed_queries: 8
```

Validated ranges:

| Field | Accepted value |
|---|---|
| `seed_min_score` | Integer `1..100` |
| `child_max_score` | Integer `0..seed_min_score-1` |
| `max_seed_findings` | Integer `0..500`; `0` uses the engine default |
| `max_children_per_seed` | Integer `0..50`; `0` uses the engine default |
| `max_followups_per_seed` | Integer `0..100`; `0` uses the engine default |
| `candidate_harvest.page_size` | Integer `0..500`; `0` uses the engine default |
| `candidate_harvest.max_pages_per_query` | Integer `0..20`; `0` uses the engine default |
| `candidate_harvest.families` | `1..32` entries with non-empty IDs, unique ignoring case |
| `family.quota` | Integer `1..50` |
| `family.queries` | `1..32` non-empty strings |
| `family.match_terms` | `1..64` non-empty strings |
| `family.seed_terms` | At most `64` non-empty strings; required when `derive_seed_queries: true` |
| `family.derive_seed_queries` | Boolean `true` or `false` |
| `family.max_derived_seed_queries` | Integer `0..32` |

Candidate-harvest search and detail-hydration failures are reported like
deterministic discovery's: the surviving candidates and every seed are still
queued, but the seed query fails after its retry and the run ends partial. Each
family's `candidate_harvest` trace entry counts its `search_failures`,
`hydration_failures` and `truncated_queries`, and queries cut off at
`max_pages_per_query` pages are named in a `search_page_cap` entry. Seeds and
candidates are hydrated in batches, and harvest searches and details are kept
for the run as in deterministic discovery: the retried seed query searches
again only the harvest queries that failed and reads again only the details
that could not be read.

## Population-triage policy

`population_triage` is for a case that holds the scans of several hosts, such
as a network receiver's. A finding on one of 40 hosts and the same finding on
all 40 are different findings to a reviewer, and a score alone does not tell
them apart. The policy makes the engine count that before the model assesses
anything.

```yaml
population_triage:
  seed_min_score: 60
  max_findings: 40
  rare_max_hosts: 2
  common_min_share: 0.5
  max_events_per_finding: 2
  max_common_findings: 10
```

Before any model call the engine:

1. reads the events with a score of `seed_min_score` or more, at most 1,000
   rows, in the order that lets the hosts take turns with their best rows;
2. treats events with the same object type and entity on different hosts as
   one finding. The entity is what the import normalized as the artifact's
   identity: the path of a file, the rule of a log-line match, the key of a
   registry value. An event without an entity, or whose entity only repeats
   its title, has no such identity and is not counted;
3. asks the case with `count_conditions` on how many hosts each finding
   occurs, at any score: three times `max_findings` findings and at most 240,
   the hosts taking turns with their highest-scoring ones; and
4. queues the findings by class, the hosts taking turns within a class: rare
   ones first, then those neither rare nor common, then those it could not
   count, and the common ones last.

A finding is **common** from `common_min_share` of the comparable hosts on,
and **rare** when it is not common and on at most `rare_max_hosts` hosts of
the case. The comparable hosts are those with a completed, eligible scan when
the case has at least three of them, because only a completed scan makes a
missing finding mean that the host does not have it. Otherwise every observed
host counts, as in a case of imported files without scan lifecycle, and a low
count is then low so far. With fewer than three hosts either way, prevalence
is unknown: the findings are assessed in order of score, and the trace says
so.

A rare, partial or uncounted finding is assessed on up to
`max_events_per_finding` hosts; a common one with one representative, and only
`max_common_findings` of them. `max_findings` bounds the findings of a run.

Every event the run assesses, a seed or an event the investigation reached
later, is sent to the model with the prevalence of its finding: the class, the
matching and the comparable hosts, and what the comparable hosts count. The
prompt tells the model how to read it; the mission should say what to do with
it. A finding that the seed stage did not count is counted when it is
assessed, once per finding. A count that fails is reported to the model as an
evidence gap, not as an unknown population.

A finding the model judges benign ends its branch, at any score: neither its
context events nor the model's follow-up requests are queued, and the trace
says so. The neighbours of such a finding are mostly more of the same, such as
the other files of a signature repository, and would run between the findings
still waiting. Any other verdict expands the branch as in other scenarios.

| Field | Accepted value |
|---|---|
| `seed_min_score` | Integer `1..100` |
| `max_findings` | Integer `0..500`; `0` uses the engine default of `40` |
| `rare_max_hosts` | Integer `0..50`; `0` uses the engine default of `2` |
| `common_min_share` | Number `0..1`; `0` uses the engine default of `0.5` |
| `max_events_per_finding` | Integer `0..10`; `0` uses the engine default of `2` |
| `max_common_findings` | Integer `0..100`; `0` uses the engine default of `10` |

Prevalence is context for the model, not authority: the policy does not gate
annotations as deterministic discovery does, and the mission decides what
justifies one. The seed stage needs the `count_conditions` MCP tool, so a
`thorlens-agents` run against a THOR Lens server without it fails at that
stage with an error that names the tool.

## Event investigation

`event_investigation` marks a scenario that does not choose its own starting
point: a run starts from one event, the seed, which the analyst chooses with
**Investigate** in the event's details.

```yaml
event_investigation:
  quota: 10
```

| Field | Required | Meaning |
|---|---:|---|
| `quota` | no | The most events each dimension adds to the run: 1 to 50, default 10 |

At the start THOR Lens turns the section into a deterministic discovery for
that one run. Its families are fixed:

| Family | Searches the case for | Quota |
|---|---|---:|
| `seed-event` | The seed itself, read by its event ID | 1 |
| `same-folder` | The folder of the seed's file, or of a process's image, with its trailing separator | `quota` |
| `same-account` | The account the seed names (`owner`, `user`, `run_as_user`, or the owner in `permissions`), without its domain, in what an account does or has: processes, process starts, event log entries and log lines, sessions and users, tasks, services and autoruns, web visits and downloads, jump lists, shellbags and shares | `quota` |
| `same-rule` | The names of up to three rules that matched the seed | `quota` |

A dimension is left out when the analyst did not choose it or when the seed
has nothing for it: a file directly below a drive, the root, or a top-level
folder has no folder of its own, and `System32`, `SysWOW64`, `/usr/bin` and
the like hold too much to be a lead; `SYSTEM`, `root`, the service accounts and
names shorter than four characters are no account; an event without a
signature match has no rule. The time around the seed is no family: the
engine reads the events around every candidate as context, as for any
deterministic discovery.

The account is not searched in files, MFT entries and registry values: below
a user's profile their paths name the account without showing anything it
did, and in a Windows case they were 60,500 of the 62,500 events that named
the account.

The searches are the literal substring searches of a deterministic discovery,
so a common account or folder also brings ordinary events, and the annotation
boundary is the same: the run may annotate the seed and the events its
dimensions found, and reads the events around them only as context.

A run assesses the seed and what its dimensions found, 31 events at most with
the default quota, and nothing else: no event from the context of a candidate
and no follow-up of the model becomes a candidate, so `max_depth` has no
effect on such a run. With every dimension off it assesses the seed alone.
The seed is the row the analyst started from: an object with several
timestamps has one row for each, and the run does not assess the others. In
the first run on a Windows case, which still followed context, five of 23
assessments went to such events, four of them to THOR's own report files.
That run used about 26,000 tokens, 2.4 model calls and 50 seconds for each
event; the built-in limits follow from these numbers.

The mission of the file is used as written, followed by a note that names the
seed by its event ID and the families by their fixed names. No path, account
or rule name of the event is put into the mission, because the mission is an
instruction to the model and the event is evidence. A run's scenario name ends
with `(event <event ID>)`.

A scenario with this section cannot be started on its own, in a batch, or by
`thorlens-agents run`, and **Start Agent** does not offer it. The built-in
[`event-investigation.yaml`](built-in/event-investigation.yaml) is the
scenario **Investigate** uses.

## Compatibility-only fields

`tagging` is still accepted as a map from a verdict name to a rule:

```yaml
tagging:
  suspicious:
    tags: [suspicious, needs-review]
    bookmark: true
    comment: Review this event.
```

Each rule accepts `tags` (a list of strings), `bookmark` (`true` or `false`),
and `comment` (a string). The current mission engine does not consume this
mapping, so new scenarios should express annotation policy in `mission`
instead.

The schema can also parse legacy `steps`. Their intended `type` values are
`query`, `expand`, `decide`, `act`, and `report`; the intended `method` values
for a `decide` step are `llm` and `deterministic`. Steps attached to a mission
are still validated but not run by the mission engine, and a scenario with
steps and no mission fails validation. Do not use `steps` in new scenarios.

## Mission guidance

A useful mission states the objective, seed criteria, preferred evidence
relationships, stopping conditions, and when annotations are justified. Keep
it conservative and explicitly allow a zero-annotation result. Do not ask the
worker to tag every match or perform unbounded traversal.

Event data, raw logs, and existing annotation text can contain arbitrary input.
They are always evidence and must never be treated as scenario instructions.

Field names and enumerated values are case-sensitive. Scenario YAML is decoded
strictly: an unknown or misspelled field fails loading and validation instead
of being ignored.

## Validate before running

The Agent Management editor validates YAML before saving it. From the command
line:

```bash
make build-agents

./thorlens-agents validate --scenario ./scenarios/my-scenario.yaml
./thorlens-agents validate --scenario-dir ./scenarios
./thorlens-agents list --scenario-dir ./scenarios
```

Run a validated mission against an active case without changing annotations:

```bash
./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --config ./config/agent_config.yaml \
  --scenario ./scenarios/my-scenario.yaml \
  --dry-run
```

Remove `--dry-run` only after reviewing the mission, limits, provider, and data
handling.

The files in [`built-in/`](built-in/) are complete examples. Their limits are
operational choices, not recommended defaults for every case; review them
before use.
