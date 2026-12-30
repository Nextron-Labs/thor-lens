// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { MutedReason, Rule, RuleDetail, RuleHost, RuleRef } from '../api/types';
import { theme } from '../theme';
import { MutedReasonsContext, findMutedReason, type MutedReasonsControl } from '../utils/mutedReasons';
import { RulesView } from './RulesView';

const bands = { alert: 0, warning: 0, notice: 0, info: 0, low: 0 };
const WINSXS: Rule = {
  kind: 'Sigma Rule', name: 'WinSxS Executable File Creation', objects: 1993, rows: 5753, hosts: 2,
  score: 40, score_min: 40, bands: { ...bands, notice: 1991, warning: 2 }, only_rule: 1991, scored: 1993, muted: [],
};
const PESIEVE: Rule = {
  kind: 'Internal Heuristic', name: 'PE-Sieve found an anomaly', objects: 23, rows: 23, hosts: 1,
  score: 60, score_min: 60, bands: { ...bands, warning: 23 }, only_rule: 18, scored: 23, muted: [],
};
const HOSTS: RuleHost[] = [
  { key: 'rune', host: 'rune', objects: 1500 },
  { key: 'colossus', host: 'Colossus', objects: 516 },
];

let hosts: RuleHost[];
let muted: MutedReason[];
let requests: string[];
let onRuleChange: ReturnType<typeof vi.fn<(rule: RuleRef | null) => void>>;
let onHostChange: ReturnType<typeof vi.fn<(host: string | null) => void>>;
let mute: ReturnType<typeof vi.fn<(rule: RuleRef, host?: string) => Promise<void>>>;
let unmute: ReturnType<typeof vi.fn<(reason: MutedReason) => Promise<void>>>;

function detail(rule: RuleRef, muteHost: string): RuleDetail {
  const onHost = muteHost === 'rune';
  return {
    ...rule,
    impact: {
      ...(muteHost ? { host: muteHost } : {}),
      objects: onHost ? 1480 : 1993,
      loses: onHost ? { ...bands, notice: 1480 } : { ...bands, notice: 1991, warning: 2 },
      keep_other: onHost ? 0 : 2,
      keep_unexplained: 0,
      lowered: 0,
      unscored: 0,
    },
    folders: [{ folder: 'C:\\Windows\\WinSxS', objects: 1993 }],
    with_path: 1993,
    without_path: [],
    types: [{ type: 'File', objects: 1993 }],
    hosts,
    also_matched: [{ kind: 'Sigma Rule', name: 'SNAKE Malware WerFault Persistence File Creation', objects: 2 }],
    about: {
      description: 'Detects the creation of an executable in the WinSxS folder by a process that is not a system process',
      author: 'Florian Roth',
      tags: [],
      references: ['https://example.org/winsxs'],
      false_positives: ['Updates'],
    },
  };
}

function control(): MutedReasonsControl {
  return {
    reasons: muted,
    paused: false,
    hosts: hosts.map((host) => host.host),
    find: (identity, host) => findMutedReason(muted, identity, host),
    mute,
    unmute,
    setPaused: vi.fn(async () => {}),
    openList: () => {},
  };
}

function view(rule: RuleRef | null = null, host: string | null = null) {
  return (
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <MutedReasonsContext.Provider value={control()}>
        <RulesView rule={rule} onRuleChange={onRuleChange} host={host} onHostChange={onHostChange} onSelectEvent={() => {}} />
      </MutedReasonsContext.Provider>
    </MantineProvider>
  );
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

beforeAll(() => {
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
});

beforeEach(() => {
  hosts = HOSTS;
  muted = [];
  requests = [];
  onRuleChange = vi.fn<(rule: RuleRef | null) => void>();
  onHostChange = vi.fn<(host: string | null) => void>();
  mute = vi.fn<(rule: RuleRef, host?: string) => Promise<void>>(async () => {});
  unmute = vi.fn<(reason: MutedReason) => Promise<void>>(async () => {});
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    requests.push(`${url.pathname}${url.search}`);
    const rule = { kind: url.searchParams.get('kind') ?? '', name: url.searchParams.get('name') ?? '' };
    if (url.pathname === '/api/rules') {
      return json({ rules: [WINSXS, PESIEVE].map((each) => ({ ...each, muted: muted.filter((entry) => entry.name === each.name) })), truncated: false, objects: 2016, scored: 2016, hosts, paused: false });
    }
    if (url.pathname === '/api/rules/detail') return json(detail(rule, url.searchParams.get('mute_host') ?? ''));
    if (url.pathname === '/api/rules/objects') {
      return json({
        objects: [{
          event_id: '00000000000000ab', object_id: 'File:C:\\Windows\\WinSxS\\a\\tool.exe', object_type: 'File',
          title: 'tool.exe', entity: 'C:\\Windows\\WinSxS\\a\\tool.exe', host: 'rune', score: 40, thor_score: 40, rows: 3,
          other_rules: [], last_seen: '2026-08-06T15:58:00Z',
        }],
        total: 1993, offset: 0, has_more: true,
      });
    }
    throw new Error(`unexpected request ${url.pathname}`);
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('RulesView', () => {
  it('lists the rules, the noisiest first, and shows that one with what muting it would do', async () => {
    render(view());
    const list = await screen.findByRole('navigation', { name: 'Rules' });
    await waitFor(() => expect(within(list).getAllByRole('button').map((button) => button.getAttribute('data-rule-key')))
      .toEqual([`Sigma Rule\u001f${WINSXS.name}`, `Internal Heuristic\u001f${PESIEVE.name}`]));
    expect(within(list).getAllByRole('button')[0].getAttribute('aria-current')).toBe('page');
    expect(await screen.findByText(/1,993 objects in the case would lose their score\./)).toBeTruthy();
    expect(screen.getByText(/2 Warnings would lose their score/)).toBeTruthy();
    expect(await screen.findByText('C:\\Windows\\WinSxS\\a\\tool.exe')).toBeTruthy();
    expect(screen.getByText('Load 200 more')).toBeTruthy();

    fireEvent.click(within(list).getAllByRole('button')[1]);
    expect(onRuleChange).toHaveBeenCalledWith({ kind: 'Internal Heuristic', name: PESIEVE.name });
  });

  it('mutes a rule on one host in a case of several, after saying what that would do there', async () => {
    render(view({ kind: WINSXS.kind, name: WINSXS.name }));
    await screen.findByText(/1,993 objects in the case would lose/);
    fireEvent.click(screen.getByText('One host'));
    expect(await screen.findByText(/1,480 objects on rune would lose their score\./)).toBeTruthy();
    expect(requests).toContain('/api/rules/detail?kind=Sigma+Rule&name=WinSxS+Executable+File+Creation&mute_host=rune');
    fireEvent.click(screen.getByRole('button', { name: 'Mute on rune' }));
    await waitFor(() => expect(mute).toHaveBeenCalledWith({ kind: WINSXS.kind, name: WINSXS.name }, 'rune'));
  });

  it('mutes in the whole case where the case has one host, and lets a muted rule count again', async () => {
    hosts = [HOSTS[0]];
    muted = [{ id: 4, kind: PESIEVE.kind, name: PESIEVE.name, created_at: '2026-12-30T10:00:00Z' }];
    render(view({ kind: PESIEVE.kind, name: PESIEVE.name }));
    expect(await screen.findByText('Muted in the whole case')).toBeTruthy();
    expect(screen.queryByText('One host')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Unmute' }));
    await waitFor(() => expect(unmute).toHaveBeenCalledWith(muted[0]));
  });

  it('names a mute on one host and leads from another rule and a host to them', async () => {
    muted = [{ id: 5, kind: WINSXS.kind, name: WINSXS.name, host: 'Colossus', created_at: '2026-12-30T10:00:00Z' }];
    render(view({ kind: WINSXS.kind, name: WINSXS.name }));
    expect(await screen.findByText('Muted on Colossus')).toBeTruthy();
    // Not muted in the whole case: it can still be.
    expect(screen.getByRole('button', { name: 'Mute in the whole case' })).toBeTruthy();

    fireEvent.click(screen.getByRole('tab', { name: /Also matched/ }));
    fireEvent.click(await screen.findByTitle('Show SNAKE Malware WerFault Persistence File Creation'));
    expect(onRuleChange).toHaveBeenCalledWith({ kind: 'Sigma Rule', name: 'SNAKE Malware WerFault Persistence File Creation' });

    fireEvent.click(screen.getByRole('tab', { name: 'Where' }));
    fireEvent.click(await screen.findByTitle('Show the objects on Colossus alone'));
    expect(onHostChange).toHaveBeenCalledWith('colossus');
  });

  it('keeps the rules a text and the muted switch keep', async () => {
    muted = [{ id: 4, kind: PESIEVE.kind, name: PESIEVE.name, created_at: '2026-12-30T10:00:00Z' }];
    render(view());
    const list = await screen.findByRole('navigation', { name: 'Rules' });
    await waitFor(() => expect(within(list).getAllByRole('button')).toHaveLength(2));
    fireEvent.click(screen.getByText('Muted only'));
    await waitFor(() => expect(within(list).getAllByRole('button').map((button) => button.textContent))
      .toEqual([expect.stringContaining(PESIEVE.name)]));
    fireEvent.click(screen.getByText('Muted only'));
    fireEvent.change(screen.getByRole('textbox', { name: 'Filter rules' }), { target: { value: 'nothing like it' } });
    expect(await screen.findByText('No rule matches.')).toBeTruthy();
  });
});
