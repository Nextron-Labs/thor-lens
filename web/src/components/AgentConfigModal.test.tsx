// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { AgentConfigModal } from './AgentConfigModal';

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

// The configuration as GET /api/agents/config sends it: API keys are blank.
function storedConfig() {
  const provider = (model: string, baseURL = '') => ({
    enabled: false,
    api_key: '',
    model,
    base_url: baseURL,
  });
  return {
    default_provider: 'openai',
    providers: {
      openai: { ...provider('gpt-test'), enabled: true },
      anthropic: provider('claude-test'),
      openrouter: provider('router-test', 'https://openrouter.ai/api/v1'),
      ollama: provider('gemma4:31b', 'http://localhost:11434'),
      gemini: provider(''),
    },
    llm: {
      timeout_seconds: 300,
      retry_attempts: 3,
      structured_output_retries: 2,
      max_output_tokens: 8192,
    },
    default_limits: { max_events_per_expansion: 25, max_context_tokens: 12000 },
    safety: {
      redaction: {
        strip_hostnames: false,
        strip_usernames: false,
        strip_paths: false,
        strip_ips: false,
      },
    },
  };
}

type ProviderBody = ReturnType<typeof storedConfig>['providers']['openai'] & { has_key?: boolean };
let savedBodies: Array<ReturnType<typeof storedConfig> & { providers: Record<string, ProviderBody> }>;
// The answers to the next GET requests; the stored configuration once they
// are used up.
let getResponses: Array<() => Response>;
// The answers to the next saves; {"status":"ok"} once they are used up.
let postResponses: Array<() => Response>;

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  savedBodies = [];
  getResponses = [];
  postResponses = [];
  vi.stubGlobal('fetch', vi.fn(async (_input: RequestInfo | URL, init: RequestInit = {}) => {
    if ((init.method ?? 'GET').toUpperCase() === 'POST') {
      savedBodies.push(JSON.parse(String(init.body)));
      return postResponses.shift()?.() ?? new Response(JSON.stringify({ status: 'ok' }), { status: 200 });
    }
    return getResponses.shift()?.() ?? jsonResponse(storedConfig());
  }));
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function openModal(onClose = vi.fn()) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentConfigModal opened onClose={onClose} />
    </MantineProvider>,
  );
  await screen.findByRole('tab', { name: 'LLM Providers' });
  return onClose;
}

function timeoutField(): HTMLInputElement {
  return screen.getByRole('textbox', { name: 'Request Timeout (seconds)' }) as HTMLInputElement;
}

describe('AgentConfigModal number fields', () => {
  it('keeps a cleared field empty while the analyst types a new value', async () => {
    await openModal();
    fireEvent.click(screen.getByRole('tab', { name: 'Reliability' }));

    fireEvent.change(timeoutField(), { target: { value: '' } });
    expect(timeoutField().value).toBe('');
    fireEvent.change(timeoutField(), { target: { value: '45' } });
    expect(timeoutField().value).toBe('45');
    fireEvent.blur(timeoutField());

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].llm.timeout_seconds).toBe(45);
  });

  it('restores the previous value when a cleared field loses focus', async () => {
    await openModal();
    fireEvent.click(screen.getByRole('tab', { name: 'Context' }));
    const field = screen.getByRole('textbox', { name: 'Events Per Expansion' }) as HTMLInputElement;

    fireEvent.change(field, { target: { value: '' } });
    expect(field.value).toBe('');
    fireEvent.blur(field);
    expect(field.value).toBe('25');

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].default_limits.max_events_per_expansion).toBe(25);
  });
});

describe('AgentConfigModal unsaved changes', () => {
  it('closes at once when nothing changed', async () => {
    const onClose = await openModal();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('asks before it discards changes', async () => {
    const onClose = await openModal();
    const model = screen.getAllByRole('textbox', { name: 'Model' })[0] as HTMLInputElement;
    fireEvent.change(model, { target: { value: 'gpt-other' } });

    fireEvent.click(screen.getByRole('button', { name: 'Close agent configuration' }));
    const discard = screen.getByRole('dialog', { name: 'Discard unsaved changes?' });
    fireEvent.click(within(discard).getByRole('button', { name: 'Keep editing' }));
    expect(screen.queryByRole('dialog', { name: 'Discard unsaved changes?' })).toBeNull();
    expect(onClose).not.toHaveBeenCalled();
    expect(model.value).toBe('gpt-other');

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Discard unsaved changes?' }))
      .getByRole('button', { name: 'Discard changes' }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(savedBodies).toEqual([]);
  });

  it('lets Escape close only the discard dialog while it is open', async () => {
    const onClose = await openModal();
    fireEvent.change(screen.getAllByRole('textbox', { name: 'Model' })[0], { target: { value: 'gpt-other' } });

    fireEvent.keyDown(document.body, { key: 'Escape' });
    expect(screen.getByRole('dialog', { name: 'Discard unsaved changes?' })).toBeTruthy();
    fireEvent.keyDown(document.body, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Discard unsaved changes?' })).toBeNull();
    expect(screen.getByRole('dialog', { name: 'Agent Configuration' })).toBeTruthy();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('closes without asking after a save', async () => {
    const onClose = await openModal();
    fireEvent.change(screen.getAllByRole('textbox', { name: 'Model' })[0], { target: { value: 'gpt-other' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole('dialog', { name: 'Discard unsaved changes?' })).toBeNull();
  });
});

// The configuration as GET /api/agents/config sends it with a stored OpenAI and
// OpenRouter key: has_key, never the key.
function configWithStoredKeys() {
  const config = storedConfig();
  return {
    ...config,
    providers: {
      openai: { ...config.providers.openai, has_key: true },
      anthropic: { ...config.providers.anthropic, has_key: false },
      openrouter: { ...config.providers.openrouter, has_key: true },
      ollama: { ...config.providers.ollama, has_key: false },
      gemini: { ...config.providers.gemini, has_key: false },
    },
  };
}

// The key fields in page order: OpenAI, Anthropic, OpenRouter (Ollama's shows
// only in cloud mode).
function keyFields(): HTMLInputElement[] {
  return Array.from(document.querySelectorAll<HTMLInputElement>('input[type="password"]'));
}

describe('AgentConfigModal API keys', () => {
  it('shows which providers have a stored key', async () => {
    getResponses.push(() => jsonResponse(configWithStoredKeys()));
    await openModal();

    const [openai, anthropic, openrouter] = keyFields();
    expect(openai.placeholder).toBe('Leave blank to keep the stored key');
    expect(anthropic.placeholder).toBe('No key stored');
    expect(openrouter.placeholder).toBe('Leave blank to keep the stored key');
    expect(screen.getAllByText('Key stored')).toHaveLength(2);
    expect(screen.getByRole('button', { name: 'Remove the stored OpenAI key' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Remove the stored Anthropic key' })).toBeNull();
  });

  it('removes a stored key on save, and Keep key takes the removal back', async () => {
    getResponses.push(() => jsonResponse(configWithStoredKeys()));
    await openModal();

    fireEvent.click(screen.getByRole('button', { name: 'Remove the stored OpenAI key' }));
    expect(screen.getByText('Removed when you save')).toBeTruthy();
    expect(keyFields()[0].placeholder).toBe('No key stored');
    fireEvent.click(screen.getByRole('button', { name: 'Remove the stored OpenRouter key' }));
    fireEvent.click(screen.getByRole('button', { name: 'Keep the stored OpenRouter key' }));

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].providers.openai).toMatchObject({ has_key: false, api_key: '' });
    expect(savedBodies[0].providers.openrouter).toMatchObject({ has_key: true, api_key: '' });
  });

  it('sends a key without the blanks around it', async () => {
    await openModal();
    fireEvent.change(keyFields()[1], { target: { value: '  sk-test-anthropic \n' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].providers.anthropic.api_key).toBe('sk-test-anthropic');
  });

  it('refuses a key with a blank or control character inside', async () => {
    const onClose = await openModal();
    fireEvent.change(keyFields()[0], { target: { value: 'sk-test first' } });
    expect(keyFields()[0].getAttribute('aria-invalid')).toBe('true');
    expect(screen.getByText('An API key cannot contain spaces or control characters.')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toBeTruthy();
    expect(savedBodies).toEqual([]);
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.change(keyFields()[0], { target: { value: 'sk-test\u0007' } });
    expect(keyFields()[0].getAttribute('aria-invalid')).toBe('true');
  });

  it('says that a base URL on another host removes the stored key', async () => {
    getResponses.push(() => jsonResponse(configWithStoredKeys()));
    postResponses.push(() => jsonResponse({ status: 'ok', cleared_api_keys: ['openrouter'] }));
    const onClose = await openModal();
    const baseURL = screen.getAllByRole('textbox', { name: 'Base URL' })[1] as HTMLInputElement;
    expect(baseURL.value).toBe('https://openrouter.ai/api/v1');

    fireEvent.change(baseURL, { target: { value: 'https://openrouter.ai/api/v2' } });
    expect(screen.queryByText(/now points to another host/)).toBeNull();
    fireEvent.change(baseURL, { target: { value: 'https://gateway.example/v1' } });
    expect(screen.getByText(/now points to another host/)).toBeTruthy();

    // The server answers which keys it cleared; the dialog stays open to say so.
    getResponses.push(() => jsonResponse({
      ...configWithStoredKeys(),
      providers: {
        ...configWithStoredKeys().providers,
        openrouter: { ...configWithStoredKeys().providers.openrouter, base_url: 'https://gateway.example/v1', has_key: false },
      },
    }));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    const notice = await screen.findByText(/stored API key of OpenRouter was removed/);
    expect(notice).toBeTruthy();
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: 'Remove the stored OpenRouter key' })).toBeNull();
  });
});

function renderModal(onClose = vi.fn()) {
  render(
    <MantineProvider theme={theme} env="test">
      <AgentConfigModal opened onClose={onClose} />
    </MantineProvider>,
  );
  return onClose;
}

describe('AgentConfigModal load failures', () => {
  beforeEach(() => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
  });

  // Saving settings built from defaults would replace every stored setting
  // but the API keys.
  it('offers nothing to save when the configuration does not load', async () => {
    getResponses.push(() => jsonResponse({ error: 'no active case' }, 503));
    const onClose = renderModal();

    expect(await screen.findByText(/no active case/)).toBeTruthy();
    expect(screen.queryByRole('tab', { name: 'LLM Providers' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
    expect(savedBodies).toEqual([]);

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('loads the configuration again on Retry', async () => {
    getResponses.push(() => jsonResponse({ error: 'no active case' }, 503));
    renderModal();

    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }));
    await screen.findByRole('tab', { name: 'LLM Providers' });
    expect(screen.queryByText(/no active case/)).toBeNull();
    expect((screen.getAllByRole('textbox', { name: 'Model' })[0] as HTMLInputElement).value).toBe('gpt-test');

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].llm.timeout_seconds).toBe(300);
  });
});

describe('AgentConfigModal unreadable stored file', () => {
  const loadError = 'config/agent_config.yaml: invalid agent config: llm.timeout_seconds must be between 1 and 3600';

  // GET /api/agents/config answers with the fallback settings and the reason
  // the stored file was skipped. Saving replaces that file.
  it('warns and saves only after the analyst confirms replacing the file', async () => {
    getResponses.push(() => jsonResponse({ ...storedConfig(), load_error: loadError }));
    await openModal();

    const warning = screen.getByRole('alert');
    expect(warning.textContent).toContain(loadError);
    expect(warning.textContent).toContain('agent_config.yaml.bak');
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);

    fireEvent.click(screen.getByRole('checkbox', { name: 'Replace the unreadable configuration file' }));
    expect(save.disabled).toBe(false);
    fireEvent.click(save);
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    // The server decodes the body strictly: the reason is not a setting.
    expect(savedBodies[0]).not.toHaveProperty('load_error');
    expect(savedBodies[0].llm.timeout_seconds).toBe(300);
  });

  it('shows no warning for a file that loads', async () => {
    await openModal();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.queryByRole('checkbox', { name: 'Replace the unreadable configuration file' })).toBeNull();
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false);
  });
});

function withProvider(name: string, change: Record<string, unknown>) {
  const config = storedConfig();
  const providers: Record<string, Record<string, unknown>> = { ...config.providers };
  providers[name] = { ...(providers[name] ?? { api_key: '' }), ...change };
  return { ...config, default_provider: name, providers };
}

describe('AgentConfigModal local model servers', () => {
  // The dialog once showed http://localhost:11434 for every local Ollama, and
  // a save of any other setting then stored it.
  it.each([
    ['another port', { base_url: 'http://localhost:8000/v1', cloud: false }],
    ['another machine', { base_url: 'http://192.168.1.10:11434', cloud: false }],
    ['a proxy for the cloud', { base_url: 'https://ollama-proxy.example/api', cloud: true }],
  ])('keeps the stored Ollama address on %s', async (_name, change) => {
    getResponses.push(() => jsonResponse(withProvider('ollama', { enabled: true, model: 'local', ...change })));
    await openModal();
    expect(screen.getByDisplayValue(change.base_url)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].providers.ollama).toMatchObject({ ...change, model: 'local' });
  });

  it('saves an OpenAI-compatible server without a key', async () => {
    getResponses.push(() => jsonResponse(withProvider('openai_compatible', { enabled: true, model: '', base_url: '' })));
    await openModal();

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByText(/Enter the base URL and the model/)).toBeTruthy();
    expect(savedBodies).toEqual([]);

    fireEvent.change(screen.getByPlaceholderText('http://localhost:8000/v1'), { target: { value: ' http://localhost:8000/v1 ' } });
    fireEvent.change(screen.getByPlaceholderText('Qwen3.5-9B-MLX-4bit'), { target: { value: 'my-model' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savedBodies).toHaveLength(1));
    expect(savedBodies[0].providers.openai_compatible).toMatchObject({
      enabled: true, base_url: 'http://localhost:8000/v1', model: 'my-model', api_key: '',
    });
  });

  it('warns when evidence would cross a network unencrypted', async () => {
    await openModal();
    const address = screen.getByPlaceholderText('http://localhost:8000/v1');
    for (const [value, warned] of [
      ['http://localhost:8000/v1', false],
      ['http://127.0.0.1:8000', false],
      ['https://llm.example/v1', false],
      ['http://192.168.1.10:8000/v1', true],
      ['http://host.docker.internal:8000', true],
    ] as const) {
      fireEvent.change(address, { target: { value } });
      expect(Boolean(screen.queryByText(/travel unencrypted/)), value).toBe(warned);
    }
  });

  it('tests a connection with the unsaved settings and drops the result when they change', async () => {
    const requests: Array<{ url: string; body: { provider: string; settings: ProviderBody } }> = [];
    const answers = [
      { ok: false, error: 'HTTP 401 Unauthorized: Invalid API key', duration_ms: 12 },
      { ok: true, duration_ms: 3210 },
    ];
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
      if ((init.method ?? 'GET').toUpperCase() === 'POST') {
        requests.push({ url: String(input), body: JSON.parse(String(init.body)) });
        return jsonResponse(answers.shift());
      }
      return jsonResponse(storedConfig());
    }));
    await openModal();
    const address = screen.getByPlaceholderText('http://localhost:8000/v1');
    fireEvent.change(address, { target: { value: 'http://localhost:8000' } });

    const button = screen.getByRole('button', { name: 'Test the connection to OpenAI-compatible server' });
    fireEvent.click(button);
    expect(await screen.findByText('HTTP 401 Unauthorized: Invalid API key')).toBeTruthy();
    expect(requests[0].url).toBe('/api/agents/config/test');
    expect(requests[0].body).toMatchObject({ provider: 'openai_compatible', settings: { base_url: 'http://localhost:8000' } });

    fireEvent.change(address, { target: { value: 'http://localhost:8000/v1' } });
    expect(screen.queryByText('HTTP 401 Unauthorized: Invalid API key')).toBeNull();
    fireEvent.click(button);
    expect(await screen.findByText('The model answered in 3.2 s.')).toBeTruthy();
  });
});
