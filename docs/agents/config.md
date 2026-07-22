# Agent Configuration

The agent configuration file defines LLM provider settings, default limits, safety settings, and MCP server connection details.

## Location

Default location: `~/.thorlens-agents/config.yaml`

You can override with the `--config` flag when running scenarios.

## Configuration Schema

```yaml
# LLM Provider settings
providers:
  openai:
    enabled: false
    api_key: "${OPENAI_API_KEY}"  # Environment variable expansion
    model: "gpt-5.6-terra"
    base_url: ""  # Optional custom endpoint

  anthropic:
    enabled: false
    api_key: "${ANTHROPIC_API_KEY}"
    model: "claude-sonnet-4-6"
    base_url: ""  # Optional custom endpoint

  openrouter:
    enabled: false
    api_key: "${OPENROUTER_API_KEY}"
    model: "google/gemini-3.5-flash"
    base_url: "https://openrouter.ai/api/v1"

  ollama:
    enabled: false
    cloud: false
    base_url: "http://localhost:11434"
    model: "gemma4:31b"
    api_key: ""  # Required only when cloud: true

# LLM request and response controls (apply to every provider)
llm:
  timeout_seconds: 120
  retry_attempts: 2
  structured_output_retries: 1
  max_output_tokens: 4096

# Default limits (can be overridden per scenario)
default_limits:
  max_events_per_step: 100
  max_events_per_expansion: 10
  max_total_actions: 500
  max_context_tokens: 8000
  rate_limit_rpm: 60  # Requests per minute

# Safety settings
safety:
  require_cloud_explicit: true  # Must pass --allow-cloud for cloud providers
  redaction:
    strip_hostnames: false
    strip_usernames: false
    strip_paths: false
    strip_ips: false

# MCP server connection (can be overridden by --server flag)
mcp:
  server_url: "http://127.0.0.1:8080/sse"
  timeout_seconds: 30
  retry_attempts: 3
```

## Provider Configuration

### OpenAI

- **enabled**: Set to `true` to enable OpenAI provider
- **api_key**: Your OpenAI API key (use `${OPENAI_API_KEY}` for env var)
- **model**: Model name (default: `gpt-5.6-terra`)
- **base_url**: Optional custom endpoint (leave empty for default)

### Anthropic

- **enabled**: Set to `true` to enable Anthropic provider
- **api_key**: Your Anthropic API key (use `${ANTHROPIC_API_KEY}` for env var)
- **model**: Model name (default: `claude-sonnet-4-6`)
- **base_url**: Optional custom endpoint (leave empty for default)

### OpenRouter

- **enabled**: Set to `true` to enable OpenRouter provider
- **api_key**: Your OpenRouter API key (use `${OPENROUTER_API_KEY}` for env var)
- **model**: OpenRouter model slug (default: `google/gemini-3.5-flash`)
- **base_url**: OpenRouter OpenAI-compatible endpoint (default: `https://openrouter.ai/api/v1`)

### Ollama (Local)

- **enabled**: Set to `true` to enable Ollama
- **base_url**: Ollama server URL (default: `http://localhost:11434`)
- **model**: Model name (default: `gemma4:31b`)
- **cloud**: Set to `true` to use Ollama Cloud directly at `https://ollama.com/api`
- **api_key**: Your Ollama Cloud API key. Required when `cloud` is `true`

When `cloud` is enabled, the default model is `gemma4:cloud` and the cloud API uses Ollama's native `/api/chat` endpoint.

Gemini is not currently implemented. Existing Gemini configuration fields are retained only for compatibility.

## LLM Request and Response Controls

These top-level settings apply to whichever provider is selected:

- **timeout_seconds**: Maximum time to wait for one LLM request, from 1 to 3600 seconds (default: 120).
- **retry_attempts**: Total attempts for transient request or response-read failures, from 1 to 10. The default of `2` means the initial request plus one retry.
- **structured_output_retries**: Corrective retries after an empty or malformed structured response, from 1 to 3. The default of `1` means at most two structured-output attempts in total: the initial attempt plus one corrective retry.
- **max_output_tokens**: Maximum number of tokens requested for each LLM response, from 1 to 1,000,000 (default: 4096).

Values outside these ranges are rejected when configuration is loaded or saved, so the displayed settings always match runtime behavior.

## Default Limits

These limits apply to all scenarios unless overridden in the scenario YAML:

- **max_events_per_step**: Maximum events to process in a single step (default: 100)
- **max_events_per_expansion**: Maximum events to fetch per expansion (default: 10)
- **max_total_actions**: Maximum total actions (tags/comments/bookmarks) per run (default: 500)
- **max_context_tokens**: Maximum context tokens for LLM calls (default: 8000)
- **rate_limit_rpm**: Rate limit in requests per minute (default: 60)

## Safety Settings

- **require_cloud_explicit**: If `true`, you must pass `--allow-cloud` flag to use cloud providers (OpenAI, Anthropic, OpenRouter, Ollama Cloud, Gemini). Default: `true` for security.

- **redaction**: Settings for redacting sensitive data before sending to LLM:
  - **strip_hostnames**: Remove hostnames from event data
  - **strip_usernames**: Remove usernames from event data
  - **strip_paths**: Remove file paths from event data
  - **strip_ips**: Remove IP addresses from event data

## MCP Server Connection

- **server_url**: MCP server SSE endpoint (default: `http://127.0.0.1:8080/sse`)
- **timeout_seconds**: Request timeout in seconds (default: 30)
- **retry_attempts**: Number of retry attempts on failure (default: 3)

## Environment Variable Expansion

You can use environment variables in the config file:

```yaml
providers:
  openai:
    api_key: "${OPENAI_API_KEY}"
```

The `${VAR_NAME}` syntax will be expanded to the actual environment variable value.

## Example Configuration

```yaml
providers:
  anthropic:
    enabled: true
    api_key: "${ANTHROPIC_API_KEY}"
    model: "claude-sonnet-4-6"

llm:
  timeout_seconds: 180
  retry_attempts: 2
  structured_output_retries: 1
  max_output_tokens: 4096

default_limits:
  max_events_per_step: 50
  max_total_actions: 200

safety:
  require_cloud_explicit: true
  redaction:
    strip_hostnames: true
    strip_usernames: true

mcp:
  server_url: "http://127.0.0.1:8080/sse"
  timeout_seconds: 60
```
