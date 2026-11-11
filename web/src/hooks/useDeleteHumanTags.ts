import { useRef, useState } from 'react';
import * as api from '../api/client';

// The human tags the deletion would delete, as far as the server tells.
export type HumanTagCount =
  | { state: 'counting' }
  | { state: 'counted'; tags: number; names: number }
  | { state: 'unknown'; error?: string };

/**
 * The confirmation of deleting all human tags: opening it counts the tags,
 * and a count that answers after it was closed is dropped.
 */
export function useDeleteHumanTags() {
  const [opened, setOpened] = useState(false);
  const [count, setCount] = useState<HumanTagCount>({ state: 'counting' });
  const requestSequenceRef = useRef(0);

  const open = () => {
    requestSequenceRef.current += 1;
    const sequence = requestSequenceRef.current;
    setOpened(true);
    setCount({ state: 'counting' });
    api.getHumanTagCount().then(
      (counted) => {
        if (requestSequenceRef.current !== sequence) return;
        setCount(counted ? { state: 'counted', ...counted } : { state: 'unknown' });
      },
      (error: unknown) => {
        if (requestSequenceRef.current !== sequence) return;
        setCount({ state: 'unknown', error: error instanceof Error ? error.message : undefined });
      },
    );
  };

  const close = () => {
    requestSequenceRef.current += 1;
    setOpened(false);
  };

  return { opened, count, open, close };
}
