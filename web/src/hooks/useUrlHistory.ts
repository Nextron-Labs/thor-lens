import { useCallback, useEffect, useLayoutEffect, useRef } from 'react';

// Browsers limit how often a page may rewrite its address (Safari: 100 times
// in 30 seconds). A replace follows the previous write by at least this long,
// so that j or k held down writes a few entries, not one per row.
const REPLACE_INTERVAL_MS = 150;

function writeAddress(mode: 'push' | 'replace', search: string) {
  if (search === window.location.search) return;
  const url = `${window.location.pathname}${search}${window.location.hash}`;
  try {
    if (mode === 'push') window.history.pushState(null, '', url);
    else window.history.replaceState(null, '', url);
  } catch (error) {
    // A browser that refuses the write keeps the previous address.
    console.warn('The address could not be updated:', error);
  }
}

/**
 * Keeps the address's query string at `search`, the one the shown state
 * makes, and hands the entries that Back and Forward show to `onPopState`.
 * A change replaces the current history entry, unless `requestPush` was
 * called in the action that makes it: then it adds an entry, and Back
 * returns to the state before the action.
 */
export function useUrlHistory(search: string, onPopState: (search: string) => void) {
  const pushRequestedRef = useRef(false);
  // The search of the last render on screen, which a delayed replace writes.
  const shownSearchRef = useRef(search);
  const replaceTimerRef = useRef<number | null>(null);
  const lastWriteRef = useRef(0);
  const onPopStateRef = useRef(onPopState);

  const cancelReplace = useCallback(() => {
    if (replaceTimerRef.current === null) return;
    window.clearTimeout(replaceTimerRef.current);
    replaceTimerRef.current = null;
  }, []);

  const write = useCallback((mode: 'push' | 'replace', next: string) => {
    cancelReplace();
    lastWriteRef.current = Date.now();
    writeAddress(mode, next);
  }, [cancelReplace]);

  // Runs after every render: most renders change nothing in the address.
  useLayoutEffect(() => {
    onPopStateRef.current = onPopState;
    shownSearchRef.current = search;
    const push = pushRequestedRef.current;
    pushRequestedRef.current = false;
    if (search === window.location.search) {
      cancelReplace();
      return;
    }
    if (push) {
      write('push', search);
      return;
    }
    const wait = lastWriteRef.current + REPLACE_INTERVAL_MS - Date.now();
    if (wait <= 0) {
      write('replace', search);
    } else if (replaceTimerRef.current === null) {
      replaceTimerRef.current = window.setTimeout(() => {
        replaceTimerRef.current = null;
        write('replace', shownSearchRef.current);
      }, wait);
    }
  });

  // The entry being left keeps the state it shows before the action.
  const requestPush = useCallback(() => {
    if (replaceTimerRef.current !== null) write('replace', shownSearchRef.current);
    pushRequestedRef.current = true;
  }, [write]);

  useEffect(() => {
    const handlePopState = () => {
      cancelReplace();
      onPopStateRef.current(window.location.search);
    };
    window.addEventListener('popstate', handlePopState);
    return () => {
      window.removeEventListener('popstate', handlePopState);
      cancelReplace();
    };
  }, [cancelReplace]);

  return requestPush;
}
