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

When the application runs from the repository root:

- The server first reads `./config/agent_config.yaml`.
- If that file cannot be loaded, it falls back to
  `~/.thorlens-agents/config.yaml`, then to built-in defaults. A missing file
  falls back silently; a file that exists but fails to load (invalid YAML, a
  value out of range, a disabled default provider, no read permission) is
  reported as a warning in the server log with its path and the reason.
- Saving from Agent Management writes `./config/agent_config.yaml` atomically
  (a temporary file in the same directory is flushed and renamed over it), with
  mode `0600` when the file is created. An existing file keeps its permissions.
- Agent Management shows the fallback settings for a file it cannot load, so
  saving from there would replace that file. Before it does, the unreadable
  file is copied to `./config/agent_config.yaml.bak`. The copy is made once: an
  existing `.bak` is never overwritten, so remove it to keep a newer backup. If
  the copy cannot be written, the save is refused.
- `thorlens-agents run` reads `./config/agent_config.yaml` by default and accepts
  another file with `--config`.

The `config/` directory is ignored by Git because it may contain API keys. Do
not commit, paste, or log a populated configuration. The configuration API
returns blank API-key fields; saving a blank field preserves the already stored
key (including a `${VAR}` reference, see [Example](#example)) rather than
erasing it.

## Configure in the web UI

Open **Agent Management → Configure LLM**. The modal opens on **LLM Providers**,
with the default provider and a visible **Data privacy** summary. Choose **Review
privacy** or open the **Privacy** tab to see where evidence is sent and configure
redaction. Each redaction option has its own On/Off toggle, explanation, and
example. Enable one or more providers and select the default used by new jobs.
Saving fails if the selected default is disabled. Reliability and Context have
separate tabs.

Redaction is optional and all four options default to off. Save applies your
choices to new runs; the Start Agent dialog shows the saved On/Off state of
every option alongside the selected provider and model.

Implemented providers are:

- `openai`
- `anthropic`
- `openrouter`
- `ollama` in local or cloud mode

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

`${VAR_NAME}` references in string values are expanded from the environment
after the YAML has been parsed, so the content of a variable can never change
the structure of the file. If the named variable is absent, the value becomes
empty and an enabled cloud provider will fail when it needs that credential.

Only the braced form with a plain name (letters, digits, and underscores, not
starting with a digit) is a reference. A `$` anywhere else, including `$NAME`
and `$$`, is kept as written, so a key or token that contains `$` works
unchanged. Shell-style defaults such as `${VAR:-value}` are not supported.

Agent Management keeps references when it saves. The configuration API returns
`model`, `base_url`, and the other settings as they are written in the file,
with the API key blank, so a save from the UI never replaces
`${OPENAI_API_KEY}` with the key's value. Workers and the CLI use the expanded
values.

## Provider fields

Every provider accepts:

| Field | Meaning |
|---|---|
| `enabled` | Makes the provider available for default selection. |
| `api_key` | Provider credential; use an environment-variable reference where practical. |
| `model` | Provider-specific model identifier. |
| `base_url` | Optional endpoint override. |

`ollama` additionally accepts `cloud`. Local mode normally uses
`http://localhost:11434`. Cloud mode normally uses:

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

## Default-provider migration

If a configuration from an older release enables providers but omits
`default_provider`, THOR Lens selects the first enabled implementation in this
order:

1. OpenAI
2. Anthropic
3. OpenRouter
4. Ollama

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

## Evidence context limits

| Setting | Runtime default | Meaning |
|---|---:|---|
| `max_events_per_expansion` | 10 | Maximum events admitted by one evidence expansion. |
| `max_context_tokens` | 8000 | Approximate evidence-context budget for a model call. |

Scenario limits separately bound wall time, task attempts, model calls,
relationship depth, repetition, and annotation actions. See
[`scenarios.md`](scenarios.md).

## Privacy and redaction

Forensic evidence may contain sensitive hostnames, user names, paths, and IP
addresses. The four `strip_*` settings redact those classes from structured
evidence before built-in agent model calls, including calls to local models.
They also apply to investigation relationships and to the mission and goal text
sent to the model. Hostname matching in free text uses hostnames
already observed in the run's evidence.
They do not alter the original case evidence or configure external MCP clients.

| UI toggle | Configuration key | Recognized evidence |
|---|---|---|
| Hostnames | `strip_hostnames` | Host/computer fields and occurrences of the event hostname. |
| Usernames | `strip_usernames` | User fields and recognized usernames in home-folder paths. |
| File paths | `strip_paths` | Path/directory fields and recognized Windows or Unix absolute paths in text. |
| IP addresses | `strip_ips` | IPv4 addresses in evidence text. |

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

Local Ollama avoids a cloud transfer only when its configured base URL actually
points to a local service.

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
| `--debug` | Print verbose operational details and enable debug-level logging on stderr. Without it only warnings and errors are logged. |

Build this binary on the operating system where it will run. A binary compiled
for another platform is not portable.
