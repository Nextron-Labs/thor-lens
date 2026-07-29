# Agent Configuration

THOR Lens uses one agent configuration for the Agent Management UI, embedded
agent workers, and the optional standalone agent CLI. The configuration selects
an enabled LLM provider, defines reliability controls and limits, and controls
whether case data may be sent to cloud providers.

## Configuration locations

When THOR Lens is started from the repository root:

- The server and Agent Management UI read `./config/agent_config.yaml`.
- If that file does not exist, the server falls back to
  `~/.thorlens-agents/config.yaml`.
- Saving from the UI writes `./config/agent_config.yaml`; a newly created file
  uses mode `0600`.
- `thorlens-agents run` reads `./config/agent_config.yaml` by default and accepts
  an explicit path through `--config`.

The `config/` directory is ignored by Git because configuration files may
contain API keys. Do not commit a populated agent configuration.

## Configuring agents in the UI

Open **Agent Management** and select **Configure LLM** to enable providers and
select the default provider used by agent jobs.

The **Default provider** selector only shows supported providers that are
enabled. Saving is rejected if a default provider is not enabled.

Supported runtime providers:

- `openai`
- `anthropic`
- `openrouter`
- `ollama` in local or cloud mode

Gemini fields remain in the data model for compatibility, but Gemini is not an
implemented runtime provider and cannot be selected as the default.

## Configuration example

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
    base_url: "http://localhost:11434"
    model: "gemma4:31b"
    api_key: ""

llm:
  timeout_seconds: 120
  retry_attempts: 2
  structured_output_retries: 1
  max_output_tokens: 4096

default_limits:
  max_events_per_step: 100
  max_events_per_expansion: 10
  max_total_actions: 500
  max_context_tokens: 8000
  rate_limit_rpm: 60

safety:
  require_cloud_explicit: true
  redaction:
    strip_hostnames: false
    strip_usernames: false
    strip_paths: false
    strip_ips: false

mcp:
  server_url: "http://127.0.0.1:8080/mcp"
  timeout_seconds: 30
  retry_attempts: 3
```

Environment variables in the form `${VAR_NAME}` are expanded when the file is
loaded.

## Default provider behavior

`default_provider` is required when at least one supported provider is enabled.
It must name an enabled provider.

Configurations created before this field existed are migrated in memory by
selecting the first enabled provider in this order:

1. OpenAI
2. Anthropic
3. OpenRouter
4. Ollama

Save the configuration once to persist the explicit choice.

## Provider settings

### OpenAI

- `enabled`: Enables the provider.
- `api_key`: OpenAI API key.
- `model`: Model name.
- `base_url`: Optional compatible endpoint override.

### Anthropic

- `enabled`: Enables the provider.
- `api_key`: Anthropic API key.
- `model`: Model name.
- `base_url`: Optional endpoint override.

### OpenRouter

- `enabled`: Enables the provider.
- `api_key`: OpenRouter API key.
- `model`: OpenRouter model slug.
- `base_url`: Defaults to `https://openrouter.ai/api/v1`.

### Ollama

Local mode uses an Ollama server such as `http://localhost:11434`.

Cloud mode:

```yaml
providers:
  ollama:
    enabled: true
    cloud: true
    base_url: "https://ollama.com/api"
    model: "gemma4:cloud"
    api_key: "${OLLAMA_API_KEY}"
```

Cloud mode requires an API key. It is treated as a cloud provider for safety
approval.

## LLM reliability controls

These settings apply to every provider:

| Setting | Valid range | Default | Meaning |
|---|---:|---:|---|
| `timeout_seconds` | 1–3600 | 120 | Maximum duration of one LLM request |
| `retry_attempts` | 1–10 | 2 | Total attempts for transient request failures |
| `structured_output_retries` | 1–3 | 1 | Corrective retries after malformed structured output |
| `max_output_tokens` | 1–1,000,000 | 4096 | Requested response token limit |

Out-of-range values are rejected when configuration is loaded or saved.

## Default execution limits

Scenario limits override these values when specified.

| Setting | Default | Meaning |
|---|---:|---|
| `max_events_per_step` | 100 | Events processed in one operation |
| `max_events_per_expansion` | 10 | Events fetched during one expansion |
| `max_total_actions` | 500 | Tags, comments, and bookmarks allowed per run |
| `max_context_tokens` | 8000 | Context budget for model calls |
| `rate_limit_rpm` | 60 | Model requests per minute |

## Safety and cloud approval

When `require_cloud_explicit` is `true`, standalone CLI runs using OpenAI,
Anthropic, OpenRouter, or Ollama Cloud require `--allow-cloud`.

Redaction options remove selected data classes before model calls:

- `strip_hostnames`
- `strip_usernames`
- `strip_paths`
- `strip_ips`

Review these settings before sending forensic case data to a cloud service.

## Standalone CLI

The Agent Management UI does not require a separate executable. It runs agent
workers inside the main `thorlens serve` process.

The standalone CLI is optional:

```bash
make build-agents

./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --config ./config/agent_config.yaml \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

Build the CLI for the current operating system instead of relying on a binary
compiled on another machine.
