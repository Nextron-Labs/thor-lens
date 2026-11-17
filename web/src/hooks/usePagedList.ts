import { useCallback, useEffect, useRef, useState } from 'react';

// What the paging reads from a list answer.
export interface ListPage<T> {
  events?: T[] | null;
  has_more: boolean;
  offset: number;
}

// How a caller handles the answer to one list request.
export interface ListRequest<TPage, TItem> {
  // The error shown for a failure that is not an Error.
  fallbackError: string;
  // Applies the rest of a current answer (totals, the selection) after the
  // list shows rows, its new rows.
  onAnswer?: (answer: TPage, rows: TItem[]) => void;
  // Runs for a failure of the current request, after the error is set.
  onError?: (error: unknown) => void;
}

interface PagedListOptions<TQuery, TPage> {
  // Requests limit rows of query from offset. It must be a stable function.
  fetchPage: (query: TQuery, limit: number, offset: number, signal: AbortSignal) => Promise<TPage>;
  // The rows of the first page and of each further page.
  pageSize: number;
  // The most rows the server returns for one request.
  maxLimit: number;
  // The most rows the list keeps. A further page drops as many rows at the
  // other end, which load again on the way back. Unset keeps every row.
  maxRows?: number;
}

// Appends the rows of page that rows does not show yet.
function appendNewRows<TItem extends { event_id: string }>(rows: TItem[], page: TItem[]): TItem[] {
  const rowIDs = new Set(rows.map((row) => row.event_id));
  const next = [...rows];
  for (const row of page) {
    if (rowIDs.has(row.event_id)) continue;
    rowIDs.add(row.event_id);
    next.push(row);
  }
  return next;
}

const errorText = (error: unknown, fallback: string) => (error instanceof Error ? error.message : fallback);

// An offset-paged event list: its first page, further pages on demand, and
// the loaded rows again in place. A load, a reload or a cancel supersedes
// every request before it: their answers are dropped. A further page waits
// until no load or other page runs.
export function usePagedList<TQuery, TItem extends { event_id: string }, TPage extends ListPage<TItem>>({
  fetchPage,
  pageSize,
  maxLimit,
  maxRows = Number.POSITIVE_INFINITY,
}: PagedListOptions<TQuery, TPage>) {
  const [items, setItems] = useState<TItem[]>([]);
  const [hasMore, setHasMore] = useState(false);
  // No list has loaded yet: show the loader, not an empty result, until the
  // first load answers.
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  // A load anchored further down has rows in front of its first page.
  const [hasEarlier, setHasEarlier] = useState(false);
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The rows shown, for the requests that follow before the next render.
  const itemsRef = useRef<TItem[]>([]);
  // The offset of the first loaded row, the rows the server repeated from
  // shown rows, and whether it has rows after the loaded ones. The next page
  // starts after every row read: the shown rows and the repeated ones.
  const rangeRef = useRef({ start: 0, repeated: 0, hasMore: false });
  // Counts the loads, reloads and cancels. An answer applies only while no
  // newer one started.
  const generationRef = useRef(0);
  const loadAbortRef = useRef<AbortController | null>(null);
  const pageAbortRef = useRef<AbortController | null>(null);

  const show = useCallback((rows: TItem[], start: number, repeated: number, more: boolean) => {
    itemsRef.current = rows;
    rangeRef.current = { start, repeated, hasMore: more };
    setItems(rows);
    setHasMore(more);
    setHasEarlier(start > 0);
  }, []);

  // Stops every request and drops their answers.
  const cancel = useCallback(() => {
    generationRef.current += 1;
    loadAbortRef.current?.abort();
    loadAbortRef.current = null;
    pageAbortRef.current?.abort();
    pageAbortRef.current = null;
    setLoadingMore(false);
    setLoadingEarlier(false);
  }, []);

  useEffect(() => cancel, [cancel]);

  // Empties the list. loadingNext shows the loader until the next load.
  const clear = useCallback((loadingNext: boolean) => {
    cancel();
    show([], 0, 0, false);
    setError(null);
    setLoading(loadingNext);
  }, [cancel, show]);

  // Changes the shown rows in place. Dropping rows the server no longer
  // lists starts the next page as many rows earlier.
  const updateItems = useCallback((change: (rows: TItem[]) => TItem[]) => {
    const rows = change(itemsRef.current);
    itemsRef.current = rows;
    setItems(rows);
  }, []);

  const beginLoad = useCallback(() => {
    cancel();
    const controller = new AbortController();
    loadAbortRef.current = controller;
    setLoading(true);
    setError(null);
    return { controller, generation: generationRef.current };
  }, [cancel]);

  const endLoad = useCallback((controller: AbortController) => {
    if (loadAbortRef.current !== controller) return;
    loadAbortRef.current = null;
    setLoading(false);
  }, []);

  // Loads the first page of query in place of the list, in one request. The
  // answer can start at another offset: the Timeline's list anchors it on the
  // selected event. A failure empties the list.
  const load = useCallback(async (query: TQuery, request: ListRequest<TPage, TItem>) => {
    const { controller, generation } = beginLoad();
    try {
      const answer = await fetchPage(query, pageSize, 0, controller.signal);
      if (generation !== generationRef.current) return;
      const page = answer.events || [];
      const rows = appendNewRows([], page);
      show(rows, answer.offset, page.length - rows.length, answer.has_more);
      request.onAnswer?.(answer, rows);
    } catch (err) {
      if (generation !== generationRef.current) return;
      show([], 0, 0, false);
      setError(errorText(err, request.fallbackError));
      request.onError?.(err);
    } finally {
      endLoad(controller);
    }
  }, [beginLoad, endLoad, fetchPage, pageSize, show]);

  // Loads the rows the list has read again, at their offsets, in requests of
  // at most maxLimit rows. The list keeps its length, so the view keeps its
  // place. A failure keeps the rows: a short transport interruption does not
  // blank the view, and further pages still follow them.
  const reload = useCallback(async (query: TQuery, request: ListRequest<TPage, TItem>) => {
    const { start, repeated } = rangeRef.current;
    const count = Math.max(pageSize, itemsRef.current.length + repeated);
    const { controller, generation } = beginLoad();
    try {
      let rows: TItem[] = [];
      let read = 0;
      let answer: TPage;
      for (;;) {
        answer = await fetchPage(query, Math.min(count - read, maxLimit), start + read, controller.signal);
        const page = answer.events || [];
        read += page.length;
        rows = appendNewRows(rows, page);
        if (!answer.has_more || page.length === 0 || read >= count) break;
      }
      if (generation !== generationRef.current) return;
      show(rows, start, read - rows.length, answer.has_more);
      request.onAnswer?.(answer, rows);
    } catch (err) {
      if (generation !== generationRef.current) return;
      setError(errorText(err, request.fallbackError));
      request.onError?.(err);
    } finally {
      endLoad(controller);
    }
  }, [beginLoad, endLoad, fetchPage, maxLimit, pageSize, show]);

  // Appends the next page of query. A page waits for a running load: until
  // it answers, the rows and the offsets are the previous query's.
  const loadMore = useCallback(async (query: TQuery, request: ListRequest<TPage, TItem>) => {
    if (loadAbortRef.current || pageAbortRef.current || !rangeRef.current.hasMore) return;
    const generation = generationRef.current;
    const controller = new AbortController();
    pageAbortRef.current = controller;
    setLoadingMore(true);
    setError(null);
    try {
      const { start, repeated } = rangeRef.current;
      const answer = await fetchPage(
        query,
        pageSize,
        start + itemsRef.current.length + repeated,
        controller.signal,
      );
      if (generation !== generationRef.current) return;
      const page = answer.events || [];
      // The rows can have changed in place meanwhile, not in number: a
      // caller that drops rows cancels the page.
      const shown = itemsRef.current;
      const rows = appendNewRows(shown, page);
      // Over the cap, the first rows go, and the list starts as much later.
      const dropped = Math.max(0, rows.length - maxRows);
      const kept = dropped > 0 ? rows.slice(dropped) : rows;
      show(kept, start + dropped, repeated + page.length - (rows.length - shown.length), answer.has_more);
      request.onAnswer?.(answer, kept);
    } catch (err) {
      if (generation !== generationRef.current) return;
      setError(errorText(err, request.fallbackError));
      request.onError?.(err);
    } finally {
      if (pageAbortRef.current === controller) {
        pageAbortRef.current = null;
        setLoadingMore(false);
      }
    }
  }, [fetchPage, maxRows, pageSize, show]);

  // Puts the page before the first loaded row in front of the rows. A page
  // waits as in loadMore, and the two exclude each other.
  const loadEarlier = useCallback(async (query: TQuery, request: ListRequest<TPage, TItem>) => {
    const { start } = rangeRef.current;
    if (loadAbortRef.current || pageAbortRef.current || start === 0) return;
    const generation = generationRef.current;
    const controller = new AbortController();
    pageAbortRef.current = controller;
    setLoadingEarlier(true);
    setError(null);
    try {
      const offset = Math.max(0, start - pageSize);
      const answer = await fetchPage(query, start - offset, offset, controller.signal);
      if (generation !== generationRef.current) return;
      const page = answer.events || [];
      const shown = itemsRef.current;
      const rows = appendNewRows(appendNewRows([], page), shown);
      const { repeated, hasMore: more } = rangeRef.current;
      const joined = page.length + shown.length - rows.length;
      if (rows.length > maxRows) {
        // Over the cap, the last rows go. The rows the server repeated
        // between them are not known: the next page may read some again.
        const kept = rows.slice(0, maxRows);
        show(kept, offset, joined, true);
        request.onAnswer?.(answer, kept);
      } else {
        show(rows, offset, repeated + joined, more);
        request.onAnswer?.(answer, rows);
      }
    } catch (err) {
      if (generation !== generationRef.current) return;
      setError(errorText(err, request.fallbackError));
      request.onError?.(err);
    } finally {
      if (pageAbortRef.current === controller) {
        pageAbortRef.current = null;
        setLoadingEarlier(false);
      }
    }
  }, [fetchPage, maxRows, pageSize, show]);

  return {
    items,
    hasMore,
    hasEarlier,
    loading,
    loadingMore,
    loadingEarlier,
    error,
    load,
    reload,
    loadMore,
    loadEarlier,
    updateItems,
    clear,
    cancel,
  };
}
