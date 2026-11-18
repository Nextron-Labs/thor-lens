import { useEffect } from 'react';

// While active, leaving or reloading the page asks first, with the browser's
// own question: an upload in progress, or unsent text, would be lost.
export function useUnloadGuard(active: boolean) {
  useEffect(() => {
    if (!active) return undefined;
    const ask = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', ask);
    return () => window.removeEventListener('beforeunload', ask);
  }, [active]);
}
