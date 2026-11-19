// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import {
  addComment,
  addExclusionFilter,
  addTag,
  bindCaseAPIToAppState,
  clearAllTags,
  downloadCaseExport,
  fetchJSON,
  getAllTags,
  getMeta,
  onAccessRequired,
  onCaseAPIBindingChange,
  removeExclusionFilter,
  restoreCaseEvent,
  saveConfig,
  setBookmark,
  setCaseDisposition,
} from './client';
import { stopAgentRun } from './agents';
import type { MCPInfo, ServerAppState, UIConfig } from './types';

describe('downloadCaseExport', () => {
  const { createObjectURL, revokeObjectURL } = URL;
  let click: Mock<(href: string, download: string) => void>;
  let revoked: string[];

  beforeEach(() => {
    vi.useFakeTimers();
    revoked = [];
    // jsdom implements neither object URLs nor downloads.
    Object.assign(URL, {
      createObjectURL: () => 'blob:case-export',
      revokeObjectURL: (url: string) => revoked.push(url),
    });
    click = vi.fn();
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function clickLink(this: HTMLAnchorElement) {
      click(this.href, this.download);
    });
    vi.stubGlobal('fetch', vi.fn(async () => new Response('id,title\n', {
      headers: { 'Content-Disposition': 'attachment; filename="case1-actionable.csv"' },
    })));
  });

  afterEach(() => {
    Object.assign(URL, { createObjectURL, revokeObjectURL });
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('keeps the download URL alive while the browser reads it', async () => {
    await downloadCaseExport('csv', { lane: 'actionable' });
    expect(click).toHaveBeenCalledWith('blob:case-export', 'case1-actionable.csv');

    // Firefox and Safari read the blob after click() returns.
    await vi.advanceTimersByTimeAsync(1_000);
    expect(revoked).toEqual([]);

    await vi.advanceTimersByTimeAsync(60_000);
    expect(revoked).toEqual(['blob:case-export']);
  });
});

describe('onCaseAPIBindingChange', () => {
  const ready = (name: string, activationID: string): ServerAppState => ({
    mode: 'ready',
    active_case: { name },
    mcp: { case_activation_id: activationID } as MCPInfo,
  });

  it('reports when the API is bound to another case activation or to none', () => {
    bindCaseAPIToAppState({ mode: 'setup' });
    const changed = vi.fn();
    const unsubscribe = onCaseAPIBindingChange(changed);

    bindCaseAPIToAppState(ready('case-a', 'act-1'));
    bindCaseAPIToAppState(ready(' case-a ', 'act-1'));
    expect(changed).toHaveBeenCalledTimes(1);
    bindCaseAPIToAppState(ready('case-a', 'act-2'));
    bindCaseAPIToAppState(ready('case-b', 'act-2'));
    expect(changed).toHaveBeenCalledTimes(3);
    bindCaseAPIToAppState({ mode: 'setup' });
    bindCaseAPIToAppState({ mode: 'setup', active_case: { name: 'case-b' } });
    expect(changed).toHaveBeenCalledTimes(4);

    unsubscribe();
    bindCaseAPIToAppState(ready('case-c', 'act-3'));
    expect(changed).toHaveBeenCalledTimes(4);
    bindCaseAPIToAppState({ mode: 'setup' });
  });
});

describe('getAllTags', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('asks for the origin of each tag and answers the counts and the origins', async () => {
    const send = vi.fn<(input: RequestInfo | URL) => Promise<Response>>(async () => new Response(JSON.stringify({
      benign: { count: 3, human: 3, agent: 0 },
      'cobalt-strike': { count: 140, human: 2, agent: 140 },
      cobaltstrike: { count: 10, human: 0, agent: 10 },
      // A server without origins answers the count alone.
      legacy: 4,
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    vi.stubGlobal('fetch', send);

    const tags = await getAllTags();
    expect(String(send.mock.calls[0][0])).toBe('/api/tags?include=origin');
    expect(tags).toEqual({
      counts: { benign: 3, 'cobalt-strike': 140, cobaltstrike: 10, legacy: 4 },
      origins: { benign: 'human', 'cobalt-strike': 'both', cobaltstrike: 'agent' },
    });
    // The counts keep the server's order, which the Tags filter lists.
    expect(Object.keys(tags.counts)).toEqual(['benign', 'cobalt-strike', 'cobaltstrike', 'legacy']);
  });
});

describe('fetchJSON', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('repeats a GET once after a network error, and no other request', async () => {
    vi.useFakeTimers();
    const send = vi.fn(async (): Promise<Response> => {
      if (send.mock.calls.length % 2 === 1) throw new TypeError('Failed to fetch');
      return new Response('{"ok":true}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    vi.stubGlobal('fetch', send);

    const get = fetchJSON('/api/ingest');
    await vi.advanceTimersByTimeAsync(149);
    expect(send).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    await expect(get).resolves.toEqual({ ok: true });
    expect(send).toHaveBeenCalledTimes(2);

    await expect(fetchJSON('/api/ingest/finalize', { method: 'POST' })).rejects.toThrow('Failed to fetch');
    expect(send).toHaveBeenCalledTimes(3);
  });

  it('ends a GET at once when it is aborted while it waits to be repeated', async () => {
    vi.useFakeTimers();
    const send = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      // Like a real fetch, an aborted request is not sent.
      if (init?.signal?.aborted) throw new DOMException('Aborted', 'AbortError');
      throw new TypeError('Failed to fetch');
    });
    vi.stubGlobal('fetch', send);
    const controller = new AbortController();
    let outcome: unknown;
    fetchJSON('/api/ingest', { signal: controller.signal }).then(
      () => { outcome = 'resolved'; },
      (error: unknown) => { outcome = error; },
    );

    // The network error is repeated after 150 ms. The caller aborts first.
    await vi.advanceTimersByTimeAsync(50);
    expect(send).toHaveBeenCalledTimes(1);
    controller.abort();
    await vi.advanceTimersByTimeAsync(0);
    expect(outcome).toMatchObject({ name: 'AbortError' });

    await vi.advanceTimersByTimeAsync(1_000);
    expect(send).toHaveBeenCalledTimes(1);
  });
});

describe('the request header', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // The service refuses an API request that changes something unless it
  // carries X-THOR-Lens-Request: 1. The shared request helper sends it, so
  // that no request function can leave it out.
  it('goes with every request that changes something and with no read', async () => {
    const send = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async () => new Response(
      '{"created":true,"id":1}',
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    ));
    vi.stubGlobal('fetch', send);
    const eventID = '0123456789abcdef';

    await addTag(eventID, 'reviewed');
    await addComment(eventID, 'checked');
    await setBookmark(eventID);
    await setCaseDisposition(eventID, { disposition: 'dismissed', reason: 'false_positive' });
    await restoreCaseEvent(eventID);
    await addExclusionFilter('C:\\Temp', 'path');
    await removeExclusionFilter(1);
    await clearAllTags();
    await saveConfig({} as UIConfig);
    await stopAgentRun('run-1');
    await getMeta();

    const sent = send.mock.calls.map(([input, init]) => ({
      request: `${init?.method || 'GET'} ${String(input)}`,
      header: new Headers(init?.headers).get('X-THOR-Lens-Request'),
    }));
    expect(sent).toEqual([
      { request: `POST /api/event/${eventID}/tags`, header: '1' },
      { request: `POST /api/event/${eventID}/comments`, header: '1' },
      { request: `PUT /api/event/${eventID}/bookmark`, header: '1' },
      { request: `PUT /api/event/${eventID}/case-disposition`, header: '1' },
      { request: `DELETE /api/event/${eventID}/case-disposition`, header: '1' },
      { request: 'POST /api/exclusion-filters', header: '1' },
      { request: 'DELETE /api/exclusion-filters/1', header: '1' },
      { request: 'DELETE /api/tags', header: '1' },
      { request: 'POST /api/config', header: '1' },
      { request: 'POST /api/agents/runs/run-1/stop', header: '1' },
      { request: 'GET /api/meta', header: null },
    ]);
  });
});

describe('onAccessRequired', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('tells its listener when the service refuses a request for the missing access token', async () => {
    const listener = vi.fn();
    const stop = onAccessRequired(listener);
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: 'needs its access token' }), {
      status: 401,
      headers: { 'Content-Type': 'application/json', 'X-THOR-Lens-Access': 'token' },
    })));

    await expect(getMeta()).rejects.toThrow('401');
    expect(listener).toHaveBeenCalledTimes(1);

    stop();
    await expect(getMeta()).rejects.toThrow('401');
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it('leaves a 401 that a handler passes on to the caller', async () => {
    const listener = vi.fn();
    const stop = onAccessRequired(listener);
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: 'the provider refused the key' }), {
      status: 401,
      headers: { 'Content-Type': 'application/json' },
    })));

    await expect(getMeta()).rejects.toThrow('401');
    expect(listener).not.toHaveBeenCalled();
    stop();
  });
});
