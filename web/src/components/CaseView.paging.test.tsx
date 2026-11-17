// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseEvent, CaseLane } from '../api/types';
import { theme } from '../theme';
import { CaseView } from './CaseView';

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
  // The sort toggle scrolls the list back to its start.
  Element.prototype.scrollTo = () => {};
});

// The tests drive the real API client against a fake `fetch`, so they pin
// the requests the case view sends and the cards it shows for the answers.

type Params = Record<string, string>;

interface SentRequest {
  method: string;
  path: string;
  params: Params;
  // The JSON body; take() leaves it out.
  body?: unknown;
}

interface PendingRequest extends SentRequest {
  signal: AbortSignal | null;
  answered: boolean;
  respond(body: unknown, status?: number): void;
}

// A route's answer with a status other than 200.
class Reply {
  constructor(readonly status: number, readonly body: unknown) {}
}

type Route = (request: SentRequest) => unknown;

function createServer() {
  const requests: PendingRequest[] = [];
  const routes = new Map<string, Route>();
  const held = new Set<string>();
  let taken = 0;

  // `PUT /api/event/*` matches every path below /api/event/.
  const matches = (pattern: string, key: string) => (
    pattern.endsWith('*') ? key.startsWith(pattern.slice(0, -1)) : pattern === key
  );
  const keyOf = (request: SentRequest) => `${request.method} ${request.path}`;

  const server = {
    // Real fetch rejects an aborted request. Turn this off to deliver an
    // answer that was already on its way when the view aborted the request.
    rejectAborted: true,
    route(pattern: string, handler: Route) {
      routes.set(pattern, handler);
    },
    // Keep matching requests unanswered until the test answers them.
    hold(pattern: string) {
      held.add(pattern);
    },
    release(pattern: string) {
      held.delete(pattern);
    },
    // The requests sent since the previous call.
    take(): SentRequest[] {
      const next = requests.slice(taken);
      taken = requests.length;
      return next.map(({ method, path, params }) => ({ method, path, params }));
    },
    pending(pattern: string): PendingRequest[] {
      return requests.filter((request) => !request.answered && matches(pattern, keyOf(request)));
    },
    // Answers a held request from its route.
    answer(request: PendingRequest) {
      const route = [...routes].find(([pattern]) => matches(pattern, keyOf(request)))?.[1];
      const body = route ? route(request) : {};
      if (body instanceof Reply) {
        request.respond(body.body, body.status);
      } else {
        request.respond(body);
      }
    },
    fetch: vi.fn((input: RequestInfo | URL, init: RequestInit = {}) => new Promise<Response>((resolve, reject) => {
      const url = new URL(String(input), window.location.origin);
      const request: PendingRequest = {
        method: (init.method ?? 'GET').toUpperCase(),
        path: url.pathname,
        params: Object.fromEntries(url.searchParams),
        body: init.body ? JSON.parse(String(init.body)) : undefined,
        signal: init.signal ?? null,
        answered: false,
        respond(body, status = 200) {
          if (request.answered) return;
          request.answered = true;
          resolve(new Response(JSON.stringify(body), {
            status,
            statusText: status === 200 ? 'OK' : 'Internal Server Error',
            headers: { 'Content-Type': 'application/json' },
          }));
        },
      };
      request.signal?.addEventListener('abort', () => {
        if (!server.rejectAborted || request.answered) return;
        request.answered = true;
        reject(new DOMException('The operation was aborted.', 'AbortError'));
      });
      requests.push(request);
      if (![...held].some((pattern) => matches(pattern, keyOf(request)))) {
        queueMicrotask(() => server.answer(request));
      }
    })),
  };
  return server;
}

let server: ReturnType<typeof createServer>;

function card(index: number): CaseEvent {
  const eventId = index.toString(16).padStart(16, '0');
  return {
    event_id: eventId,
    object_id: `object-${eventId}`,
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: `Card ${index}`,
    entity: `C:\\Temp\\${index}.exe`,
    score: 60,
    tags: ['triage'],
  };
}

const cards = (from: number, count: number) => Array.from({ length: count }, (_, index) => card(from + index));

// The cards of each lane on the fake server.
let lanes: Partial<Record<CaseLane, CaseEvent[]>>;

// Answers a case events request like the server: limit cards from offset of
// the requested lane.
function caseEventsRoute(request: SentRequest) {
  const laneCards = lanes[request.params.lane as CaseLane] ?? [];
  const offset = Number(request.params.offset ?? 0);
  const limit = Number(request.params.limit ?? 50);
  return {
    events: laneCards.slice(offset, offset + limit),
    total: laneCards.length,
    has_more: offset + limit < laneCards.length,
    offset,
    lane_totals: {
      actionable: lanes.actionable?.length ?? 0,
      needs_review: lanes.needs_review?.length ?? 0,
      ai_cleared: lanes.ai_cleared?.length ?? 0,
      dismissed: lanes.dismissed?.length ?? 0,
    },
  };
}

// Answers POST /api/case-dispositions by taking the named points out of
// Actionable.
function dismissNamedPoints(request: SentRequest) {
  const { decisions } = request.body as { decisions: Array<{ event_ids: string[] }> };
  const eventIds = decisions.flatMap((decision) => decision.event_ids);
  lanes.actionable = lanes.actionable!.filter((event) => !eventIds.includes(event.event_id));
  return {
    results: eventIds.map((eventId) => ({
      event_id: eventId,
      points: [{ event_id: eventId, previous: null, changed: true }],
    })),
    changed: eventIds.length,
  };
}

const DEFAULT_QUERY: Params = {
  types: 'assessment,comment,tag,bookmark',
  categories: 'human,agent',
  lane: 'actionable',
  sort_direction: 'desc',
  limit: '50',
};

const caseEvents = (params: Params = {}): SentRequest => ({
  method: 'GET',
  path: '/api/case-events',
  params: { ...DEFAULT_QUERY, ...params },
});

beforeEach(() => {
  server = createServer();
  lanes = {};
  server.route('GET /api/case-events', caseEventsRoute);
  vi.stubGlobal('fetch', server.fetch);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderCaseView() {
  const view = (refreshVersion: number) => (
    <MantineProvider theme={theme} env="test">
      <CaseView selectedEventId={null} refreshVersion={refreshVersion} onSelectEvent={() => {}} />
    </MantineProvider>
  );
  const { rerender, unmount } = render(view(0));
  return {
    refresh: (refreshVersion: number) => rerender(view(refreshVersion)),
    unmount,
  };
}

// The titles of the case items the view shows, in order.
function shownCards(): string[] {
  return [...document.querySelectorAll('[aria-label^="Open case event "]')]
    .map((element) => element.getAttribute('aria-label')!.slice('Open case event '.length));
}

const titles = (events: CaseEvent[]) => events.map((event) => event.title);

async function expectCards(events: CaseEvent[]) {
  await waitFor(() => expect(shownCards()).toEqual(titles(events)));
}

// Lets every answered request reach the view and React render the result.
async function settle() {
  for (let round = 0; round < 5; round += 1) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

// jsdom has no layout, so every scroll position is near the end of the list.
async function scrollToEnd() {
  fireEvent.scroll(document.querySelector('.mantine-ScrollArea-viewport')!);
  await settle();
}

async function answer(request: PendingRequest, body?: unknown) {
  act(() => {
    if (body === undefined) {
      server.answer(request);
    } else {
      request.respond(body);
    }
  });
  await settle();
}

function button(label: string): HTMLElement {
  const match = [...document.querySelectorAll('button')]
    .find((element) => element.getAttribute('aria-label') === label || element.textContent?.trim() === label);
  if (!match) throw new Error(`no button ${label}`);
  return match;
}

const endMarker = () => screen.queryByText('Beginning of actionable case evidence');
const errorAlert = () => screen.queryByText('Case view could not be loaded');
const itemCount = () => screen.getByText(/^(Loading…|[\d,]+ timeline points?)$/).textContent;

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('CaseView paging', { timeout: 30_000 }, () => {
  it('loads the first 50 cards, then 50 more per scroll until the server has no more', async () => {
    lanes.actionable = cards(1, 120);
    renderCaseView();
    await expectCards(cards(1, 50));
    expect(server.take()).toEqual([caseEvents()]);
    expect(itemCount()).toBe('120 timeline points');
    expect(endMarker()).toBeNull();

    await scrollToEnd();
    await expectCards(cards(1, 100));
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);
    expect(endMarker()).toBeNull();

    await scrollToEnd();
    await expectCards(cards(1, 120));
    expect(server.take()).toEqual([caseEvents({ offset: '100' })]);
    expect(endMarker()).not.toBeNull();

    await scrollToEnd();
    expect(server.take()).toEqual([]);
  });

  it('shows a page once, without the cards it repeats', async () => {
    lanes.actionable = cards(1, 120);
    renderCaseView();
    await expectCards(cards(1, 50));
    // Five new cards ahead of the loaded ones move the next page by five.
    lanes.actionable = [...cards(500, 5), ...cards(1, 120)];

    await scrollToEnd();
    await expectCards(cards(1, 95));
    expect(itemCount()).toBe('125 timeline points');
  });

  it('moves past a page that only repeats the cards shown', async () => {
    lanes.actionable = cards(1, 200);
    renderCaseView();
    await expectCards(cards(1, 50));
    // Fifty new cards ahead of the loaded ones: the next page repeats them.
    lanes.actionable = [...cards(500, 50), ...cards(1, 200)];
    server.take();

    await scrollToEnd();
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);
    expect(shownCards()).toEqual(titles(cards(1, 50)));

    await scrollToEnd();
    expect(server.take()).toEqual([caseEvents({ offset: '100' })]);
    await expectCards(cards(1, 100));
  });

  it('loads one page at a time, and none while the cards load', async () => {
    lanes.actionable = cards(1, 120);
    const view = renderCaseView();
    await expectCards(cards(1, 50));
    server.take();
    server.hold('GET /api/case-events');

    await scrollToEnd();
    await scrollToEnd();
    const [nextPage] = server.pending('GET /api/case-events');
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);
    await answer(nextPage);
    await expectCards(cards(1, 100));

    view.refresh(1);
    await settle();
    expect(server.take()).toEqual([caseEvents({ limit: '100' })]);
    await scrollToEnd();
    expect(server.take()).toEqual([]);
  });

  it('starts every new query with its first page and empties the list first', async () => {
    lanes.actionable = cards(1, 120);
    lanes.needs_review = cards(200, 3);
    renderCaseView();
    await expectCards(cards(1, 50));
    await scrollToEnd();
    await expectCards(cards(1, 100));
    server.take();
    server.hold('GET /api/case-events');

    fireEvent.click(screen.getByLabelText(/^Needs review/));
    await settle();
    expect(shownCards()).toEqual([]);
    expect(itemCount()).toBe('Loading…');
    const [lanePage] = server.pending('GET /api/case-events');
    expect(server.take()).toEqual([caseEvents({ lane: 'needs_review' })]);
    await answer(lanePage);
    await expectCards(cards(200, 3));

    server.release('GET /api/case-events');
    fireEvent.click(button('Sort case events oldest first'));
    await settle();
    fireEvent.click(screen.getByLabelText('Comments'));
    await settle();
    fireEvent.click(button('AI'));
    await settle();
    expect(server.take()).toEqual([
      caseEvents({ lane: 'needs_review', sort_direction: 'asc' }),
      caseEvents({ lane: 'needs_review', sort_direction: 'asc', types: 'comment' }),
      caseEvents({ lane: 'needs_review', sort_direction: 'asc', types: 'comment', categories: 'human' }),
    ]);
  });

  it('sends nothing and shows no card without an author', async () => {
    lanes.actionable = cards(1, 3);
    renderCaseView();
    await expectCards(cards(1, 3));
    server.take();

    fireEvent.click(button('Human'));
    fireEvent.click(button('AI'));
    await settle();
    expect(server.take()).toEqual([caseEvents({ categories: 'agent' })]);
    expect(shownCards()).toEqual([]);
    expect(screen.getByText('No author selected')).not.toBeNull();
    expect(itemCount()).toBe('0 timeline points');
    await scrollToEnd();
    expect(server.take()).toEqual([]);
  });

  it('reloads the loaded cards in place on a refresh', async () => {
    lanes.actionable = cards(1, 120);
    const view = renderCaseView();
    await expectCards(cards(1, 50));
    await scrollToEnd();
    await expectCards(cards(1, 100));
    server.take();
    server.hold('GET /api/case-events');

    view.refresh(1);
    await settle();
    // The cards stay while they reload.
    expect(shownCards()).toEqual(titles(cards(1, 100)));
    const [reload] = server.pending('GET /api/case-events');
    expect(server.take()).toEqual([caseEvents({ limit: '100' })]);
    lanes.actionable = [card(900), ...cards(1, 120)];
    await answer(reload);
    await expectCards([card(900), ...cards(1, 99)]);

    // The Refresh button does the same.
    server.release('GET /api/case-events');
    fireEvent.click(button('Refresh case view'));
    await settle();
    expect(server.take()).toEqual([caseEvents({ limit: '100' })]);

    // The next page follows the reloaded cards.
    await scrollToEnd();
    expect(server.take()).toEqual([caseEvents({ offset: '100' })]);
    await expectCards([card(900), ...cards(1, 120)]);
  });

  it('reloads more than 200 cards in requests of at most 200', async () => {
    lanes.actionable = cards(1, 260);
    const view = renderCaseView();
    await expectCards(cards(1, 50));
    for (let page = 2; page <= 5; page += 1) {
      await scrollToEnd();
      await expectCards(cards(1, page * 50));
    }
    server.take();

    view.refresh(1);
    await settle();
    expect(server.take()).toEqual([
      caseEvents({ limit: '200' }),
      caseEvents({ limit: '50', offset: '200' }),
    ]);
    await expectCards(cards(1, 250));
  });

  it('shows the lane as empty when the first page has no card', async () => {
    renderCaseView();
    await waitFor(() => expect(screen.getByText('No actionable findings')).not.toBeNull());
    expect(server.take()).toEqual([caseEvents()]);
    expect(itemCount()).toBe('0 timeline points');
    expect(endMarker()).toBeNull();
    await scrollToEnd();
    expect(server.take()).toEqual([]);
  });

  it('reports a failed first page and loads it again on retry', async () => {
    lanes.actionable = cards(1, 3);
    server.route('GET /api/case-events', () => new Reply(500, { error: 'disk full' }));
    renderCaseView();
    await waitFor(() => expect(errorAlert()).not.toBeNull());
    expect(screen.getByText('API error: 500 Internal Server Error: disk full')).not.toBeNull();
    expect(shownCards()).toEqual([]);
    server.take();

    server.route('GET /api/case-events', caseEventsRoute);
    fireEvent.click(button('Retry'));
    await expectCards(cards(1, 3));
    expect(server.take()).toEqual([caseEvents()]);
    expect(errorAlert()).toBeNull();
  });

  it('keeps the cards when a refresh fails', async () => {
    lanes.actionable = cards(1, 30);
    const view = renderCaseView();
    await expectCards(cards(1, 30));

    server.route('GET /api/case-events', () => new Reply(500, { error: 'busy' }));
    view.refresh(1);
    await waitFor(() => expect(errorAlert()).not.toBeNull());
    expect(shownCards()).toEqual(titles(cards(1, 30)));
    expect(itemCount()).toBe('30 timeline points');
  });

  it('keeps loading further cards after a failed refresh', async () => {
    lanes.actionable = cards(1, 120);
    const view = renderCaseView();
    await expectCards(cards(1, 50));

    server.route('GET /api/case-events', () => new Reply(500, { error: 'busy' }));
    view.refresh(1);
    await waitFor(() => expect(errorAlert()).not.toBeNull());
    // The kept cards are not the end of the lane.
    expect(endMarker()).toBeNull();
    server.route('GET /api/case-events', caseEventsRoute);
    server.take();

    await scrollToEnd();
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);
    await expectCards(cards(1, 100));
  });

  it('keeps the cards when a page fails and tries the page again on the next scroll', async () => {
    lanes.actionable = cards(1, 120);
    renderCaseView();
    await expectCards(cards(1, 50));
    server.take();

    server.route('GET /api/case-events', () => new Reply(500, { error: 'busy' }));
    await scrollToEnd();
    await waitFor(() => expect(errorAlert()).not.toBeNull());
    expect(shownCards()).toEqual(titles(cards(1, 50)));
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);

    server.route('GET /api/case-events', caseEventsRoute);
    await scrollToEnd();
    await expectCards(cards(1, 100));
    expect(server.take()).toEqual([caseEvents({ offset: '50' })]);
  });

  it('clears a page error when a later page loads', async () => {
    lanes.actionable = cards(1, 120);
    renderCaseView();
    await expectCards(cards(1, 50));
    server.route('GET /api/case-events', () => new Reply(500, { error: 'busy' }));
    await scrollToEnd();
    await waitFor(() => expect(errorAlert()).not.toBeNull());

    server.route('GET /api/case-events', caseEventsRoute);
    await scrollToEnd();
    await expectCards(cards(1, 100));
    expect(errorAlert()).toBeNull();
  });

  it('drops a page that was loading when the query changed', async () => {
    lanes.actionable = cards(1, 120);
    lanes.needs_review = cards(200, 3);
    renderCaseView();
    await expectCards(cards(1, 50));
    server.rejectAborted = false;
    server.hold('GET /api/case-events');

    await scrollToEnd();
    fireEvent.click(screen.getByLabelText(/^Needs review/));
    await settle();
    const [stalePage, lanePage] = server.pending('GET /api/case-events');
    expect(stalePage.params.offset).toBe('50');
    expect(stalePage.signal?.aborted).toBe(true);

    await answer(lanePage);
    await answer(stalePage);
    await expectCards(cards(200, 3));
  });

  it.each(['before', 'after'])('ignores a superseded load answered %s the current one', async (order) => {
    lanes.actionable = cards(1, 3);
    lanes.needs_review = cards(200, 3);
    renderCaseView();
    await expectCards(cards(1, 3));
    server.rejectAborted = false;
    server.hold('GET /api/case-events');

    fireEvent.click(screen.getByLabelText(/^Needs review/));
    await settle();
    fireEvent.click(screen.getByLabelText(/^AI-cleared/));
    await settle();
    const [stale, current] = server.pending('GET /api/case-events');
    expect(stale.signal?.aborted).toBe(true);

    if (order === 'before') {
      await answer(stale);
      expect(shownCards()).toEqual([]);
    }
    await answer(current);
    if (order === 'after') {
      await answer(stale);
    }
    await waitFor(() => expect(screen.getByText('No AI-cleared findings')).not.toBeNull());
    expect(shownCards()).toEqual([]);
  });

  it('removes a dismissed card and reloads as many cards as are left', async () => {
    lanes.actionable = cards(1, 120);
    renderCaseView();
    await expectCards(cards(1, 50));
    await scrollToEnd();
    await expectCards(cards(1, 100));
    server.take();
    server.route('POST /api/case-dispositions', dismissNamedPoints);
    server.hold('GET /api/case-events');

    fireEvent.click(button('Verdict on Card 3'));
    fireEvent.click(await screen.findByText('Not relevant'));
    await settle();
    const remaining = cards(1, 100).filter((event) => event.title !== 'Card 3');
    expect(shownCards()).toEqual(titles(remaining));
    expect(itemCount()).toBe('119 timeline points');
    expect(server.take()).toEqual([
      { method: 'POST', path: '/api/case-dispositions', params: {} },
      caseEvents({ limit: '99' }),
    ]);
  });

  // The points of one source record are one item, wherever they load.
  it('adds a point on a later page to the item of its record', async () => {
    const twin = { ...card(55), object_id: card(2).object_id };
    lanes.actionable = cards(1, 60).map((event) => event.event_id === twin.event_id ? twin : event);
    renderCaseView();
    await expectCards(cards(1, 50));
    await scrollToEnd();
    const items = cards(1, 60).filter((event) => event.title !== 'Card 55');
    await expectCards(items);
    expect(itemCount()).toBe('60 timeline points');
    server.take();
    server.route('POST /api/case-dispositions', dismissNamedPoints);

    // One decision removes both points; the reload asks for the points left.
    fireEvent.click(button('Verdict on Card 2'));
    fireEvent.click(await screen.findByText('Not relevant'));
    await settle();
    expect(shownCards()).toEqual(titles(items.filter((event) => event.title !== 'Card 2')));
    expect(server.take()).toEqual([
      { method: 'POST', path: '/api/case-dispositions', params: {} },
      caseEvents({ limit: '58' }),
    ]);
    expect(itemCount()).toBe('58 timeline points');
  });

  it('aborts the cards that load when the case closes', async () => {
    server.hold('GET /api/case-events');
    const view = renderCaseView();
    await settle();
    const [firstPage] = server.pending('GET /api/case-events');

    view.unmount();
    expect(firstPage.signal?.aborted).toBe(true);
  });

  it('aborts a further page that loads when the case closes', async () => {
    lanes.actionable = cards(1, 120);
    const view = renderCaseView();
    await expectCards(cards(1, 50));
    server.hold('GET /api/case-events');
    await scrollToEnd();
    const [nextPage] = server.pending('GET /api/case-events');
    expect(nextPage.params.offset).toBe('50');

    view.unmount();
    expect(nextPage.signal?.aborted).toBe(true);
  });
});
