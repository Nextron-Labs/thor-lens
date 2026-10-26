// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { bindCaseAPIToAppState, downloadCaseExport, onCaseAPIBindingChange } from './client';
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
