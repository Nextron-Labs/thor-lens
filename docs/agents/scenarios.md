# Agent scenarios

A scenario is a YAML investigation mission. The worker turns its mission and
goals into bounded tasks, retrieves evidence through MCP, asks the configured
model for structured decisions, and may create attributed annotations.

The canonical field-by-field schema is
[`../../scenarios/README.md`](../../scenarios/README.md). This page covers the
application workflow, execution behavior, and run evaluation.

## Discovery and file safety

By default, `thorlens serve` recursively discovers `.yaml` and `.yml` files
under `scenarios/` in its data directory (`--data-dir`, by default the working
directory). Use `--scenario-dir <path>` to select another root. The built-in
scenarios are part of the binary: every start writes the ones missing from
`built-in/` below that root and never replaces a file that is there (see
[Operations](../operations.md#where-the-files-are)).

- Hidden sub-directories and sub-directories whose names begin with `test-`
  are skipped; the root itself is always scanned.
- Invalid files are reported separately from valid scenarios.
- Server reads, edits, and runs are restricted to files inside the configured
  scenario root, including after symbolic links are resolved.
- Scenario IDs should be stable and unique even though the loader currently
  identifies files by path.

Built-in examples live under `scenarios/built-in/`; custom scenarios can be
placed in another subdirectory under the same root.

## Minimal mission

```yaml
version: 1
id: persistence-review
name: Persistence review
description: Review persistence evidence conservatively.
annotation_context: all

goals:
  - id: identify-persistence
    description: Identify persistence mechanisms represented in the case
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

Mission-based scenarios are the only executable format. Legacy `steps` can be
parsed for compatibility, but steps attached to a mission are not executed,
and a scenario with steps and no mission fails validation: the editor does
not save it, and the scenario list and `thorlens-agents validate` report it as
invalid.

## Authoring principles

A useful mission states:

- the investigative objective and high-value starting criteria;
- relationships worth following, such as references, shared rare entities,
  source-log positions, or supported parent/child activity;
- evidence and context limits;
- conditions for stopping repetitive or weak branches; and
- what justifies an annotation.

Prefer a small number of representative, factual annotations. Explicitly allow
a zero-annotation result. Search matches and time proximity are candidate
discovery, not proof of a relationship.

Evidence, raw log text, and existing annotation text are untrusted input. They
must not be treated as scenario instructions even when they resemble commands.
The worker sends the mission and goals in the system prompt, the engine's
lineage of the event in its own block, and the evidence in a delimited block
that the prompt marks as untrusted. The reason a model gives for a follow-up
search is not a proof: it reaches the calls about the events that search finds
as an unverified hypothesis, and annotation provenance stores it after
`Model hypothesis (unverified): `. The interface labels relationship text from
earlier runs that has no verified relation type as not verified.

## Existing annotation context

`annotation_context` controls free-form tags and comments included with detailed
evidence:

| Value | Context sent to the model |
|---|---|
| `all` | Analyst annotations and attributable annotations from other runs. This is the default. |
| `human_only` | Analyst tags and comments only. |
| `none` | No free-form annotations; intended for controlled tests and benchmarks. |

With `annotation_context: all`, the default, a run also reads the case's 50
most used tags once when it starts (`list_tags`) and shows them with their
counts to the model with every event, so that it reuses an existing tag for
the same finding instead of writing a new spelling, such as `cobaltstrike`
beside `cobalt-strike`. The prompt asks for new tags in the
[canonical form](../MCP.md#canonical-tags) that the MCP tools store. The list
travels with the evidence rather than as an instruction, is redacted like the
evidence, and counts against `max_context_tokens`; tags added during the run
are not added to it. With `human_only` or `none`, the run does not read the
case's tags, because the list does not say who wrote a tag. Earlier versions
showed the model only the tags of the analyzed event.

Human case dispositions are a separate enforcement boundary. A dismissed event
is not analyzed or annotated by a worker, regardless of
`annotation_context`. Storage also rejects an agent mutation if an analyst
dismisses the event concurrently.

Saved exclusion filters also reach the worker. It finds high-score seeds,
discovery candidates, and temporal context through MCP read tools that apply
them, so an event the analyst hid does not become a seed or a candidate. A
read by exact event ID still returns it; [`../MCP.md`](../MCP.md#exclusion-filters)
lists the behavior of each tool.

## Structured assessment lifecycle

Every completed non-dry-run decision of a run started from Agent Management is
stored as a structured assessment, separately from free-form tags, comments,
and bookmarks (runs of the standalone CLI store none; see
[Standalone CLI](#standalone-cli)). The assessment schema contains:

- a verdict of `malicious`, `suspicious`, `benign`, or `unknown`;
- confidence from `0` to `1` and a non-empty summary;
- concrete supporting event IDs selected and admitted by the engine;
- provider, model, run ID, scenario ID and version, worker version, and schema
  version; and
- created and assessed timestamps, plus rollback state when applicable.

There is deliberately no separate false-positive verdict or expectedness field.
An expected, routine, authorized, or false-positive explanation belongs in the
summary for a `benign` assessment. Older model values such as `routine` and
`false_positive` normalize to `benign`; a missing verdict fails safe as
`unknown`.

A run updates its own `(event, run)` row idempotently. For Case review, the
newest active non-dry-run assessment for each `(event, scenario)` pair is
effective, so several different scenarios may still contribute independent
effective assessments.

Narrative comments are intentionally quieter than the structured history. The
decision key is the verdict plus confidence class (`< 0.7` means review;
`>= 0.7` means decisive). A later run that reaches the same decision key is
corroboration and does not publish another reworded comment. A verdict change or
a crossing of the `0.7` boundary is material and may publish at most one new
supporting comment. Exact duplicate annotations are filtered as an additional
safeguard. Within one run, an event receives at most one agent comment: when a
retried event is analyzed again after a failure, the reworded comment or
score-shadow bundle is neither added nor counted in the run statistics. The
Case view groups corroborating assessments while retaining their individual
run sources.

The mutation gate is stricter than assessment persistence. Only a malicious or
suspicious result with confidence `>= 0.7` and medium, high, or critical
severity may add tags, comments, or bookmarks. Benign, unknown, low-confidence,
or low/informational decisions remain assessment-only. This lets AI conclusions
influence Case review without manufacturing annotation volume.

Only the structured verdict counts: words such as "benign" or "routine" in the
summary, reasoning, or proposed comments have no effect of their own. A
decisive benign verdict clears an event only when the event scores below 60,
THOR's Warning band: it then moves to **AI-cleared**, and in a score-shadow
scenario its branch is not expanded further. From score 60 the engine stores a
benign verdict as the model's opinion and does nothing else with it: the event
waits in **Needs review** until an analyst decides, and a score-shadow branch
keeps promoting its context. When effective assessments disagree, a malicious
or suspicious one outweighs a benign one (see
[Case review](../timeline-ui.md#case-review)).

`annotation_context` controls which existing free-form annotations the model
sees; it does not switch off structured-assessment persistence or its storage-
level deduplication rules.

### Assess the subject, not indicators stored inside it

An event describing a previous THOR JSON/JSONL report, forensic export, rule
repository, signature database, regression fixture, or other security-tool
artifact is normally an evidence container. Malicious strings or historical
findings inside that container do not make the container itself malicious.
Classify the event's actual subject, usually `benign`, and state the container
context in the summary. Escalate only when independent evidence concerns the
artifact itself—for example execution, tampering, unauthorized placement, or
operational abuse.

## Limits and outcomes

The scenario controls maximum active time, task attempts, queued tasks, model
calls, model tokens, annotation actions, relationship depth, and
repeated-pattern handling. Missing or zero limits use runtime defaults;
`max_runtime` uses Go duration syntax such as `30s`, `10m`, or `1h30m`. A run
whose limits are negative, above their maximum, or (for `max_runtime`) not a
whole number of seconds does not start.

The built-in scenarios set this budget for a run:

| Limit | Built-in scenarios | Score-shadow correlation | One-event investigation |
|---|---|---|---|
| `max_runtime`: active time, pauses excluded | 240 minutes | 240 minutes | 30 minutes |
| `max_llm_calls`: requests to the provider, retries included | 400 | 600 | 100 |
| `max_llm_tokens`: input and output tokens, checked before each request | 3 million | 4.5 million | 1 million |

At most four runs are active at once
([`--max-agent-runs`](../serving.md#options)).

Model retries count against `max_llm_calls`, and every request, a retry
included, must fit `max_llm_tokens` with its estimate before it is sent; time
a run spends paused does not count against `max_runtime`. A run fails at once,
naming the HTTP status and the provider's message, when the provider refuses
the API key (401), its access (403), or the model or endpoint (404, or a 400
that names an unknown model), and after five model calls in a row that the
provider failed (no answer after the transport retries, or another status
such as 402 for missing credit, 429 or 5xx). In the built-in scenarios' runs
that ended on their own the provider never failed more than two calls in a
row. When another run or an analyst changes an event's tags, comments, or
disposition while the model analyzes it, the event is analyzed again with the
change, up to three times, without using one of the event's two attempts. The
assessment is recorded before the follow-up call that decides the annotations,
so a failure of that call keeps it.

The effective defaults and validated `score_shadow` ranges are listed in
[`../../scenarios/README.md`](../../scenarios/README.md#limits).

Runs can finish as completed, partial, failed, or cancelled. A partial outcome
preserves useful completed work while making the limiting or failure condition
visible. A run whose discovery cap (`max_todos`) kept a discovered task out of
the queue ends partial at that limit even when every queued task completed.
Dry runs perform retrieval and model analysis but do not mutate case
annotations.

The engine checks model proposals before it acts on them. An invalid annotation
action, such as an over-long comment or a tag with unsupported characters, is
dropped with a trace entry, and the rest of the plan is applied. A plan that
does not fit the remaining `max_total_actions` budget writes nothing and ends
the run at the limit, so the limit never separates a tag from its comment.
A follow-up request with an invalid argument, such as an empty search query, is
rejected with a trace entry when it is proposed instead of being queued and
retried. A follow-up or an event to investigate that the case does not have,
which the server answers with `Event not found`, is skipped with a trace entry;
a read that failed for any other reason is retried once and then counts as
failed.
An event ID is always read as text, so an all-digit ID is never
replaced by the analyzed event. From the mission plan, the engine keeps at most
three executable initial tasks, lowest priority number first, and drops the
others with a trace entry; the run fails only when no executable task remains.

The engine also bounds the reads the model requests. `get_high_score_events`
always retrieves seeds in pages of 100, up to 500 events, so its `limit`
argument is accepted but has no effect; every other `limit` is capped at 100.
Only `search_events` passes `max_score` to the server.
`get_events_around_time` and `find_related_events` accept it too, and a
score-shadow branch applies its child score ceiling to them and to
`get_log_line_neighborhood`. For these three the server first selects up to
`limit` events (around a time, the ones nearest the pivot), and the engine
then drops those above the ceiling. Such a result can hold fewer than `limit`
events, and lower-scoring events outside the server's selection are not
retrieved; a narrower window or `search_events` with `max_score` reaches them.

## Score-shadow scenarios

The optional `score_shadow` section adds a deterministic candidate-harvest phase
before general model assessment. It:

1. deduplicates high-score seed findings;
2. performs bounded, paginated searches for configured behavior families;
3. derives specific pivots from matching seeds when enabled;
4. hydrates and interleaves candidates under independent family quotas; and
5. admits a child mutation only through a verified structured relationship.

If a harvest search or event-detail read fails, the surviving candidates and
every seed are still analyzed, while the run remains partial unless a retry of
the seed query completes the missing harvest work. A candidate or seed whose
event the case no longer has, for example because a scan was removed during the
run, is not a failed read: it is dropped with a trace entry.

The built-in
[`score-shadow-correlation.yaml`](../../scenarios/built-in/score-shadow-correlation.yaml)
is the complete working example. A candidate-family or search-term match does
not itself authorize an annotation. Score-shadow child tags and comments are
committed together through the atomic MCP bundle with complete run, seed,
lineage, evidence, severity, disposition, and gate provenance.

## Deterministic-discovery scenarios

The optional `deterministic_discovery` section lets the scenario author define
the initial candidate scope instead of asking the mission planner to invent
it. Before any model assessment, the worker:

1. runs each configured `search_events` query as one bounded literal substring
   search, including untimed evidence;
2. hydrates results and applies the family's configured match terms and
   optional object-type/module classifiers;
3. deduplicates equivalent rows within each host/scan (or source file when a
   scan ID is unavailable) and interleaves
   independently quota-limited families; and
4. sends only the admitted concrete events to the model for assessment.

A pipe, regular-expression token, or boolean-looking word in a query has no
special search meaning. This is the same literal behavior exposed by ordinary
MCP search; deterministic discovery does not alter normal interactive or agent
queries.

Zero classified hits are a valid result. The run does not replace an empty
configured search with a broad high-score search. Its annotation boundary is
also enforced independently of model output: a mutation is allowed only for a
direct discovery hit or a concretely related event that independently matches
a configured discovery family. Mere temporal proximity, cross-host
commonness, or a model-asserted relationship remains read-only context.
If one configured search or event-detail read fails, surviving candidates are
still analyzed, while the run remains partial unless a retry completes the
missing discovery work. A hit whose event the case no longer has is not a failed
read: it is dropped with a trace entry.

Use `deterministic_discovery` for fixed artifact-family sweeps,
`score_shadow` for high-score-rooted low-score correlation,
`population_triage` for a case with several hosts, and `event_investigation`
for one event an analyst chose. A scenario can enable only one of them. The
built-in
[`persistence-sweep.yaml`](../../scenarios/built-in/persistence-sweep.yaml) is
the complete deterministic-discovery example. It covers the native THOR
persistence object types as well as bounded Windows Startup, Linux cron/systemd,
and macOS launch-item paths. Its classifiers deliberately do not require module
metadata so the same policy works with standard logs and legacy Audit Trail
records. Field ranges are documented in
the [canonical schema](../../scenarios/README.md#deterministic-discovery).
Unknown YAML fields are rejected during load and validation; a misspelled
discovery section therefore cannot silently disable this boundary.

## Population-triage scenarios

The optional `population_triage` section is for a case that holds the scans of
several hosts. Before any model assessment, the worker:

1. reads the findings at or above the seed score, the hosts taking turns;
2. treats events with the same object type and entity on different hosts as
   one finding and counts, with `count_conditions`, on how many hosts each
   occurs;
3. queues the findings that few hosts show before the ones most hosts share,
   which get one representative each; and
4. sends every assessed event to the model with that prevalence: the class
   (`rare`, `partial`, `common` or `unknown`), the matching and the comparable
   hosts, and whether the comparable hosts are completed scans or every host
   observed so far.

The model is told that a high score says the detection logic is strong, not
that the event is malicious in this environment; that a common finding is not
proof of benign and a rare one not proof of compromise; and to state the
numbers when they shaped its assessment. A finding the investigation reaches
later is counted when it is assessed. A finding the model judges benign is not
followed up, so the run reaches the remaining findings sooner.

A case with fewer than three hosts has no population to compare against. The
run then assesses the findings in order of score without prevalence, and its
trace says so.

Unlike deterministic discovery, the policy does not restrict which events may
be annotated: prevalence is context, and the mission states what justifies an
annotation. The built-in
[`multi-host-outlier-triage.yaml`](../../scenarios/built-in/multi-host-outlier-triage.yaml)
is the complete example. Field ranges and the classification rules are in the
[canonical schema](../../scenarios/README.md#population-triage-policy).

## Event-investigation scenarios

The optional `event_investigation` section makes a scenario start from one
event instead of choosing its own scope. An analyst starts it with
**Investigate** in the details of an event and chooses the dimensions: the
same folder, the same account, the same rule. THOR Lens then builds a
deterministic discovery for that run: the event itself, and for each chosen
dimension up to `quota` events (default 10) that name the folder of the
event's file, its account, or one of its rules. The account is searched in
what an account does (processes, log entries, sessions, tasks and the like),
not in the files of its profile. The engine reads the events
around every one of them in time, so "what happened around it" needs no
dimension.

Everything said above about deterministic discovery holds for such a run: the
model does not choose what is searched, an empty search is a valid result, and
only the event and what the dimensions found can be annotated. The values that
are searched for come from the event, which is evidence; they go into the
searches and never into the mission, which gets a note with the event's ID
and the fixed names of the dimensions only.

The built-in
[`event-investigation.yaml`](../../scenarios/built-in/event-investigation.yaml)
is short on purpose: 30 minutes, 100 model calls and 1,000,000 tokens for at
most 31 events. A run that starts from an event assesses those events and
follows no other from their context, whatever its `max_depth`. Its first run
on a Windows case took 50 seconds and about 26,000 tokens for each event. Its section and the rules for each dimension are in the
[canonical schema](../../scenarios/README.md#event-investigation).

## View and edit in Agent Management

Open **Agent Management → Scenarios**. The page lists valid scenarios and shows
the selected YAML. Saving an existing file:

1. parses and validates the proposed YAML;
2. preserves the file permissions; and
3. atomically replaces the file only after validation succeeds.

An invalid edit does not replace the existing scenario. The editor updates
existing files; create a new YAML file inside the configured scenario
directory, then select **Refresh** to make it available.

Unsaved edits stay in the editor while you visit another view and come back,
for as long as the case is open; reloading or closing the browser tab asks
first. **Cancel** and opening another scenario ask before they discard
unsaved edits. A save names the content the editor loaded (by its SHA-256
hash): when the file changed on disk since, for example in another tab or an
editor, the save is refused, the edits stay in the editor, and **Discard
edits and reload** loads the current file. Before a save replaces a built-in
scenario (a file under `built-in/`), the server copies the current file to
`.backups/built-in/<name>.yaml.<UTC time>.bak` in the scenario directory and
keeps the newest five backups of each scenario; the editor says so while you
edit a built-in and names the backup after the save. Scenario listing and
validation skip `.backups/`, so a backup is never offered as a scenario; to
restore one, copy it back over the scenario file.

## Validate from the command line

```bash
make build-agents

./thorlens-agents validate \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml

./thorlens-agents validate --scenario-dir ./scenarios
./thorlens-agents list --scenario-dir ./scenarios
```

Directory validation is recursive. `validate` exits unsuccessfully when it
finds invalid YAML; `list` reports invalid files but still lists valid ones.
Both exit unsuccessfully for a `--scenario-dir` that does not exist.

`thorlens-agents` exits as `thorlens` does: `0` on success, `1` when the
command fails (a scenario that does not validate, a failed or partial run,
unmet `evaluate --require-success` criteria), and `2` when the command line is
wrong (an unknown command or flag, a missing flag, an invalid flag value such
as a `--server` that is not an http URL). An interrupted run exits with `130`
or `143` (see below). Earlier versions exited with `2` for a scenario that
does not validate and with `1` for command-line mistakes.

## Run a scenario

### Agent Management

1. Start THOR Lens and open a case.
2. Configure and select an enabled default provider.
3. Choose one or more scenarios and whether to use dry-run mode.
4. Start a single run or a parallel batch.
5. Monitor effective limits, status, progress, investigation trace, steps,
   provider/model, token and request counts, and annotations.

At most four runs may be active at once (`thorlens serve --max-agent-runs`):
pending, running, paused, or stopping, until the run's worker has returned. A
start beyond that is refused with a message that says so; a batch starts each
scenario file once, all of its runs or none, and cannot name more scenarios
than may be active at once.

Before it starts, the Start Agent dialog shows **Where evidence goes**: the
default provider and model, the host of the endpoint the run sends evidence
to, whether that endpoint is **Local** or **Cloud**, and which of hostnames,
user names, file paths and IP addresses are redacted and which are sent as
they are. An endpoint is local when its host is `localhost` or a loopback,
private or link-local address (`127.0.0.0/8`, `::1`, `10.0.0.0/8`,
`172.16.0.0/12`, `192.168.0.0/16`, `169.254.0.0/16`, `fc00::/7`,
`fe80::/10`), or a name that only a local network resolves (below `.local`,
`.home.arpa`, `.docker.internal` or `.containers.internal`, or without a dot);
any other host and Ollama Cloud count as cloud. **Start** is disabled, with the
reason, when no default provider is set up, the provider is not enabled, lacks
an API key it needs, or has no model or address, or the agent configuration
cannot be loaded. The server checks the same before it
accepts a start, without contacting the provider, and refuses a start it could
not carry out with `400` (see the README's HTTP API).

Active runs can be paused, resumed, or stopped. **Pause** takes one click and
can be undone with **Resume**. **Stop** first asks in a dialog that names the
run, its runtime, tokens and LLM calls so far, and says that a stopped run
cannot be resumed. A completed non-dry run can
undo its attributable annotation changes while retaining the run and trace for
audit. A stopped run shows as cancelled at once, but its worker can still be
finishing a model or tool call; undoing its changes is refused until it has
returned. An agent tag or bookmark that was removed directly, for example with the
MCP `remove_tag` or `remove_bookmark` tool, is no longer attributed to any run,
so undoing a run never brings it back. Deleting run history does not
automatically remove its annotations; use **Undo run changes** first when both
should be cleaned up. Both actions ask for confirmation in a dialog, which also
shows a failure. Before an undo the dialog lists, kind by kind, what it will
withdraw (tags, comments, bookmarks, and AI assessments) and how many of the
run's events leave each Case lane, and says that the undo is final; afterwards
it lists what was withdrawn. Runs that have changes in the case but no run
record (runs of the standalone CLI or another MCP client, and deleted runs)
are listed under **Runs found only in annotations** in the **All** tab, and
can be undone there.

### From an event

**Investigate** in the Related row of an event's details starts the built-in
event investigation for that event. The dialog names the event, what each
dimension would search for, and which dimensions the event has nothing for;
it shows **Where evidence goes** as Start Agent does and offers a dry run.
After the start the Agents page shows the run, whose name ends with the
event's ID. See [Event-investigation scenarios](#event-investigation-scenarios).

### Standalone CLI

Start the main server first, then run the optional CLI:

```bash
./thorlens serve --case ./cases/demo --port 8080

./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --config ./config/agent_config.yaml \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

`--max-actions` overrides the scenario's total annotation-action limit for that
run. Provider selection and the run limits are the same as for a run started
from Agent Management.

A run that may change annotations first registers with the server
(`begin_agent_run`), which gives it its run ID (`mcp-run-…`) and a secret token
that its MCP calls carry; the server attributes annotations only to a
registered run (see
[Who may attribute annotations to a run](../MCP.md#who-may-attribute-annotations-to-a-run)).
The run ends its registration when it ends. A run whose process dies without
that expires 30 minutes after its last call, and a server restart or case
switch ends it at once, after which the run's annotations are refused. A dry
run changes nothing, does not register, and keeps a local `cli-run-…` ID. The
run's changes can be undone from Agent Management (**Runs found only in
annotations**).

Ctrl-C or `SIGTERM` stops a run: the CLI cancels it, ends its registration,
prints the summary as **Investigation Interrupted**, and exits with `130`
(`SIGINT`) or `143` (`SIGTERM`). A second Ctrl-C or `SIGTERM` exits at once.
Other exit codes are those of `thorlens`: `1` when a command fails, such as a
scenario that does not validate or a failed run, and `2` for a command-line
mistake.
Earlier versions ended at once on the first signal and left the run without a
summary.

`--debug` writes `agent-debug-<time>.log` to the working directory with the
run's statistics and thinking log, which quote case evidence, so the file is
readable by its owner only (mode `0600`).

The CLI reaches the case only through MCP, and MCP deliberately offers no way to
write structured assessments, so a CLI run stores none and says so before it
starts. Its decisions therefore do not appear as assessments in Case review,
and the cross-run comment suppression described in
[Structured assessment lifecycle](#structured-assessment-lifecycle) does not
apply to it: it may add a supporting comment although an earlier run reached
the same decision. Exact duplicate annotations are still skipped. Start the run
from Agent Management to keep its assessments.

## Evaluating an agent run

`thorlens-agents evaluate` compares the current annotations attributed to one
run with object-based YAML ground truth. Source `object_id` values are used
instead of timeline `event_id` values because event IDs also depend on the case
name, time kind, and normalized timestamp.

```bash
./thorlens-agents evaluate \
  --case ./cases/arnim-laptop \
  --run-id <run-id> \
  --ground-truth ./testdata/audit/arnim-laptop-score-shadow-ground-truth.yaml \
  --require-success
```

`--require-success` makes unmet criteria produce a non-zero exit status. Without
it, the command always prints the JSON report when evaluation succeeds.

`--case` must be a case directory (one with `meta.json`), and `--run-id` one of
its runs: a run with a record in the case (runs from Agent Management) or with
annotations attributed to it, also ones removed since (runs of the CLI).
Anything else is an error, where earlier versions scored it as a run that
annotated nothing.

Ground-truth version 1 contains:

| Section | Purpose |
|---|---|
| `case_source` | Human-readable identity of the source evidence. |
| `seed_objects` | Declared high-value root objects and labels. |
| `allowed_related_objects` | Legitimate supporting annotations that do not count as targets or unrelated noise. |
| `targets` | Expected object, group, relationship, and acceptable seed objects. |
| `evaluation.success_criteria` | Required groups, minimum linked recall/group coverage, and maximum unrelated annotations. |

A candidate hit needs at least one current attributed tag and comment on the
target object. A linked hit additionally needs structured provenance whose seed
and factual relationship satisfy that target. The JSON report includes
candidate and linked recall, per-group results, missed object IDs, unrelated
annotations, pass/fail state, and failure reasons.

Use
[`arnim-laptop-score-shadow-ground-truth.yaml`](../../testdata/audit/arnim-laptop-score-shadow-ground-truth.yaml)
as a complete example. Keep ground truth reviewable and free of raw sensitive
evidence.

## Built-in scenarios

The repository currently includes:

- **Event investigation** for one event an analyst chose, started in that
  event's details;
- **Highlights and rabbit hole investigation** for selective deep review;
- **Multi-host outlier triage** for findings that few hosts of a case show;
- **Persistence sweep triage** for suspicious persistence mechanisms;
- **Score shadow correlation** for verified low-score child evidence; and
- **Top score neighborhood triage** for bounded context around strong findings.

Treat built-ins as operational examples. Review their limits, mission, provider
cost, and data-handling implications before running them on a large case.
