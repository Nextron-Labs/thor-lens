import { useState } from 'react';
import * as api from '../api/client';
import type { ReferenceTargetMatch } from '../api/types';

// Looks a reference's target up among the imported events when its card is
// clicked. A single match opens through onSelectEvent at once. Several
// matches, or none, stay shown until the next click hides them; after a
// single match or an error, the next click looks the target up again.
export function useReferenceResolution(
  targetId: string,
  onSelectEvent?: (
    event: ReferenceTargetMatch,
    targetId: string,
  ) => void | Promise<void>,
) {
  const [resolution, setResolution] = useState<{
    status: 'idle' | 'loading' | 'resolved' | 'opening' | 'error';
    events: ReferenceTargetMatch[];
    hasMore: boolean;
    openingEventId?: string;
    error?: string;
  }>({ status: 'idle', events: [], hasMore: false });

  const openMatch = async (event: ReferenceTargetMatch) => {
    if (!onSelectEvent) return;
    setResolution((current) => ({
      ...current,
      status: 'opening',
      openingEventId: event.event_id,
      error: undefined,
    }));
    try {
      await onSelectEvent(event, targetId);
      setResolution((current) => ({
        ...current,
        status: 'resolved',
        openingEventId: undefined,
      }));
    } catch (error) {
      setResolution((current) => ({
        ...current,
        status: 'error',
        openingEventId: undefined,
        error: error instanceof Error ? error.message : 'Failed to open the referenced event',
      }));
    }
  };

  const resolveTarget = async () => {
    if (!onSelectEvent || !targetId || resolution.status === 'loading' || resolution.status === 'opening') {
      return;
    }

    if (resolution.status === 'resolved' && resolution.events.length !== 1) {
      setResolution({ status: 'idle', events: [], hasMore: false });
      return;
    }

    setResolution({ status: 'loading', events: [], hasMore: false });
    try {
      const result = await api.resolveReferenceTarget(targetId);
      if (result.events.length === 1) {
        setResolution({ status: 'resolved', events: result.events, hasMore: result.has_more });
        await openMatch(result.events[0]);
        return;
      }
      setResolution({
        status: 'resolved',
        events: result.events,
        hasMore: result.has_more,
      });
    } catch (error) {
      setResolution({
        status: 'error',
        events: [],
        hasMore: false,
        error: error instanceof Error ? error.message : 'Failed to resolve this reference',
      });
    }
  };

  return { resolution, openMatch, resolveTarget };
}
