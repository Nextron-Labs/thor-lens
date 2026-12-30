// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { MutedReason, ReasonRulesResponse } from '../api/types';
import { theme } from '../theme';
import { reasonKey, type MutedReasonsControl, type ReasonIdentity } from '../utils/mutedReasons';
import { MutedRulesDialog } from './MutedRulesDialog';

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

const winsxs: MutedReason = { id: 3, kind: 'Sigma Rule', name: 'WinSxS Executable File Creation', created_at: '2026-11-22T16:00:00Z' };

// A Windows case: one Sigma rule reaches most of what has a score.
const RULES: ReasonRulesResponse = {
  rules: [
    { kind: 'Sigma Rule', name: 'WinSxS Executable File Creation', events: 5753, objects: 1993, hosts: 1, max_score: 50, muted_id: 3 },
    { kind: 'Internal Heuristic', name: 'PE-Sieve found process with implanted section', events: 92, objects: 23, hosts: 1, max_score: 70 },
    { kind: 'YARA Rule', name: 'SUSP_Shell', events: 4, objects: 2, hosts: 1, max_score: 85 },
  ],
  total: 3,
  truncated: false,
  thor_scored_objects: 3639,
  scored_objects: 1646,
  muted_max_score: 50,
};

let rules: ReasonRulesResponse;
let requests: number;

function control(overrides: Partial<MutedReasonsControl> = {}): MutedReasonsControl {
  const reasons = overrides.reasons ?? [winsxs];
  return {
    reasons,
    paused: false,
    hosts: [],
    find: (identity: ReasonIdentity) => reasons.find((reason) => reasonKey(reason) === reasonKey(identity)),
    mute: vi.fn(async () => {}),
    unmute: vi.fn(async () => {}),
    setPaused: vi.fn(async () => {}),
    openList: () => {},
    ...overrides,
  };
}

function dialog(shown: MutedReasonsControl, revision = 0) {
  return (
    <MantineProvider theme={theme} env="test">
      <MutedRulesDialog opened onClose={() => {}} control={shown} revision={revision} />
    </MantineProvider>
  );
}

beforeEach(() => {
  rules = RULES;
  requests = 0;
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname === '/api/reason-rules') {
      requests += 1;
      return new Response(JSON.stringify(rules), { headers: { 'Content-Type': 'application/json' } });
    }
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

// The rows of the rules table, each as its cells.
function ruleRows(): string[] {
  return within(screen.getByRole('table', { name: 'Rules of this case' })).getAllByRole('row').slice(1)
    .map((row) => within(row).getAllByRole('cell').slice(0, 4).map((cell) => cell.textContent).join(' | '));
}

describe('MutedRulesDialog', () => {
  it('lists the muted rules with what they reach, and what the list takes away', async () => {
    render(dialog(control()));
    const muted = await screen.findByRole('group', { name: 'Muted rules of this case' });
    await within(muted).findByText('Sigma Rule · 1,993 objects · 5,753 rows');
    expect(within(muted).getByText('1 muted rule')).toBeTruthy();
    expect(within(muted).getByRole('status').textContent)
      .toBe('1,993 of 3,639 objects with a score of THOR have none now; the highest score left out is 50.');
  });

  it('names the host of a rule muted on one host, and unmutes that entry alone', async () => {
    const onHost: MutedReason = { ...winsxs, id: 9, host: 'rune' };
    const shown = control({ reasons: [winsxs, onHost] });
    render(dialog(shown));
    const muted = await screen.findByRole('group', { name: 'Muted rules of this case' });
    expect(await within(muted).findByText('Sigma Rule · only on rune')).toBeTruthy();
    fireEvent.click(within(muted).getByRole('button', { name: `Unmute ${winsxs.name} on rune` }));
    await waitFor(() => expect(shown.unmute).toHaveBeenCalledWith(onHost));
  });

  it('lists the rules of the case by what they reach and marks the muted ones', async () => {
    render(dialog(control()));
    await screen.findByRole('table', { name: 'Rules of this case' });
    expect(ruleRows()).toEqual([
      'WinSxS Executable File CreationSigma RuleMuted | 1,993 | 5,753 | 50',
      'PE-Sieve found process with implanted sectionInternal Heuristic | 23 | 92 | 70',
      'SUSP_ShellYARA Rule | 2 | 4 | 85',
    ]);
    // One host: no column of hosts.
    expect(screen.queryByRole('columnheader', { name: 'Hosts' })).toBeNull();

    fireEvent.change(screen.getByRole('textbox', { name: 'Filter rules' }), { target: { value: 'pe-sieve' } });
    expect(ruleRows()).toHaveLength(1);
    fireEvent.change(screen.getByRole('textbox', { name: 'Filter rules' }), { target: { value: 'nothing' } });
    expect(screen.getByText('No rule matches the filter.')).toBeTruthy();
  });

  it('mutes and unmutes a rule and pauses the list', async () => {
    const shown = control();
    render(dialog(shown));
    await screen.findByRole('table', { name: 'Rules of this case' });

    fireEvent.click(screen.getByRole('button', { name: 'Mute PE-Sieve found process with implanted section' }));
    await waitFor(() => expect(shown.mute).toHaveBeenCalledWith(expect.objectContaining({
      kind: 'Internal Heuristic', name: 'PE-Sieve found process with implanted section',
    })));

    // Both the list and the table unmute.
    const unmute = screen.getAllByRole('button', { name: 'Unmute WinSxS Executable File Creation' });
    expect(unmute).toHaveLength(2);
    fireEvent.click(unmute[0]);
    await waitFor(() => expect(shown.unmute).toHaveBeenCalledWith(winsxs));

    fireEvent.click(screen.getByRole('switch', { name: /Apply the muted rules/ }));
    await waitFor(() => expect(shown.setPaused).toHaveBeenCalledWith(true));
  });

  it('counts the rules again when the list changed, and shows hosts for a case of several', async () => {
    const { rerender } = render(dialog(control()));
    await screen.findByRole('table', { name: 'Rules of this case' });
    expect(requests).toBe(1);

    rules = { ...RULES, rules: RULES.rules.map((rule, index) => (index === 0 ? { ...rule, hosts: 40 } : rule)) };
    rerender(dialog(control(), 1));
    await screen.findByRole('columnheader', { name: 'Hosts' });
    expect(requests).toBe(2);
    expect(ruleRows()[0]).toBe('WinSxS Executable File CreationSigma RuleMuted | 1,993 | 5,753 | 40');
  });

  it('says that a paused list mutes nothing, that a change failed, and that nothing is muted', async () => {
    render(dialog(control({ paused: true })));
    const muted = await screen.findByRole('group', { name: 'Muted rules of this case' });
    expect((await within(muted).findByRole('status')).textContent).toBe('The list is paused: every rule counts.');
    expect((screen.getByRole('switch', { name: /Apply the muted rules/ }) as HTMLInputElement).checked).toBe(false);
    cleanup();

    const failing = control({ reasons: [], mute: vi.fn(async () => { throw new Error('the case is read-only'); }) });
    render(dialog(failing));
    await screen.findByRole('table', { name: 'Rules of this case' });
    expect(screen.getByText('No rule is muted')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Mute SUSP_Shell' }));
    expect(await screen.findByText('the case is read-only')).toBeTruthy();
  });
});
