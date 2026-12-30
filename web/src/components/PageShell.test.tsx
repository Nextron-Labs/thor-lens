// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { ViewMode } from '../App';
import type { CaseMeta, MCPInfo } from '../api/types';
import { theme } from '../theme';
import { PageShell } from './PageShell';

// The frame of every case view, as a screen reader moves through it: by
// landmark, by heading, and past the header with the skip link.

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

afterEach(() => {
  cleanup();
});

const META = { case_name: 'case1' } as CaseMeta;
const MCP_INFO = {
  enabled: true,
  available: true,
  active_case: 'case1',
  case_activation_id: 'act-1',
} as MCPInfo;

function renderShell(currentView: ViewMode) {
  render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <PageShell
        currentView={currentView}
        meta={META}
        mcpInfo={MCP_INFO}
        uiConfig={{ timeline_min_date: '2020-01-01', timeline_future_days: 1 }}
        exclusionFilters={[]}
        settingsOpen={false}
        undoNotice={null}
        onNavigate={vi.fn()}
        onRefreshServiceState={async () => {}}
        onCloseCase={async () => {}}
        onSwitchCase={async () => {}}
        onSettingsOpenChange={vi.fn()}
        onSaveSettings={vi.fn()}
        onRemoveExclusionFilter={vi.fn()}
        onClearAllTags={vi.fn()}
        onDismissUndo={vi.fn()}
      >
        <div>
          <p>The view</p>
          <button type="button">First control of the view</button>
        </div>
      </PageShell>
    </MantineProvider>,
  );
}

describe('PageShell landmarks and headings', () => {
  it.each([
    ['timeline', 'Timeline'],
    ['case', 'Case'],
    ['system', 'System'],
    ['rules', 'Rules'],
    ['agents', 'Agents'],
    ['operations', 'Operations'],
  ] as const)('gives the %s view a banner, the view navigation and one main named by its heading', (view, label) => {
    renderShell(view);

    const banner = screen.getByRole('banner');
    expect(within(banner).getByRole('button', { name: 'Current case case1. Show case actions' })).toBeTruthy();
    const navigation = within(banner).getByRole('navigation', { name: 'Case views' });
    expect(within(navigation).getAllByRole('button').map((button) => button.getAttribute('aria-label')))
      .toEqual(['Timeline', 'Case', 'System', 'Rules', 'Agents', 'Operations']);
    expect(within(navigation).getByRole('button', { name: label }).getAttribute('aria-current')).toBe('page');

    expect(screen.getAllByRole('main')).toHaveLength(1);
    const main = screen.getByRole('main', { name: `${label}: case1` });
    expect(within(main).getByText('The view')).toBeTruthy();
    expect(screen.getAllByRole('heading', { level: 1 })).toEqual([
      within(main).getByRole('heading', { level: 1, name: `${label}: case1` }),
    ]);
  });

  it('leads past the header with a skip link that moves the focus to main', () => {
    renderShell('timeline');

    const skipLink = screen.getByRole('link', { name: 'Skip to main content' });
    const focusable = document.querySelectorAll<HTMLElement>('a[href], button:not(:disabled), input, [tabindex]:not([tabindex="-1"])');
    expect(focusable[0]).toBe(skipLink);

    fireEvent.click(skipLink);
    expect(document.activeElement).toBe(screen.getByRole('main'));
    // The address stays the view's: the link moves the focus, not the URL.
    expect(window.location.hash).toBe('');
  });
});

describe('PageShell dialogs', () => {
  it('names the close button of the close-case dialog', async () => {
    renderShell('timeline');

    fireEvent.click(screen.getByRole('button', { name: 'Current case case1. Show case actions' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Close case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    expect(within(dialog).getByRole('button', { name: 'Close dialog' })).toBeTruthy();
  });
});
