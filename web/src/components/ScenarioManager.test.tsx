// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { theme } from '../theme';
import { ScenarioManager } from './ScenarioManager';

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

function scenario(name: string, path: string) {
  return {
    name,
    path,
    description: `${name} scenario`,
    version: '1.0',
    goal_count: 1,
    annotation_context: 'all',
  };
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.href);
    const body = url.pathname === '/api/agents/scenarios'
      ? { scenarios: [scenario('Triage', 'triage.yaml'), scenario('Hunt', 'hunt.yaml')], directory: 'scenarios', count: 2, errors: [] }
      : { path: url.searchParams.get('path'), content: 'name: scenario\n' };
    return new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('ScenarioManager', () => {
  it('marks the selected scenario as the current one', async () => {
    render(
      <MantineProvider theme={theme} env="test">
        <ScenarioManager />
      </MantineProvider>,
    );
    const triage = await screen.findByRole('button', { name: /^Triage/ });
    const hunt = screen.getByRole('button', { name: /^Hunt/ });
    await waitFor(() => expect(triage.getAttribute('aria-current')).toBe('true'));
    expect(hunt.getAttribute('aria-current')).toBeNull();

    fireEvent.click(hunt);
    await waitFor(() => expect(hunt.getAttribute('aria-current')).toBe('true'));
    expect(triage.getAttribute('aria-current')).toBeNull();
  });
});

// A fake server for the editor: scenario documents by path, the hash each
// is loaded with, and what a save answers.
interface EditorServer {
  documents: Map<string, { content: string; hash: string }>;
  saveAnswer: (path: string, body: { content: string; base_hash?: string }) => Response;
  saves: Array<{ path: string; body: { content: string; base_hash?: string } }>;
}

function jsonResponse(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), { status, statusText, headers: { 'Content-Type': 'application/json' } });
}

function serveEditor(scenarios: ReturnType<typeof scenario>[], server: EditorServer) {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = new URL(String(input), window.location.href);
    if (url.pathname === '/api/agents/scenarios') {
      return jsonResponse({ scenarios, directory: 'scenarios', count: scenarios.length, errors: [] });
    }
    const path = url.searchParams.get('path') ?? '';
    if ((init.method ?? 'GET').toUpperCase() === 'PUT') {
      const body = JSON.parse(String(init.body));
      server.saves.push({ path, body });
      return server.saveAnswer(path, body);
    }
    const document = server.documents.get(path);
    return jsonResponse({ path, content: document?.content, hash: document?.hash });
  }));
}

function renderManager() {
  render(
    <MantineProvider theme={theme} env="test">
      <ScenarioManager />
    </MantineProvider>,
  );
}

async function editScenario(content: string) {
  fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
  fireEvent.change(screen.getByRole('textbox', { name: 'Scenario YAML' }), { target: { value: content } });
}

describe('ScenarioManager editing', () => {
  let server: EditorServer;
  beforeEach(() => {
    server = {
      documents: new Map([
        ['triage.yaml', { content: 'name: triage\n', hash: 'hash-triage' }],
        ['hunt.yaml', { content: 'name: hunt\n', hash: 'hash-hunt' }],
        ['built-in/sweep.yaml', { content: 'name: sweep\n', hash: 'hash-sweep' }],
      ]),
      saveAnswer: () => jsonResponse({ status: 'ok', hash: 'hash-new' }),
      saves: [],
    };
  });

  it('asks before Cancel discards unsaved edits', async () => {
    serveEditor([scenario('Triage', 'triage.yaml')], server);
    renderManager();
    await editScenario('name: edited\n');

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    const dialog = screen.getByRole('dialog', { name: 'Discard unsaved changes?' });
    expect(within(dialog).getByText(/Triage/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep editing' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Scenario YAML' }).value).toBe('name: edited\n');

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Discard unsaved changes?' }))
      .getByRole('button', { name: 'Discard changes' }));
    await waitFor(() => expect(screen.queryByText('Unsaved')).toBeNull());
    expect(screen.getByRole('button', { name: 'Edit' })).toBeTruthy();
  });

  it('asks before opening another scenario discards unsaved edits', async () => {
    serveEditor([scenario('Triage', 'triage.yaml'), scenario('Hunt', 'hunt.yaml')], server);
    renderManager();
    await editScenario('name: edited\n');

    const hunt = screen.getByRole('button', { name: /^Hunt/ });
    fireEvent.click(hunt);
    const dialog = screen.getByRole('dialog', { name: 'Discard unsaved changes?' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Discard changes' }));

    await waitFor(() => expect(hunt.getAttribute('aria-current')).toBe('true'));
    expect(screen.queryByText('Unsaved')).toBeNull();
  });

  it('saves with the hash it loaded and keeps the edits when the file changed on disk', async () => {
    server.saveAnswer = () => jsonResponse(
      { error: 'the scenario file changed on disk after it was loaded; reload it and apply your changes again' },
      409,
      'Conflict',
    );
    serveEditor([scenario('Triage', 'triage.yaml')], server);
    renderManager();
    await editScenario('name: edited\n');

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));

    const alert = await screen.findByRole('alert', { name: 'The scenario changed on disk' });
    expect(server.saves).toEqual([{ path: 'triage.yaml', body: { content: 'name: edited\n', base_hash: 'hash-triage' } }]);
    expect(alert.textContent).toContain('Your edits were not saved and are still here');
    expect(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'Scenario YAML' }).value).toBe('name: edited\n');
    expect(screen.getByText('Unsaved')).toBeTruthy();
  });

  it('says that saving a built-in scenario keeps a backup, and names it', async () => {
    server.saveAnswer = () => jsonResponse({
      status: 'ok',
      hash: 'hash-new',
      backup: { path: '.backups/built-in/sweep.yaml.20261116T101500.000000000Z.bak', kept: 5 },
    });
    serveEditor([scenario('Sweep', 'built-in/sweep.yaml')], server);
    renderManager();
    await editScenario('name: edited\n');

    expect(screen.getByText(
      'This is a built-in scenario. Saving keeps the current file as a backup in .backups/ in the scenario directory; the newest 5 backups of each scenario are kept.',
    )).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));

    expect(await screen.findByText(
      'Scenario saved and validated. The previous version is kept as .backups/built-in/sweep.yaml.20261116T101500.000000000Z.bak.',
    )).toBeTruthy();
    expect(server.saves[0].body.base_hash).toBe('hash-sweep');
  });
});
