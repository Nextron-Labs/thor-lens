import { describe, expect, it } from 'vitest';
import type { AgentConfigResponse, ProviderConfig } from '../api/types';
import { isLocalHost, runDestination } from './agentDestination';

function configWith(settings: Partial<ProviderConfig>): AgentConfigResponse {
  const off: ProviderConfig = { enabled: false, model: '' };
  return {
    default_provider: 'openai_compatible',
    providers: {
      openai: off,
      anthropic: off,
      openrouter: off,
      ollama: off,
      gemini: off,
      openai_compatible: { enabled: true, model: 'my-model', base_url: 'http://localhost:8000/v1', has_key: false, ...settings },
    },
    llm: { timeout_seconds: 120, retry_attempts: 2, structured_output_retries: 1, max_output_tokens: 4096 },
    default_limits: { max_events_per_expansion: 10, max_context_tokens: 8000 },
    safety: { redaction: { strip_hostnames: false, strip_usernames: false, strip_paths: false, strip_ips: false } },
  };
}

describe('isLocalHost', () => {
  it.each([
    ['localhost', true], ['127.0.0.1', true], ['[::1]', true], ['192.168.1.10', true], ['mac-studio.local', true],
    ['host.docker.internal', true], ['ollama', true],
    ['api.openai.com', false], ['8.8.8.8', false], ['metadata.google.internal', false], ['local.example', false],
  ])('%s: %s', (host, local) => {
    expect(isLocalHost(host)).toBe(local);
  });
});

describe('runDestination for an OpenAI-compatible server', () => {
  it('is ready without a key and names the endpoint', () => {
    expect(runDestination(configWith({}), null)).toMatchObject({
      ready: true, provider: 'OpenAI-compatible server', model: 'my-model', host: 'localhost:8000', local: true,
    });
    expect(runDestination(configWith({ base_url: 'https://llm.example/v1' }), null)).toMatchObject({ ready: true, local: false });
  });

  it('is not ready without an address or a model', () => {
    expect(runDestination(configWith({ base_url: '' }), null)).toMatchObject({ ready: false, reason: expect.stringContaining('no usable endpoint') });
    expect(runDestination(configWith({ model: ' ' }), null)).toMatchObject({ ready: false, reason: expect.stringContaining('no model') });
  });
});
