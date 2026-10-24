// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { downloadCaseExport } from './client';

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
