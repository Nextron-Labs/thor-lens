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

  ollama:
    enabled: true  # Default for offline mode
    base_url: "http://localhost:11434"
    model: "qwen3.5:9b"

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

### Ollama (Local)

- **enabled**: Set to `true` to enable Ollama (default for offline mode)
- **base_url**: Ollama server URL (default: `http://localhost:11434`)
- **model**: Model name (default: `qwen3.5:9b`)

Anthropic and Gemini are not currently implemented. Existing configuration fields are retained only for compatibility.

## Default Limits

These limits apply to all scenarios unless overridden in the scenario YAML:

- **max_events_per_step**: Maximum events to process in a single step (default: 100)
- **max_events_per_expansion**: Maximum events to fetch per expansion (default: 10)
- **max_total_actions**: Maximum total actions (tags/comments/bookmarks) per run (default: 500)
- **max_context_tokens**: Maximum context tokens for LLM calls (default: 8000)
- **rate_limit_rpm**: Rate limit in requests per minute (default: 60)

## Safety Settings

- **require_cloud_explicit**: If `true`, you must pass `--allow-cloud` flag to use cloud providers (OpenAI, Anthropic, Gemini). Default: `true` for security.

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
  ollama:
    enabled: true
    base_url: "http://localhost:11434"
    model: "qwen3.5:9b"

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
