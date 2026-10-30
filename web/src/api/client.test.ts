// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { bindCaseAPIToAppState, downloadCaseExport, fetchJSON, onCaseAPIBindingChange } from './client';
import type { MCPInfo, ServerAppState } from './types';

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
