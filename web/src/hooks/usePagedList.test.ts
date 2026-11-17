// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { usePagedList, type ListPage } from './usePagedList';

interface Row {
  event_id: string;
}

const LIST: Row[] = Array.from({ length: 1000 }, (_, index) => ({ event_id: `row-${index}` }));
const REQUEST = { fallbackError: 'failed' };

// A server list of LIST that records the offsets it was asked for.
function server() {
  const requests: Array<{ limit: number; offset: number }> = [];
  const fetchPage = async (_query: string, limit: number, offset: number): Promise<ListPage<Row>> => {
    requests.push({ limit, offset });
    return {
      events: LIST.slice(offset, offset + limit),
      has_more: offset + limit < LIST.length,
      offset,
    };
  };
  return { fetchPage, requests };
}

function mount(fetchPage: ReturnType<typeof server>['fetchPage']) {
  return renderHook(() => usePagedList<string, Row, ListPage<Row>>({
    fetchPage,
    pageSize: 100,
    maxLimit: 2000,
    maxRows: 300,
  }));
}

const ids = (rows: Row[]) => [rows[0]?.event_id, rows[rows.length - 1]?.event_id, rows.length];

afterEach(cleanup);

describe('usePagedList page cap', () => {
  it('drops the pages furthest back and loads them again on the way back', async () => {
    const { fetchPage, requests } = server();
    const { result } = mount(fetchPage);

    await act(() => result.current.load('q', REQUEST));
    for (let page = 0; page < 3; page += 1) {
      await act(() => result.current.loadMore('q', REQUEST));
    }
    // Four pages read, three kept: the first one went.
    expect(ids(result.current.items)).toEqual(['row-100', 'row-399', 300]);
    expect(result.current.hasEarlier).toBe(true);
    expect(result.current.hasMore).toBe(true);

    // Back up: the dropped page comes again, and the last one goes.
    await act(() => result.current.loadEarlier('q', REQUEST));
    expect(ids(result.current.items)).toEqual(['row-0', 'row-299', 300]);
    expect(result.current.hasEarlier).toBe(false);
    expect(result.current.hasMore).toBe(true);

    // Down again: the next page starts after the rows kept.
    await act(() => result.current.loadMore('q', REQUEST));
    expect(ids(result.current.items)).toEqual(['row-100', 'row-399', 300]);
    expect(requests.map(({ offset }) => offset)).toEqual([0, 100, 200, 300, 0, 300]);
  });

  it('reloads the kept rows only', async () => {
    const { fetchPage, requests } = server();
    const { result } = mount(fetchPage);

    await act(() => result.current.load('q', REQUEST));
    for (let page = 0; page < 5; page += 1) {
      await act(() => result.current.loadMore('q', REQUEST));
    }
    requests.length = 0;
    await act(() => result.current.reload('q', REQUEST));

    expect(requests).toEqual([{ limit: 300, offset: 300 }]);
    expect(ids(result.current.items)).toEqual(['row-300', 'row-599', 300]);
  });
});
