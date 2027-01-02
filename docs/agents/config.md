# Agent configuration

THOR Lens uses one YAML configuration for the Agent Management UI, embedded
workers, and the optional standalone agent CLI. It selects an enabled model
provider, controls request reliability and evidence size, and defines data
handling for model calls.

Provider settings determine where analysis runs. The resulting verdict schema,
assessment provenance, Case-lane behavior, and duplicate-comment suppression
are described in
[Structured assessment lifecycle](scenarios.md#structured-assessment-lifecycle).

## Configuration files

The server keeps its configuration in `config/agent_config.yaml` below its data
directory: `thorlens serve --data-dir <dir>`, or the working directory without
it. The banner of `thorlens serve` prints the absolute path. Below,
`./config/agent_config.yaml` stands for that file.

- The server first reads `./config/agent_config.yaml`.
- If that file cannot be loaded, it falls back to
  `~/.thorlens-agents/config.yaml`, then to built-in defaults. A missing file
  falls back silently; a file that exists but fails to load (invalid YAML, a
  value out of range, a disabled default provider, no read permission) is
  reported as a warning in the server log with its path and the reason.
- A run started from Agent Management reads the same files, but a file that
  exists and fails to load is not skipped: the start is refused (HTTP `500`)
  with the file's path and the reason, so a run never starts with other
  settings than the stored ones. Fix the file, or save the settings again. A
  start request cannot bring its own settings either: one that carries
  `config` is refused (HTTP `400`).
- Saving from Agent Management writes `./config/agent_config.yaml` atomically
  (a temporary file in the same directory is flushed and renamed over it), with
  mode `0600`: an existing file that others could read is made private before
  it is replaced. On Windows the mode only clears the read-only attribute; who
  may read the file is set by the access list of its folder, which a folder in
  the user's profile restricts to that user.
- Agent Management shows the fallback settings for a file it cannot load, so
  saving from there would replace that file. Before it does, the unreadable
  file is copied to `./config/agent_config.yaml.bak`. The copy is made once: an
  existing `.bak` is never overwritten, so remove it to keep a newer backup. If
  the copy cannot be written, the save is refused.
- `thorlens-agents run` reads `./config/agent_config.yaml` by default and accepts
  another file with `--config`. Without the default file it uses the built-in
  defaults; a file that exists but does not load stops the run with its path
  and the reason. The CLI does not read `~/.thorlens-agents/config.yaml`.
- A key that is not a setting, such as a misspelled `timeout_secs`, does not
  stop a file from loading, but it is ignored: the server log (or the CLI's
  stderr) gets a warning with the file, the line, and the key. Saving from
  Agent Management drops such keys.

The `config/` directory is ignored by Git because it may contain API keys. Do
not commit, paste, or log a populated configuration. The configuration API
returns blank API-key fields and, per provider, `has_key`, which says whether a
key is stored. Saving a blank field keeps the stored key (including a `${VAR}`
reference, see [Example](#example)), with two exceptions: `"has_key": false`
removes it, and a base URL with another scheme, host, or port clears it (see
[Configure in the web UI](#configure-in-the-web-ui)).

## Configure in the web UI

Open **Agent Management → Configure LLM**. The modal opens on **LLM Providers**,
with the default provider and a visible **Data privacy** summary. Choose **Review
privacy** or open the **Privacy** tab to see where evidence is sent and configure
redaction. Each redaction option has its own On/Off toggle, explanation, and
example. Enable one or more providers and select the default used by new jobs.
Saving fails if the selected default is disabled. Reliability and Context have
separate tabs. A number field can be cleared while a new value is typed; left
empty, it shows its previous value again. Closing the modal with unsaved
changes asks whether to discard them.

If the configuration cannot be loaded at all (for example while no case is
active), the modal shows the error and **Retry** instead of a form, so that
settings built from defaults are never saved over the stored ones.

If `./config/agent_config.yaml` exists but does not load, the modal shows the
fallback settings (see [Configuration files](#configuration-files)) under a
warning with the file and the reason, and **Save** stays disabled until **Replace
the unreadable configuration file** is checked. To keep that file's settings,
fix it and open the modal again. `GET /api/agents/config` reports this case in
an additional `load_error` field; it is not a setting, and a save that sends it
back is rejected like any other unknown field.

API key fields are always empty, because the server never returns a key. A
provider with a stored key shows **Key stored** and **Remove key**; leave the
field blank to keep the key, or choose **Remove key** (and **Keep key** to take
that back) and save to delete it. A key is saved without the blanks around it;
a key with a space or a control character inside is refused.

A key belongs to the endpoint it was saved for. When a save changes a
provider's base URL to another scheme, host, or port and leaves its key field
blank, the stored key is removed instead of being sent to the new host. The
dialog warns about this under the key field before you save, and after the save
it stays open and names the provider whose key was removed, so that you can
enter the key for the new endpoint. A new path on the same host keeps the key.

A base URL set or changed in the dialog (or through the API) must be `https`,
or `http` to this machine or a private network, and must not contain a user
name or password. `http` is accepted for:

- `localhost`, `127.0.0.0/8`, and `::1`;
- `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, and `fc00::/7`;
- names below `.local`, `.home.arpa`, `.docker.internal`, or
  `.containers.internal`, and names without a dot, such as a container's.

`http` sends evidence and the API key unencrypted. The dialog says so for every
address except this machine's; use it only on a network you trust. A base URL
written into the file by hand, such as `http` to a public name, keeps working,
and the configuration API keeps it when a save does not change it.

**Test connection** below a provider sends one short request, without case
data, with the settings as the dialog shows them, saved or not. It says how
long the model took, or why it did not answer: a wrong address, key, or model
shows here instead of in a run. It stores nothing. A blank key field stands for
the stored key, but only for the endpoint that key was saved for.

Redaction is optional and all four options default to off. Save applies your
choices to new runs; the Start Agent dialog shows what is redacted and what is
sent as it is, with the selected provider, model and endpoint host and whether
that endpoint is local or cloud (see
[Run a scenario](scenarios.md#agent-management)).

Implemented providers are:

- `openai`
- `anthropic`
- `openrouter`
- `ollama` in local or cloud mode
- `openai_compatible`, a server that speaks the OpenAI chat API, such as oMLX,
  LM Studio, vLLM, or llama.cpp (see [Local model servers](#local-model-servers))

Gemini fields remain in the serialized data model for compatibility, but there
is no direct Gemini runtime provider. A Gemini-family model can be reached
through OpenRouter when that provider supports it.

## Example

```yaml
default_provider: ollama

providers:
  openai:
    enabled: false
    api_key: "${OPENAI_API_KEY}"
    model: "gpt-5.6-terra"
    base_url: ""

  anthropic:
    enabled: false
    api_key: "${ANTHROPIC_API_KEY}"
    model: "claude-sonnet-4-6"
    base_url: ""

  openrouter:
    enabled: false
    api_key: "${OPENROUTER_API_KEY}"
    model: "google/gemini-3.5-flash"
    base_url: "https://openrouter.ai/api/v1"

  ollama:
    enabled: true
    cloud: false
    api_key: ""
    model: "gemma4:31b"
    base_url: "http://localhost:11434"

  openai_compatible:
    enabled: false
    api_key: ""
    model: "Qwen3.5-9B-MLX-4bit"
    base_url: "http://localhost:8000/v1"

llm:
  timeout_seconds: 120
  retry_attempts: 2
  structured_output_retries: 1
  max_output_tokens: 4096

default_limits:
  max_events_per_expansion: 10
  max_context_tokens: 8000

safety:
  redaction:
    strip_hostnames: false
    strip_usernames: false
    strip_paths: false
    strip_ips: false
```

`${VAR_NAME}` references in `api_key` values are expanded from the environment
after the YAML has been parsed, so the content of a variable can never change
the structure of the file. If the named variable is absent, the value becomes
empty and an enabled cloud provider will fail when it needs that credential.

`api_key` is the only setting that may hold a reference. A reference in any
other setting, such as `model`, `base_url`, or `default_provider`, makes the
file invalid: the server reports it as a file that does not load (see
[Configuration files](#configuration-files)) with the setting and the
reference, and `thorlens-agents` stops with the same reason. Earlier releases
expanded references in every setting, which let a model name or base URL carry
any variable of the server's environment into model requests and run records;
write such values into the file directly.

Only the braced form with a plain name (letters, digits, and underscores, not
starting with a digit) is a reference. A `$` anywhere else, including `$NAME`
and `$$`, is kept as written, so a key or token that contains `$` works
unchanged. Shell-style defaults such as `${VAR:-value}` are not supported.

Agent Management keeps references when it saves. The configuration API returns
the settings as they are written in the file, with the API key blank, so a save
from the UI never replaces `${OPENAI_API_KEY}` with the key's value. Workers
and the CLI use the expanded key.

## Provider fields

Every provider accepts:

| Field | Meaning |
|---|---|
| `enabled` | Makes the provider available for default selection. |
| `api_key` | Provider credential; use an environment-variable reference where practical. |
| `model` | Provider-specific model identifier. |
| `base_url` | Optional endpoint override; required for `openai_compatible`. A trailing `/` is ignored. Agent Management accepts a new value only for `https`, or `http` to this machine or a private network; see [Configure in the web UI](#configure-in-the-web-ui). |

`ollama` additionally accepts `cloud`. Local mode normally uses
`http://localhost:11434` and calls Ollama's native chat API, `/api/chat`
(`/api` is appended unless the base URL already ends in it), with a context
window sized for the run; see
[Local Ollama context window](#local-ollama-context-window). A local base URL
that ends in `/v1`, such as `http://proxy.example:4000/v1`, selects Ollama's
OpenAI-compatible API instead, for a proxy that speaks only the OpenAI
protocol. That API cannot set the context window.

Cloud mode normally uses:

```yaml
providers:
  ollama:
    enabled: true
    cloud: true
    api_key: "${OLLAMA_API_KEY}"
    model: "gemma4:cloud"
    base_url: "https://ollama.com/api"
```

Cloud mode requires an API key and is treated as cloud data processing.

`anthropic` calls `/v1/messages` below its base URL. A `/v1` at the end of the
base URL is not repeated, so the address of a local server works with and
without it.

## Local model servers

Use the **OpenAI-compatible server** provider for a model server on this
machine or your network:

```yaml
default_provider: openai_compatible

providers:
  openai_compatible:
    enabled: true
    api_key: "${LOCAL_LLM_API_KEY}"
    model: "Qwen3.5-9B-MLX-4bit"
    base_url: "http://localhost:8000/v1"
```

| Field | Value |
|---|---|
| `base_url` | The server's address. `/v1` is added when the address has no path, and a copied `/chat/completions` at the end is removed. |
| `model` | The name the server lists for the model (`GET /v1/models`). |
| `api_key` | Only if the server asks for one. oMLX does unless its key check is turned off; its dashboard shows the key. |

Then choose **Test connection**. Common answers:

| Answer | Cause |
|---|---|
| `connection refused` | The server does not run, listens on another port, or listens only on its own loopback interface while THOR Lens runs on another machine or in a container. |
| `401` | The server wants a key, or another one. |
| `404` that names models | The model name is not one the server lists. |
| `404` without a model | The path is wrong. The address usually ends in `/v1`. |
| `did not answer within …` | The model is still loading, or is too slow for `timeout_seconds`. |

- **THOR Lens in a container:** `localhost` is the container itself. Use
  `http://host.docker.internal:8000/v1` for a server on the Docker host (on
  Linux, start the container with
  `--add-host=host.docker.internal:host-gateway`), and let the model server
  listen on an address the container can reach.
- **Context window:** the OpenAI protocol cannot set it. Give the model a window
  of at least the value from the table in
  [Local Ollama context window](#local-ollama-context-window) in the server's
  settings.
- **Slow models:** raise `timeout_seconds` when a call ends with *did not answer
  within*, and `max_output_tokens` for a model that reasons before it answers.
  The defaults are enough for a 9B model on a recent Mac: `Qwen3.5-9B-MLX-4bit`
  in oMLX 0.8.9 finished the scenario **Top score neighborhood triage** on a
  case of 1,787 records in 8 minutes, with 45 calls of 9 seconds each (median)
  and 29 seconds at most.
- **Answer format:** THOR Lens sends the JSON schema of the answer it needs
  (`response_format` with `json_schema`), which keeps a small model to the right
  fields. When the server refuses it, the run goes on with the plain JSON mode,
  and then without a format. A local Ollama gets the schema as well. The other
  providers and Ollama Cloud use the plain JSON mode, in which a small model may
  answer with other fields, so do not reach a local server through them.

For Ollama, use the `ollama` provider: it sets the context window itself. The
same scenario and case with `qwen3.5:9b` in Ollama 0.40.26 took 22 minutes, with
35 calls of 33 seconds each (median) and 75 seconds at most. Unlike in the oMLX
run, the model reasoned before each answer, which took most of that time.

## Choosing a model

- **Leaderboards mislead.** Security triage has asymmetric costs: benign
  findings sent to review waste analyst time, while a suppressed threat can
  hide an incident.
- **Benchmark.** The
  [Nextron THOR AI Benchmarks](https://nextron-labs.github.io/thor-ai-benchmarks/#explorer?preset=cw-vs-balanced-ots)
  compare models on enriched THOR findings: critical miss rate, false review
  load, threat capture rate and the Balanced Operational Triage Score (OTS).
- **No best model.** Weigh the safety level, the acceptable analyst workload,
  deployment and data control, cost and speed.
- **A baseline only.** The benchmark rates one finding at a time, without
  tools, memory, feedback or customer context. In THOR Lens, results also
  depend on the scenario, the tools and the case.
- **Background:**
  [Why I Built My Own LLM Benchmark for THOR Finding Triage](https://cyb3rops.medium.com/why-i-built-my-own-llm-benchmark-for-thor-finding-triage-c8492e3997dc).

## Default-provider migration

If a configuration from an older release enables providers but omits
`default_provider`, THOR Lens selects the first enabled implementation in this
order:

1. OpenAI
2. Anthropic
3. OpenRouter
4. Ollama
5. OpenAI-compatible server

Save once to persist the explicit choice. If no provider is enabled, an empty
default is valid, but a run cannot perform model analysis.

## Reliability controls

These settings apply to all providers:

| Setting | Valid range | Runtime default | Meaning |
|---|---:|---:|---|
| `timeout_seconds` | 1–3600 | 120 | Timeout for one provider HTTP request. |
| `retry_attempts` | 1–10 | 2 | Total attempts for transient request failures. |
| `structured_output_retries` | 1–3 | 1 | Corrective retries after malformed structured output. |
| `max_output_tokens` | 1–1,000,000 | 4096 | Requested response-token ceiling. |

Out-of-range values are rejected on load or save. Provider APIs may impose a
smaller model-specific output limit.

When a structured answer stops at `max_output_tokens` before it is complete
(OpenAI and OpenRouter `finish_reason: "length"`, Anthropic
`stop_reason: "max_tokens"`, Ollama `done_reason: "length"`), the next attempt
doubles the limit, up to 1,000,000, and asks the model for a brief answer.
This retry counts against `structured_output_retries` and happens at most once
per model call. If no attempt is left, the retry is cut off as well, or the
model rejects the larger limit, the call fails with an error that names
`llm.max_output_tokens` and its value. Reasoning models count their hidden reasoning against the same limit
and can stop before they write any answer, so they usually need a higher value.

The answer to a structured request is the last JSON object in the model's
text that fits the expected structure, so an example or a draft the model
writes before its answer is not taken for it. Prose, code fences, or a value
of another shape around it are passed over, and so is reasoning that the model
writes before `</think>` when the server does not separate it: a draft of the
answer there never counts. A JSON object that is broken or cut off is not
searched for a smaller object inside it; the answer counts as malformed
structured output.

A provider response larger than 8 MiB fails the request without a retry.
Errors quote at most the first 1,024 characters of a provider response, for
example of a proxy's error page.

Each attempt is a request to the provider and counts against the scenario's
`max_llm_calls` and `max_llm_tokens`: with `retry_attempts: 2` and
`structured_output_retries: 1`, one model call can take up to four requests.
A provider that refuses the key, its access, or the model fails the run at
once, and five calls in a row that fail at the provider fail it too (see
[`scenarios.md`](scenarios.md#limits-and-outcomes)). The run's error names the
HTTP status and the provider's message, cut to 300 characters, with the
configured key and anything that looks like a key replaced by `[redacted]`.

## Evidence context limits

| Setting | Runtime default | Meaning |
|---|---:|---|
| `max_events_per_expansion` | 10 | Maximum events admitted by one evidence expansion. |
| `max_context_tokens` | 8000 | Approximate evidence-context budget for a model call. Local Ollama also sizes its context window from it. |

When the analyzed event alone exceeds `max_context_tokens`, it is cut step by
step, the evidence that costs least first, until it fits: existing comments
beyond a quarter of the budget, the oldest agent comment first and then the
oldest analyst comment; detail and reference values longer than 1,024 bytes
and detail lists longer than 20 entries; the same at 256 bytes and 5 entries;
references beyond the first five; the remaining references; detail fields,
the largest first, so that the command, path, and hashes stay longest; reason
values longer than 256 bytes; and only then the THOR reasons. Each step leaves
a note in the event's `evidence_notes`, and the run's trace records an
"Evidence trimmed to fit the budget" entry that lists the steps and says
whether the reasons were kept in full. A required lineage event, the seed or
parent of a score-shadow child, that does not fit is cut the same way into
half the room that is left. Earlier versions dropped the details, reasons, and
references of such an event all at once, so the findings with the most THOR
reasons were judged on their title and score.

Scenario limits separately bound wall time, task attempts, model calls,
relationship depth, repetition, and annotation actions. See
[`scenarios.md`](scenarios.md).

### Local Ollama context window

Ollama runs each prompt in a context window of `num_ctx` tokens and cuts a
longer prompt without an error, so the model answers on part of the
instructions and evidence. Its default window is small (4096 tokens on
machines with less than 24 GiB of VRAM), while an analysis call at the default
limits sends about 3,100 tokens of instructions and up to 8,000 tokens of
evidence, and reserves 4,096 tokens for the answer.

Every local Ollama request therefore sets `num_ctx` from
`max_context_tokens` and `max_output_tokens`: about 3,800 tokens for the
longest instructions and a corrective retry, plus `max_context_tokens`, plus a
quarter of both for evidence such as hashes and paths that needs more tokens
than the estimate of 4 characters per token, plus `max_output_tokens`, rounded
up to a multiple of 1,024.

| `max_context_tokens` | `max_output_tokens` | `num_ctx` |
|---:|---:|---:|
| 4000 | 4096 | 14,336 |
| 8000 (default) | 4096 (default) | 19,456 |
| 16000 | 4096 | 29,696 |
| 8000 | 16384 | 31,744 |

- The request's `num_ctx` takes precedence over `OLLAMA_CONTEXT_LENGTH` and a
  Modelfile `num_ctx` for these calls.
- Every call of a run asks for the same window, so Ollama does not reload the
  model between calls. Only the one retry of an answer cut off at
  `max_output_tokens` asks for a larger window along with the larger output
  limit, which reloads the model.
- A larger window needs more memory. If the model no longer fits in GPU memory
  (`ollama ps` shows a CPU share), lower `max_context_tokens`.
- Ollama reports how many prompt tokens the model saw (`prompt_eval_count`).
  When that count shows a cut prompt, the run logs one warning with the count,
  `num_ctx`, and the estimate. Older Ollama versions cut a prompt to exactly
  the window, current versions to about half of it, and a count below half the
  estimate means the window was smaller than requested (for example, the
  model's maximum context). Lower `max_context_tokens` or use a model with a
  longer context.

Ollama Cloud requests set no `num_ctx`: cloud models run at their maximum
context.

A base URL that ends in `/v1` uses the OpenAI-compatible API, which cannot set
`num_ctx`, so the Ollama server's window applies. Set `OLLAMA_CONTEXT_LENGTH`
on that server, or create a model with `PARAMETER num_ctx` in a Modelfile, to
at least the value from the table. Earlier releases sent every local request
to `/v1`, appending it to the base URL; a proxy that speaks only the OpenAI
protocol and is configured without `/v1` now receives native `/api/chat`
requests, so add `/v1` to its base URL.

## Privacy and redaction

Forensic evidence may contain sensitive hostnames, user names, paths, and IP
addresses. The four `strip_*` settings redact those classes from structured
evidence before built-in agent model calls, including calls to local models.
They also apply to investigation relationships, to the case's existing tags
shown to the model, and to the mission and goal text sent to the model.
They do not alter the original case evidence or configure external MCP clients.

Redaction replaces each identity with a pseudonym that stays the same for the
whole run: the first user it masks is `USER_1` in every field, path, and
command line of every request, and `HOST_n`, `DIR_n`, and `IP_n` work the same
way, so the model can still tell that two events concern the same user or
host. Spellings that differ only in case share a pseudonym. Redaction masks
only the identifying part of a value, never a whole command line or URL, so
file names, arguments, hashes, rule names, URLs, and standard system locations
stay visible to the model. Earlier versions replaced every path, including the
rest of a command line after a drive letter, with `[REDACTED_PATH]`, and missed
the process `owner`, `DOMAIN\user`, UNC hosts, and the eventlog `Computer`
field.

| UI toggle | Configuration key | Masked | Kept |
|---|---|---|---|
| Hostnames | `strip_hostnames` | Host and computer fields (`hostname`, `Computer`, `WorkstationName`, `server`, and similar), the event hostname, the host of a UNC path (`\\fileserver\share`), the domain of an account, the host a THOR log or audit trail is named after (`WS01_thor_2026-08-06_0912.txt`), and each of these names wherever no letter or digit touches it in later text, also in a file name such as `WS01_report.txt`. | `localhost`. |
| Usernames | `strip_usernames` | User, owner, and account fields (a process `owner`, `TargetUserName`, `SamAccountName`, and similar), `DOMAIN\user` and `user@domain` in text, the user folder of a path (`C:\Users\alice`, `/home/alice`), and each of these users wherever no letter or digit touches it in later text. | Built-in principals and folders such as `NT AUTHORITY\SYSTEM`, `BUILTIN\Users`, `Administrator`, `Public`, and `Default`. |
| File paths | `strip_paths` | Each directory name of a path that is not a standard location, and the share of a UNC path. | The drive, standard directories (`Windows`, `System32`, `Program Files`, `ProgramData`, `AppData`, `Temp`, `/usr`, `/etc`, and similar), administrative shares (`C$`, `ADMIN$`, `IPC$`, `SYSVOL`), and the file name. |
| IP addresses | `strip_ips` | IPv4 addresses. | `0.0.0.0`, loopback addresses, and `255.255.255.255`. |

The domain of an account (`CORP` in `CORP\alice`) and a computer account
(`WS01$`) name a domain or a computer, so they are masked like hosts when
Hostnames or Usernames is on. A local account's domain is its computer's name
and gets that computer's pseudonym. A host or user is masked in free text
once the run has seen it in one of these places, so a name that first appears
only in a file name or message, before any field names it, reaches the model
until then; and a short user name that is also an ordinary word, such as
`admin`, is masked as that word too. In text, `DOMAIN\user` is recognized when
it stands alone and the domain is written in upper case, as Windows writes
NetBIOS names, or is a host already seen in the run. A path is recognized after
a drive letter, a UNC prefix, or a `/` that starts a word; a directory name
with blanks counts as one only when its words contain no dot and do not start
with `-`, so that `Program Files` is one directory and the arguments after a
file name are not.

What the model writes with these pseudonyms is turned back into the real names
before THOR Lens stores it: the assessment summary, each tag and comment the
agent adds, and the reason and model-written relationship recorded with them,
so analysts read `CORP\alice`, not `HOST_2\USER_1`. Only pseudonyms that the
run issued are replaced; text that only looks like one, such as `USER_99` when
the run masked three users, is stored as the model wrote it. A tag that the
real name would make invalid, for example with a blank or a backslash, keeps
the pseudonym. The run's trace shows the model's text as written, with
pseudonyms, and a follow-up search the model proposes searches for the text it
wrote.

Masking can remove context useful for analysis. Pattern-based redaction reduces exposure but is not
a guarantee that arbitrary sensitive content in commands or raw data will be
removed.

Cloud providers (OpenAI, Anthropic, OpenRouter, and Ollama Cloud) need no
separate approval step, in the web workflow or in the standalone CLI: enabling
and selecting one is the operator's configuration decision. Review the provider,
model, retention terms, and case-handling policy before you do. Starting a run
sends evidence to the configured model; saving configuration alone does not
start a run or send case evidence.

The former `safety.require_cloud_explicit` setting and the CLI flag
`--allow-cloud` are deprecated and ignored. Files and scripts that still contain
them keep working, and saving the configuration drops the key.

Saves from earlier versions also wrote an `mcp` block (`server_url`,
`timeout_seconds`, `retry_attempts`) that nothing read: the CLI takes
`--server`, and the server gives its workers its own endpoint. The block is
ignored, and saving drops it.

Local Ollama and an OpenAI-compatible server avoid a cloud transfer only when
their configured base URL actually points to a local service.

## Standalone CLI

The separate binary is optional; Agent Management runs workers inside
`thorlens serve`.

```bash
make build-agents

./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --config ./config/agent_config.yaml \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

Useful run flags:

| Flag | Meaning |
|---|---|
| `--server` | Active THOR Lens MCP URL; default `http://127.0.0.1:8080/mcp`. A bare host and the legacy `/sse` and `/mcp/sse` paths are mapped to `/mcp`; only `http` and `https` URLs are accepted. |
| `--config` | Configuration file; default `./config/agent_config.yaml`. |
| `--scenario` | Mission YAML to run; required. |
| `--dry-run` | Perform retrieval and model analysis without changing annotations. |
| `--max-actions` | Override the scenario annotation-action limit. |
| `--debug` | Print verbose operational details and enable debug-level logging on stderr. Without it only warnings and errors are logged. After the run, the statistics and the thinking log go to `agent-debug-<time>.log` in the working directory; a file that cannot be written is reported on stderr. |

Build this binary on the operating system where it will run. A binary compiled
for another platform is not portable.
