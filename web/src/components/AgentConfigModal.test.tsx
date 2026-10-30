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

let savedBodies: Array<ReturnType<typeof storedConfig>>;
// The answers to the next GET requests; the stored configuration once they
// are used up.
let getResponses: Array<() => Response>;

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  savedBodies = [];
  getResponses = [];
  vi.stubGlobal('fetch', vi.fn(async (_input: RequestInfo | URL, init: RequestInit = {}) => {
    if ((init.method ?? 'GET').toUpperCase() === 'POST') {
      savedBodies.push(JSON.parse(String(init.body)));
      return new Response(JSON.stringify({ status: 'ok' }), { status: 200 });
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

describe('AgentConfigModal API keys', () => {
  it('does not claim that a key is stored', async () => {
    await openModal();
    // The server never returns a stored key, nor whether there is one.
    const keyFields = document.querySelectorAll<HTMLInputElement>('input[type="password"]');
    expect(keyFields.length).toBeGreaterThan(0);
    for (const field of keyFields) {
      expect(field.placeholder).toBe('Leave blank to keep any saved key');
    }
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
