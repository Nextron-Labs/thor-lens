// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AgentRun, ScenarioInfo } from '../api/types';
import { theme } from '../theme';
import { AgentTaskModal } from './AgentTaskModal';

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
  Element.prototype.scrollIntoView = () => {};
});

const neighborhood: ScenarioInfo = {
  id: 'top-score-neighborhood',
  path: 'built-in/top-score-neighborhood.yaml',
  name: 'Top score neighborhood triage',
  description: 'Start with high-scoring events, then expand context around them.',
  version: '1.0',
  steps: 0,
  goal_count: 3,
  annotation_context: 'all',
  limits: { max_total_actions: 4500, max_runtime: '1080m', max_llm_calls: 1080 },
  effective_limits: {
    max_runtime_seconds: 64800,
    max_llm_calls: 1080,
    max_actions: 4500,
    max_steps: 1440,
    max_depth: 4,
  },
};

const persistence: ScenarioInfo = {
  id: 'persistence-sweep',
  path: 'built-in/persistence-sweep.yaml',
  name: 'Persistence sweep triage',
  description: 'Identify persistence mechanisms and highlight abnormal ones.',
  version: '1.0',
  steps: 0,
  goal_count: 3,
  annotation_context: 'all',
  effective_limits: {
    max_runtime_seconds: 1800,
    max_llm_calls: 100,
    max_actions: 150,
    max_steps: 1000,
    max_depth: 4,
  },
};

function pastRun(runId: string, scenarioId: string, overrides: Partial<AgentRun> = {}): AgentRun {
  return {
    run_id: runId,
    scenario_id: scenarioId,
    scenario_name: scenarioId,
    scenario_path: `/scenarios/${scenarioId}.yaml`,
    status: 'partial',
    started_at: '2026-08-28T11:13:16Z',
    completed_at: '2026-08-28T14:05:28Z',
    dry_run: false,
    ...overrides,
  };
}

// Two runs of the neighborhood scenario on this case: 3.4 M and 3.1 M tokens,
// both stopped at the LLM call limit; none of the persistence sweep.
const history: AgentRun[] = [
  pastRun('run-1', 'top-score-neighborhood', {
    limits: { max_runtime_seconds: 64800, max_llm_calls: 1080, max_actions: 4500, max_steps: 1440, max_depth: 4 },
    stats: {
      events_analyzed: 176, tags_applied: 403, comments_added: 114, bookmarks_set: 24,
      llm_calls: 1080, total_tokens: 3_446_910,
    },
  }),
  pastRun('run-2', 'top-score-neighborhood', {
    limits: { max_runtime_seconds: 64800, max_llm_calls: 1080, max_actions: 4500, max_steps: 1440, max_depth: 4 },
    stats: {
      events_analyzed: 166, tags_applied: 403, comments_added: 110, bookmarks_set: 52,
      llm_calls: 1080, total_tokens: 3_073_057,
    },
  }),
];

let started: Array<{ url: string; body: Record<string, unknown> }>;

const noRedaction = { strip_hostnames: false, strip_usernames: false, strip_paths: false, strip_ips: false };

// An agent configuration whose default provider is enabled with settings.
function agentConfig(provider: string, settings: Record<string, unknown>, redaction = noRedaction) {
  const off = { enabled: false, model: '' };
  return {
    default_provider: provider,
    providers: { openai: off, anthropic: off, openrouter: off, ollama: off, gemini: off, [provider]: { enabled: true, ...settings } },
    llm: { timeout_seconds: 120, retry_attempts: 2, structured_output_retries: 1, max_output_tokens: 4096 },
    default_limits: { max_events_per_expansion: 10, max_context_tokens: 8000 },
    safety: { redaction },
  };
}

// GET /api/agents/config: a body, or a Response for an error.
let configAnswer: unknown;

beforeEach(() => {
  started = [];
  configAnswer = agentConfig('ollama', { model: 'gemma4:31b', base_url: 'http://localhost:11434', has_key: false });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = new URL(String(input), window.location.origin);
    const json = (body: unknown) => new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
    if (url.pathname === '/api/agents/scenarios') {
      return json({ scenarios: [neighborhood, persistence], directory: 'scenarios', count: 2, errors: [], max_active_runs: 3 });
    }
    if (url.pathname === '/api/agents/config') {
      return configAnswer instanceof Response ? configAnswer : json(configAnswer);
    }
    if (url.pathname === '/api/agents/runs' || url.pathname === '/api/agents/runs/batch') {
      started.push({ url: url.pathname, body: JSON.parse(String(init.body)) });
      return json(url.pathname.endsWith('batch') ? { run_ids: ['run-new-1', 'run-new-2'] } : { run_id: 'run-new' });
    }
    return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderModal(runs: AgentRun[] = history) {
  const onClose = vi.fn();
  const onStart = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <AgentTaskModal opened runs={runs} onClose={onClose} onStart={onStart} />
    </MantineProvider>,
  );
  return { onClose, onStart };
}

async function dialog() {
  const modal = await screen.findByRole('dialog', { name: 'Start Agent' });
  await within(modal).findByText(neighborhood.description);
  return modal;
}

describe('AgentTaskModal before a start', () => {
  it('does not offer a scenario that starts from an event', async () => {
    const investigation: ScenarioInfo = {
      ...persistence,
      id: 'event-investigation',
      path: 'built-in/event-investigation.yaml',
      name: 'Event investigation',
      starts_from_event: true,
    };
    vi.mocked(fetch).mockImplementationOnce(async () => new Response(JSON.stringify({
      scenarios: [investigation, neighborhood], directory: 'scenarios', count: 2,
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    renderModal();
    const modal = await dialog();

    // The first scenario offered is the first that starts on its own.
    expect((within(modal).getByRole('textbox', { name: 'Scenario' }) as HTMLInputElement).value).toBe(neighborhood.name);
    fireEvent.click(within(modal).getByRole('textbox', { name: 'Scenario' }));
    expect(screen.queryByRole('option', { name: 'Event investigation' })).toBeNull();
  });

  it('shows the scenario description, its limits and an estimate from past runs', async () => {
    renderModal();
    const modal = await dialog();
    const brief = within(modal).getByRole('group', { name: `About ${neighborhood.name}` });

    expect(within(brief).getByText(neighborhood.description)).toBeTruthy();
    expect(within(brief).getByText('Limits: 18 h · 1,080 LLM calls · 4,500 actions · 1,440 steps · depth 4'))
      .toBeTruthy();
    // The median of 3.4 M and 3.1 M tokens, labelled as an estimate with its basis.
    expect(within(brief).getByText(
      'Estimate: about 3.3 M tokens (3.1 M–3.4 M) and 1,080 LLM calls per run, from 2 past runs of this scenario on this case. 2 of them stopped at the LLM call limit.',
    )).toBeTruthy();
  });

  it('says when the case has no past runs of the scenario', async () => {
    renderModal([]);
    const modal = await dialog();
    expect(within(modal).getByText(
      'No past runs of this scenario on this case, so there is no token estimate. A run stops after 1,080 LLM calls or 18 h.',
    )).toBeTruthy();
  });

  it('shows the scenario default for max actions and sends an override only when one is typed', async () => {
    renderModal();
    const modal = await dialog();
    expect(within(modal).queryByText(/0 = use scenario default/)).toBeNull();
    const maxActions = within(modal).getByRole('textbox', { name: 'Max actions' });
    expect(maxActions.getAttribute('placeholder')).toBe('Scenario default: 4,500');

    // Empty: the scenario's own limit.
    fireEvent.click(within(modal).getByRole('button', { name: 'Start Agent' }));
    await waitFor(() => expect(started).toHaveLength(1));
    expect(started[0].body).toEqual({ scenario_path: neighborhood.path, dry_run: false });
  });

  it('sends a typed max actions override', async () => {
    renderModal();
    const modal = await dialog();
    fireEvent.change(within(modal).getByRole('textbox', { name: 'Max actions' }), { target: { value: '200' } });
    fireEvent.click(within(modal).getByRole('button', { name: 'Start Agent' }));
    await waitFor(() => expect(started).toHaveLength(1));
    expect(started[0].body).toEqual({ scenario_path: neighborhood.path, dry_run: false, max_actions: 200 });
  });

  it('counts the agents of a multiple start and briefs each scenario', async () => {
    renderModal();
    const modal = await dialog();
    fireEvent.click(within(modal).getByRole('radio', { name: /Multiple Agents/ }));
    // The server's cap of active runs, which also caps a batch.
    expect(within(modal).getByText('Up to 3 agents run in parallel, one scenario each')).toBeTruthy();

    const picker = within(modal).getByRole('textbox', { name: 'Scenarios' });
    fireEvent.click(picker);
    fireEvent.click(await screen.findByRole('option', { name: neighborhood.name }));
    fireEvent.click(picker);
    fireEvent.click(await screen.findByRole('option', { name: persistence.name }));

    expect(within(modal).getByText('2 agents run in parallel, one scenario each')).toBeTruthy();
    expect(within(modal).getByRole('group', { name: `About ${neighborhood.name}` })).toBeTruthy();
    const sweep = within(modal).getByRole('group', { name: `About ${persistence.name}` });
    expect(within(sweep).getByText('Limits: 30 min · 100 LLM calls · 150 actions · 1,000 steps · depth 4'))
      .toBeTruthy();
    expect(within(sweep).getByText(/^No past runs of this scenario on this case/)).toBeTruthy();
    expect(within(modal).getByRole('textbox', { name: 'Max actions' }).getAttribute('placeholder'))
      .toBe('Scenario defaults: 4,500 / 150');
  });
});

// The dialog says where the case's evidence goes before the analyst starts:
// the provider and model, the endpoint's host, whether that host is local
// (loopback or private network) or cloud, and what is redacted.
describe('AgentTaskModal destination', () => {
  async function destination() {
    const modal = await dialog();
    const group = await within(modal).findByRole('group', { name: 'Where evidence goes' });
    return { modal, group };
  }

  function texts(group: HTMLElement): string[] {
    return Array.from(group.querySelectorAll('p, span'))
      .filter((node) => node.children.length === 0)
      .map((node) => node.textContent ?? '');
  }

  it('names a local provider, its endpoint and that nothing is redacted', async () => {
    renderModal();
    const { modal, group } = await destination();

    expect(texts(group)).toEqual(expect.arrayContaining([
      'Provider: Ollama · gemma4:31b',
      'Endpoint: localhost:11434',
      'Local endpoint',
      'Evidence from this case goes to localhost:11434, on this machine or its private network.',
      'Redacted: nothing. Sent as they are: hostnames, user names, file paths, IP addresses.',
    ]));
    expect(within(modal).getByRole('button', { name: 'Start Agent' }).hasAttribute('disabled')).toBe(false);
  });

  it('says that evidence leaves the machine for a cloud provider', async () => {
    configAnswer = agentConfig('openai', { model: 'gpt-5.6-terra', has_key: true },
      { ...noRedaction, strip_hostnames: true, strip_usernames: true });
    renderModal();
    const { group } = await destination();

    expect(texts(group)).toEqual(expect.arrayContaining([
      'Provider: OpenAI · gpt-5.6-terra',
      'Endpoint: api.openai.com',
      'Cloud endpoint',
      'Evidence from this case leaves this machine for api.openai.com.',
      'Redacted: hostnames, user names. Sent as they are: file paths, IP addresses.',
    ]));
  });

  it('counts loopback and private network addresses as local and any other host as cloud', async () => {
    for (const [baseUrl, want] of [
      ['https://192.168.1.20:11434', 'Local endpoint'],
      ['https://10.0.0.5', 'Local endpoint'],
      ['http://[::1]:11434', 'Local endpoint'],
      ['https://172.32.0.1', 'Cloud endpoint'],
      ['https://ollama.example.org', 'Cloud endpoint'],
    ]) {
      configAnswer = agentConfig('ollama', { model: 'gemma4:31b', base_url: baseUrl });
      renderModal();
      const { group } = await destination();
      expect(texts(group), baseUrl).toContain(want);
      cleanup();
    }
  });

  it('cannot start without a provider and says why', async () => {
    configAnswer = { ...agentConfig('ollama', {}), default_provider: '' };
    (configAnswer as { providers: Record<string, { enabled: boolean }> }).providers.ollama.enabled = false;
    renderModal();
    const modal = await dialog();

    const reason = await within(modal).findByRole('alert', { name: 'Start is unavailable' });
    expect(reason.textContent).toContain('No model provider is set up. Choose one in Configure LLM.');
    expect(within(modal).getByRole('button', { name: 'Start Agent' }).hasAttribute('disabled')).toBe(true);
    expect(within(modal).queryByRole('group', { name: 'Where evidence goes' })).toBeNull();
  });

  it('cannot start a provider that has no API key', async () => {
    configAnswer = agentConfig('anthropic', { model: 'claude-sonnet-4-6', has_key: false });
    renderModal();
    const modal = await dialog();

    const reason = await within(modal).findByRole('alert', { name: 'Start is unavailable' });
    expect(reason.textContent).toContain('Anthropic has no API key. Add one in Configure LLM.');
    expect(within(modal).getByRole('button', { name: 'Start Agent' }).hasAttribute('disabled')).toBe(true);
  });

  it('cannot start when the configuration does not load', async () => {
    configAnswer = new Response(JSON.stringify({ error: 'disk I/O error' }), {
      status: 500,
      statusText: 'Internal Server Error',
      headers: { 'Content-Type': 'application/json' },
    });
    renderModal();
    const modal = await dialog();

    const reason = await within(modal).findByRole('alert', { name: 'Start is unavailable' });
    expect(reason.textContent).toContain('The agent configuration could not be loaded: API error: 500 Internal Server Error: disk I/O error');
    expect(within(modal).getByRole('button', { name: 'Start Agent' }).hasAttribute('disabled')).toBe(true);
  });

  it('cannot start when the stored configuration file does not load', async () => {
    configAnswer = { ...agentConfig('ollama', { model: 'gemma4:31b' }), load_error: 'config/agent_config.yaml: yaml: line 3: bad indentation' };
    renderModal();
    const modal = await dialog();

    const reason = await within(modal).findByRole('alert', { name: 'Start is unavailable' });
    expect(reason.textContent).toContain(
      'The stored agent configuration does not load: config/agent_config.yaml: yaml: line 3: bad indentation. Fix it in Configure LLM.',
    );
    expect(within(modal).getByRole('button', { name: 'Start Agent' }).hasAttribute('disabled')).toBe(true);
  });
});
