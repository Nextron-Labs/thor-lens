// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ViewMode } from '../App';
import { theme } from '../theme';
import { AgentManagementPage } from './AgentManagementPage';
import { ScenarioManager } from './ScenarioManager';
import { ViewRouter } from './ViewRouter';

// The Agents view mounts only while it is shown. What the analyst was doing
// there must survive a visit to another view: an unsaved scenario edit and
// the tab of the Agents page.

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
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

const triage = {
  id: 'triage',
  name: 'Triage',
  path: 'triage.yaml',
  description: 'Triage scenario',
  version: '1.0',
  goal_count: 1,
  annotation_context: 'all',
};

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.href);
    const json = (body: unknown) => new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
    switch (url.pathname) {
      case '/api/agents/scenarios':
        return json({ scenarios: [triage], directory: 'scenarios', count: 1, errors: [] });
      case '/api/agents/scenarios/content':
        return json({ path: 'triage.yaml', content: 'name: original\n', hash: 'hash-original' });
      case '/api/agents/runs':
        return json([]);
      default:
        return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    }
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderRouter(view: ViewMode, agents: React.ReactNode) {
  const views = (shown: ViewMode) => (
    <MantineProvider theme={theme} env="test">
      <ViewRouter
        view={shown}
        timeline={<div>Timeline view</div>}
        caseView={<div>Case view</div>}
        system={<div>System view</div>}
        rules={<div>Rules view</div>}
        agents={agents}
        operations={<div>Operations view</div>}
      />
    </MantineProvider>
  );
  const { rerender } = render(views(view));
  return (next: ViewMode) => rerender(views(next));
}

describe('ViewRouter and the Agents view', () => {
  it('keeps an unsaved scenario edit across a view switch', async () => {
    const show = renderRouter('agents', <ScenarioManager />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    fireEvent.change(screen.getByRole('textbox', { name: 'Scenario YAML' }), {
      target: { value: 'name: edited\n' },
    });

    show('operations');
    expect(screen.queryByRole('textbox', { name: 'Scenario YAML' })).toBeNull();
    show('agents');

    const editor = await screen.findByRole<HTMLTextAreaElement>('textbox', { name: 'Scenario YAML' });
    await waitFor(() => expect(editor.value).toBe('name: edited\n'));
    expect(editor.readOnly).toBe(false);
    expect(screen.getByText('Unsaved')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Save' })).toBeTruthy();
  });

  it('remembers the tab of the Agents page across a view switch', async () => {
    const show = renderRouter('agents', <AgentManagementPage />);
    const finished = await screen.findByRole('tab', { name: /Finished/ });
    fireEvent.click(finished);
    await waitFor(() => expect(finished.getAttribute('aria-selected')).toBe('true'));

    show('timeline');
    show('agents');

    await waitFor(() => expect(screen.getByRole('tab', { name: /Finished/ }).getAttribute('aria-selected')).toBe('true'));
    expect(screen.getByRole('tab', { name: /Active/ }).getAttribute('aria-selected')).toBe('false');
  });
});
