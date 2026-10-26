// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { bindCaseAPIToAppState } from '../api/client';
import type { AnnotationProvenance, EventDetail, MCPInfo, ServerAppState } from '../api/types';
import { theme } from '../theme';
import { EvidenceDisclosure } from './EvidenceDisclosure';

// The disclosure keeps what it loaded in module state for the page's lifetime,
// so every test uses event IDs of its own.

function detail(eventId: string, overrides: Partial<EventDetail> = {}): EventDetail {
  return {
    event_id: eventId,
    ts: '2024-01-10T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `title ${eventId}`,
    entity: `C:\\Temp\\${eventId}.exe`,
    score: 70,
    hostname: 'host1',
    object_id: `object-${eventId}`,
    raw_object: '{}',
    raw_reasons: '[]',
    raw_references: '[]',
    // What makes a detail heavy: the stored record, comments and assessments.
    raw_record: JSON.stringify({ padding: 'x'.repeat(4096) }),
    comments: [{
      id: 1,
      event_id: eventId,
      comment: 'Seen before',
      category: 'human',
      created_at: '2024-03-05T07:08:09Z',
    }],
    ai_assessments: [{
      event_id: eventId,
      verdict: 'malicious',
      confidence: 0.85,
      summary: 'Loader drops an implant',
    }],
    ...overrides,
  };
}

const ACTIVATION_HEADER = 'Thor-Lens-Case-Activation-ID';

interface EventRequest {
  eventId: string;
  activationID: string | null;
}

// The fake API: GET /api/event/{id} answers the detail at once or, while
// holdResponses is set, when the test answers it.
let details: Record<string, EventDetail>;
let failingEventIds: Set<string>;
let holdResponses: boolean;
let heldResponses: Array<{ eventId: string; respond: () => void }>;
let requests: EventRequest[];
let requestsInFlight: number;
let maxRequestsInFlight: number;

function answer(eventId: string): Response {
  if (failingEventIds.has(eventId)) {
    return new Response(JSON.stringify({ error: 'event not found' }), { status: 404 });
  }
  return new Response(JSON.stringify(details[eventId] ?? detail(eventId)), {
    headers: { 'Content-Type': 'application/json' },
  });
}

// Answers the held request for eventId, or the oldest held one.
function respond(eventId?: string) {
  const index = eventId === undefined
    ? 0
    : heldResponses.findIndex((held) => held.eventId === eventId);
  if (index < 0 || heldResponses.length === 0) throw new Error(`no held request for ${eventId ?? 'any event'}`);
  const [held] = heldResponses.splice(index, 1);
  held.respond();
}

const requestedIds = () => requests.map((request) => request.eventId);

// Lets the answered requests reach the component.
async function settle() {
  await act(async () => {
    for (let tick = 0; tick < 5; tick += 1) {
      await new Promise((resolve) => setTimeout(resolve, 0));
    }
  });
}

function renderDisclosure(
  provenance: AnnotationProvenance,
  onSelectEvent: (event: EventDetail) => void = () => {},
) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <EvidenceDisclosure
        provenance={provenance}
        currentEventId="current-event"
        onSelectEvent={onSelectEvent}
      />
    </MantineProvider>,
  );
}

function evidence(eventIds: string[]): AnnotationProvenance {
  return { run_id: 'run-1', scenario_id: 'triage', evidence_event_ids: eventIds };
}

const toggle = () => screen.getByRole('button', { name: /^Evidence · \d+ related events?$/ });
const openRow = (name: string) => screen.findByRole('button', { name: `Open Evidence event ${name}` });

function readyCase(name: string, activationID: string): ServerAppState {
  return { mode: 'ready', active_case: { name }, mcp: { case_activation_id: activationID } as MCPInfo };
}

function eventIds(prefix: string, count: number): string[] {
  return Array.from({ length: count }, (_, index) => `${prefix}-${String(index).padStart(3, '0')}`);
}

// The labels of the rows' open buttons. Faster than a role query per row.
const rowLabels = () => Array.from(document.querySelectorAll('button[aria-label^="Open "]'))
  .map((button) => button.getAttribute('aria-label'));

// Opens the disclosure and waits until every row shows its summary.
async function showAll(ids: string[]) {
  fireEvent.click(toggle());
  await waitFor(() => {
    expect(rowLabels()).toEqual(ids.map((id) => `Open Evidence event title ${id}`));
  });
}

beforeAll(() => {
  // jsdom has no layout: Mantine needs these to mount.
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
});

beforeEach(() => {
  details = {};
  failingEventIds = new Set();
  holdResponses = false;
  heldResponses = [];
  requests = [];
  requestsInFlight = 0;
  maxRequestsInFlight = 0;
  vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    const match = /^\/api\/event\/([^/]+)$/.exec(url.pathname);
    if (!match) throw new Error(`unexpected request ${url.pathname}`);
    const eventId = decodeURIComponent(match[1]);
    requests.push({ eventId, activationID: new Headers(init?.headers).get(ACTIVATION_HEADER) });
    requestsInFlight += 1;
    maxRequestsInFlight = Math.max(maxRequestsInFlight, requestsInFlight);
    return new Promise<Response>((resolve) => {
      const send = () => {
        requestsInFlight -= 1;
        resolve(answer(eventId));
      };
      if (holdResponses) heldResponses.push({ eventId, respond: send });
      else send();
    });
  }));
});

afterEach(async () => {
  // Vitest globals are off, so Testing Library cannot register its own cleanup.
  cleanup();
  // Answer what is still open so that no request outlives its test.
  holdResponses = false;
  while (heldResponses.length > 0) respond();
  await settle();
  bindCaseAPIToAppState({ mode: 'setup' });
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('EvidenceDisclosure previews', () => {
  it('shows the time, type, score, title, entity and host of each related event', async () => {
    details = {
      'pin-seed': detail('pin-seed', {
        title: 'loader',
        entity: 'C:\\Temp\\loader.exe',
        score: 82.4,
        hostname: 'host1',
      }),
      'pin-parent': detail('pin-parent', {
        object_type: 'registry',
        time_kind: 'UNTIMED',
        ts_precision: 'none',
        ts: '',
        title: '',
        entity: 'HKLM\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\\updater',
        score: 0,
        hostname: undefined,
      }),
      'pin-evidence': detail('pin-evidence', {
        object_type: 'process',
        ts: '2024-02-01T08:30:15.250Z',
        title: '',
        entity: '',
        score: 45,
        hostname: 'host2',
      }),
    };
    renderDisclosure({
      run_id: 'run-1',
      scenario_id: 'triage',
      seed_event_id: 'pin-seed',
      parent_event_id: 'pin-parent',
      evidence_event_ids: ['pin-seed', 'pin-evidence'],
    });

    expect(toggle().textContent).toBe('Evidence · 3 related events');
    fireEvent.click(toggle());

    const seed = await screen.findByRole('button', { name: 'Open Seed event loader' });
    const parent = screen.getByRole('button', { name: 'Open Parent event pin-parent' });
    const untitled = screen.getByRole('button', { name: 'Open Evidence event pin-evidence' });
    expect(seed.textContent).toBe('Seed2024-01-10 12:00:00fileScore 82loaderC:\\Temp\\loader.exeHost: host1');
    expect(parent.textContent).toBe(
      'ParentNo timeline timeregistry'
      + 'HKLM\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\\updater'
      + 'HKLM\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\\updater',
    );
    expect(untitled.textContent).toBe('Evidence2024-02-01 08:30:15processScore 45Untitled eventHost: host2');
    expect(new Set(requestedIds())).toEqual(new Set(['pin-seed', 'pin-parent', 'pin-evidence']));
  });

  it('opens a related event with its summary fields', async () => {
    details = { 'select-a': detail('select-a', { title: 'payload', score: 91 }) };
    const onSelectEvent = vi.fn();
    renderDisclosure(evidence(['select-a']), onSelectEvent);
    fireEvent.click(toggle());

    fireEvent.click(await openRow('payload'));

    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({
      event_id: 'select-a',
      object_id: 'object-select-a',
      ts: '2024-01-10T12:00:00Z',
      ts_precision: 'second',
      time_kind: 'MODIFIED',
      object_type: 'file',
      title: 'payload',
      entity: 'C:\\Temp\\select-a.exe',
      score: 91,
      hostname: 'host1',
    });
    // The preview is reused: the caller loads the full detail itself.
    expect(requestedIds()).toEqual(['select-a']);
  });

  it('retries a failed preview when the row is selected', async () => {
    failingEventIds.add('retry-a');
    const onSelectEvent = vi.fn();
    renderDisclosure(evidence(['retry-a']), onSelectEvent);
    fireEvent.click(toggle());

    const failed = await openRow('retry-a');
    expect(failed.textContent).toBe('EvidenceEvent details unavailable — select to retryretry-a');

    failingEventIds.delete('retry-a');
    fireEvent.click(failed);

    await openRow('title retry-a');
    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'retry-a' });
    expect(requestedIds()).toEqual(['retry-a', 'retry-a']);
  });

  it('shows a preview shown before without asking again', async () => {
    const ids = eventIds('again', 3);
    const first = renderDisclosure(evidence(ids));
    await showAll(ids);
    first.unmount();

    renderDisclosure(evidence(ids));
    await showAll(ids);

    expect(requestedIds()).toEqual(ids);
  });

  it('opens a related event at once while other previews are still loading', async () => {
    holdResponses = true;
    const ids = eventIds('click', 20);
    const onSelectEvent = vi.fn();
    renderDisclosure(evidence(ids), onSelectEvent);
    fireEvent.click(toggle());

    fireEvent.click(screen.getByRole('button', { name: 'Open Evidence event click-019' }));
    await waitFor(() => expect(requestedIds()).toContain('click-019'));
    respond('click-019');

    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    expect(onSelectEvent.mock.calls[0][0]).toMatchObject({ event_id: 'click-019', title: 'title click-019' });
    expect(requestedIds().filter((id) => id === 'click-019')).toHaveLength(1);
  });
});

// An evidence list has no upper bound and a full detail can carry a
// multi-megabyte record, comments and assessments; the rows show six fields.
describe('EvidenceDisclosure preview loading', { timeout: 15_000 }, () => {
  it('requests at most six previews at a time', async () => {
    holdResponses = true;
    const ids = eventIds('limit', 50);
    renderDisclosure(evidence(ids));
    fireEvent.click(toggle());
    await settle();

    expect(requests.length, 'requests in flight after opening 50 previews').toBe(6);

    while (requests.length < ids.length || heldResponses.length > 0) {
      await waitFor(() => expect(heldResponses.length).toBeGreaterThan(0));
      respond();
      await settle();
    }
    await waitFor(() => {
      expect(rowLabels()).toEqual(ids.map((id) => `Open Evidence event title ${id}`));
    });
    expect(maxRequestsInFlight).toBe(6);
    expect(requestedIds()).toEqual(ids);
  });

  it('stops the waiting previews when the disclosure closes', async () => {
    holdResponses = true;
    const ids = eventIds('close', 30);
    renderDisclosure(evidence(ids));
    fireEvent.click(toggle());
    await settle();
    expect(requestedIds(), 'requests after opening').toEqual(ids.slice(0, 6));

    fireEvent.click(toggle());
    while (heldResponses.length > 0) respond();
    await settle();
    expect(requestedIds(), 'requests after closing').toEqual(ids.slice(0, 6));

    // Opening it again asks only for the previews it does not have yet.
    holdResponses = false;
    await showAll(ids);
    expect(requestedIds()).toEqual(ids);
  });

  it('keeps the previews of the 200 events shown last', async () => {
    const showOnce = async (ids: string[]) => {
      const view = renderDisclosure(evidence(ids));
      await showAll(ids);
      view.unmount();
    };
    const a = eventIds('lru-a', 50);
    const b = eventIds('lru-b', 50);
    const c = eventIds('lru-c', 100);
    const d = eventIds('lru-d', 50);
    await showOnce(a);
    await showOnce(b);
    await showOnce(c);
    // Shown again, a is now the most recent.
    await showOnce(a);
    expect(requests).toHaveLength(200);

    // 250 events shown: the 200 shown last are kept...
    await showOnce(d);
    await showOnce(a);
    await showOnce(c);
    await showOnce(d);
    expect(requests).toHaveLength(250);

    // ...and b, shown least recently, is asked for again.
    await showOnce(b);
    expect(requestedIds().slice(250), 'requests for the 50 previews shown least recently').toEqual(b);
  });

  it('keeps only the preview fields of a related event', async () => {
    const onSelectEvent = vi.fn();
    renderDisclosure(evidence(['fields-a']), onSelectEvent);
    fireEvent.click(toggle());
    fireEvent.click(await openRow('title fields-a'));

    await waitFor(() => expect(onSelectEvent).toHaveBeenCalledTimes(1));
    const selected = onSelectEvent.mock.calls[0][0] as EventDetail;
    const heavyFields = ['raw_object', 'raw_reasons', 'raw_references', 'raw_record', 'comments', 'ai_assessments'];
    expect(heavyFields.filter((field) => field in selected)).toEqual([]);
  });

  it('asks for the previews again in another case', async () => {
    const ids = eventIds('switch', 3);
    bindCaseAPIToAppState(readyCase('case-a', 'act-a'));
    const view = renderDisclosure(evidence(ids));
    await showAll(ids);
    view.unmount();

    bindCaseAPIToAppState(readyCase('case-b', 'act-b'));
    renderDisclosure(evidence(ids));
    await showAll(ids);

    expect(requests).toEqual([
      ...ids.map((eventId) => ({ eventId, activationID: 'act-a' })),
      ...ids.map((eventId) => ({ eventId, activationID: 'act-b' })),
    ]);
  });

  it('does not keep a preview of the previous case that arrives after the switch', async () => {
    holdResponses = true;
    const ids = eventIds('late', 2);
    bindCaseAPIToAppState(readyCase('case-a', 'act-a'));
    const view = renderDisclosure(evidence(ids));
    fireEvent.click(toggle());
    await settle();
    view.unmount();

    bindCaseAPIToAppState(readyCase('case-b', 'act-b'));
    holdResponses = false;
    while (heldResponses.length > 0) respond();
    await settle();
    renderDisclosure(evidence(ids));
    await showAll(ids);

    expect(requests.map((request) => request.activationID)).toEqual(['act-a', 'act-a', 'act-b', 'act-b']);
  });
});
