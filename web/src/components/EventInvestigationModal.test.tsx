// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, EventInvestigation } from '../api/types';
import { theme } from '../theme';
import { EventInvestigationModal } from './EventInvestigationModal';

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

const event = {
  event_id: '27044343a2bc5926',
  object_type: 'process',
  score: 80,
  entity: 'C:\\xampp\\htdocs\\plugins\\test.exe',
  title: 'test.exe',
} as EventDetail;

// A process with a folder and a rule, owned by a system account.
const preview: EventInvestigation = {
  event_id: event.event_id,
  scenario_path: 'built-in/event-investigation.yaml',
  available: true,
  quota: 10,
  dimensions: [
    { id: 'folder', label: 'Same folder', value: 'C:\\xampp\\htdocs\\plugins\\', available: true },
    { id: 'user', label: 'Same account', available: false },
    { id: 'rule', label: 'Same rule', value: 'SUSP_Shellcode_Test', available: true },
  ],
};

const scenario = {
  id: 'event-investigation',
  path: 'built-in/event-investigation.yaml',
  name: 'Event investigation',
  description: 'Investigate one event.',
  version: '1',
  steps: 0,
  goal_count: 3,
  annotation_context: 'all',
  starts_from_event: true,
  effective_limits: { max_runtime_seconds: 1200, max_llm_calls: 80, max_actions: 200, max_steps: 120, max_depth: 2 },
};

function agentConfig(enabled: boolean) {
  const off = { enabled: false, model: '' };
  return {
    default_provider: 'ollama',
    providers: {
      openai: off, anthropic: off, openrouter: off, gemini: off,
      ollama: { enabled, model: 'gemma4:31b', base_url: 'http://localhost:11434', has_key: false },
    },
    llm: { timeout_seconds: 120, retry_attempts: 2, structured_output_retries: 1, max_output_tokens: 4096 },
    default_limits: { max_events_per_expansion: 10, max_context_tokens: 8000 },
    safety: { redaction: { strip_hostnames: false, strip_usernames: false, strip_paths: false, strip_ips: false } },
  };
}

let previewAnswer: EventInvestigation;
let configAnswer: unknown;
let startAnswer: Response | null;
let started: Array<Record<string, unknown>>;

beforeEach(() => {
  previewAnswer = preview;
  configAnswer = agentConfig(true);
  startAnswer = null;
  started = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = new URL(String(input), window.location.origin);
    const json = (body: unknown) => new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
    if (url.pathname === `/api/event/${event.event_id}/investigation`) return json(previewAnswer);
    if (url.pathname === '/api/agents/config') return json(configAnswer);
    if (url.pathname === '/api/agents/scenarios') {
      return json({ scenarios: [scenario], directory: 'scenarios', count: 1 });
    }
    if (url.pathname === '/api/agents/runs') {
      started.push(JSON.parse(String(init.body)));
      return startAnswer ?? json({ run_id: 'run-new' });
    }
    return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderModal() {
  const onClose = vi.fn();
  const onStarted = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <EventInvestigationModal event={event} onClose={onClose} onStarted={onStarted} />
    </MantineProvider>,
  );
  return { onClose, onStarted };
}

async function dialog() {
  const modal = await screen.findByRole('dialog', { name: 'Investigate this event' });
  await within(modal).findByRole('checkbox', { name: /Same folder/ });
  return modal;
}

describe('EventInvestigationModal', () => {
  it('says what each dimension searches for and what the event has nothing for', async () => {
    renderModal();
    const modal = await dialog();

    expect(within(modal).getByText('C:\\xampp\\htdocs\\plugins\\test.exe')).toBeTruthy();
    // The time around the event is no choice.
    expect(within(modal).getByText('Time: what happened around the event?')).toBeTruthy();
    expect(within(modal).queryByRole('checkbox', { name: /Time/ })).toBeNull();

    const folder = within(modal).getByRole('checkbox', { name: /Same folder/ }) as HTMLInputElement;
    expect(folder.checked).toBe(true);
    expect(within(modal).getByText('C:\\xampp\\htdocs\\plugins\\')).toBeTruthy();
    expect(within(modal).getByText('SUSP_Shellcode_Test')).toBeTruthy();

    const account = within(modal).getByRole('checkbox', { name: /Same account/ }) as HTMLInputElement;
    expect(account.disabled).toBe(true);
    expect(account.checked).toBe(false);
    expect(within(modal).getByText('The event names no account, or only a system account.')).toBeTruthy();

    // The scenario's budget and where the evidence goes.
    expect(within(modal).getByText(/Limits: 20 min · 80 LLM calls · 200 actions · 120 steps · depth 2\./)).toBeTruthy();
    expect(within(modal).getByText('Endpoint: localhost:11434')).toBeTruthy();
  });

  it('says that the account is searched in account activity, not in files', async () => {
    previewAnswer = {
      ...preview,
      dimensions: preview.dimensions.map((dimension) => (dimension.id === 'user'
        ? { ...dimension, value: 'wpadmin', available: true }
        : dimension)),
    };
    renderModal();
    const modal = await dialog();

    const account = within(modal).getByRole('checkbox', { name: /Same account/ });
    expect(account.closest('.mantine-Checkbox-root')?.textContent).toContain(
      'Up to 10 events of account activity (processes, log entries, sessions, tasks; not files) that name wpadmin',
    );
    const folder = within(modal).getByRole('checkbox', { name: /Same folder/ });
    expect(folder.closest('.mantine-Checkbox-root')?.textContent).toContain('Up to 10 events that name C:\\xampp');
  });

  it('starts with the chosen dimensions and reports the run', async () => {
    const { onStarted } = renderModal();
    const modal = await dialog();

    fireEvent.click(within(modal).getByRole('checkbox', { name: /Same rule/ }));
    fireEvent.click(within(modal).getByRole('switch', { name: /Dry run/ }));
    fireEvent.click(within(modal).getByRole('button', { name: 'Start Dry Run' }));

    await waitFor(() => expect(onStarted).toHaveBeenCalledWith('run-new'));
    expect(started).toEqual([{
      scenario_path: 'built-in/event-investigation.yaml',
      seed_event_id: event.event_id,
      dimensions: ['folder'],
      dry_run: true,
    }]);
  });

  it('sends an empty list for the event alone', async () => {
    renderModal();
    const modal = await dialog();

    fireEvent.click(within(modal).getByRole('checkbox', { name: /Same folder/ }));
    fireEvent.click(within(modal).getByRole('checkbox', { name: /Same rule/ }));
    fireEvent.click(within(modal).getByRole('button', { name: 'Start Investigation' }));

    await waitFor(() => expect(started).toHaveLength(1));
    expect(started[0].dimensions).toEqual([]);
  });

  it('says why it cannot start and keeps the dialog open when the start fails', async () => {
    previewAnswer = { ...preview, available: false, reason: 'scenario built-in/event-investigation.yaml is not in the scenario directory' };
    const { onStarted } = renderModal();
    let modal = await dialog();
    expect(within(modal).getByText(/is not in the scenario directory/)).toBeTruthy();
    expect((within(modal).getByRole('button', { name: 'Start Investigation' }) as HTMLButtonElement).disabled).toBe(true);
    cleanup();

    // No provider is enabled.
    previewAnswer = preview;
    configAnswer = agentConfig(false);
    renderModal();
    modal = await dialog();
    await within(modal).findByText('Start is unavailable');
    expect((within(modal).getByRole('button', { name: 'Start Investigation' }) as HTMLButtonElement).disabled).toBe(true);
    cleanup();

    // The server refuses the start.
    configAnswer = agentConfig(true);
    startAnswer = new Response(JSON.stringify({ error: 'The case has 4 active runs' }), {
      status: 429,
      headers: { 'Content-Type': 'application/json' },
    });
    renderModal();
    modal = await dialog();
    fireEvent.click(within(modal).getByRole('button', { name: 'Start Investigation' }));
    expect(await within(modal).findByText(/4 active runs/)).toBeTruthy();
    expect(onStarted).not.toHaveBeenCalled();
  });
});
