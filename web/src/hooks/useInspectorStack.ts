import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, EventSummary } from '../api/types';

type InspectorEntry = {
  event: EventDetail;
  referenceTarget?: string;
};

const MAX_INSPECTOR_DEPTH = 25;

// The events the evidence details inspect: the selected event at the bottom
// and the referenced events opened from it above. A reference that loads
// after a call to invalidateInspection (another selection, closed details, a
// view switch) is dropped.
export function useInspectorStack(
  selectedEvent: EventSummary | null,
  eventDetail: EventDetail | null,
  setShowDetailPanel: (visible: boolean) => void,
) {
  const inspectorRequestIDRef = useRef(0);
  const [inspectorStack, setInspectorStack] = useState<InspectorEntry[]>([]);
  const inspectorMatchesSelection = Boolean(
    selectedEvent && inspectorStack[0]?.event.event_id === selectedEvent.event_id,
  );
  const inspectedEntry = inspectorMatchesSelection
    ? inspectorStack[inspectorStack.length - 1]
    : undefined;
  const inspectedEvent = inspectedEntry?.event;
  const inspectorParent = inspectorStack.length > 1
    ? inspectorStack[inspectorStack.length - 2].event
    : undefined;

  const invalidateInspection = useCallback(() => {
    inspectorRequestIDRef.current += 1;
  }, []);

  // A table selection starts a new inspection. Refreshes of the root event
  // update it in place without discarding any reference drill-down above it.
  useEffect(() => {
    if (!selectedEvent || !eventDetail || selectedEvent.event_id !== eventDetail.event_id) return;
    setInspectorStack((current) => {
      if (current[0]?.event.event_id !== eventDetail.event_id) {
        return [{ event: eventDetail }];
      }
      return current.map((entry, index) => index === 0 ? { ...entry, event: eventDetail } : entry);
    });
  }, [eventDetail, selectedEvent]);

  const refreshInspectedEvent = useCallback(async (eventId: string) => {
    const detail = await api.getEventDetail(eventId);
    setInspectorStack((current) => current.map((entry) => (
      entry.event.event_id === eventId ? { ...entry, event: detail } : entry
    )));
    return detail;
  }, []);

  const inspectRelatedEvent = useCallback(async (
    event: EventSummary,
    referenceTarget?: string,
  ) => {
    const requestID = ++inspectorRequestIDRef.current;
    const detail = await api.getEventDetail(event.event_id);
    if (requestID !== inspectorRequestIDRef.current) return;
    setInspectorStack((current) => {
      if (requestID !== inspectorRequestIDRef.current) return current;
      if (current[current.length - 1]?.event.event_id === detail.event_id) return current;
      const next = [...current, { event: detail, referenceTarget }];
      if (next.length <= MAX_INSPECTOR_DEPTH) return next;
      return [next[0], ...next.slice(-(MAX_INSPECTOR_DEPTH - 1))];
    });
    setShowDetailPanel(true);
  }, [setShowDetailPanel]);

  const inspectPreviousEvent = useCallback(() => {
    inspectorRequestIDRef.current += 1;
    setInspectorStack((current) => current.length > 1 ? current.slice(0, -1) : current);
  }, []);

  // Goes back past every referenced event to the selected one.
  const inspectSelectedEvent = useCallback(() => {
    inspectorRequestIDRef.current += 1;
    setInspectorStack((current) => current.slice(0, 1));
  }, []);

  return {
    inspectorMatchesSelection,
    inspectedEntry,
    inspectedEvent,
    inspectorParent,
    invalidateInspection,
    refreshInspectedEvent,
    inspectRelatedEvent,
    inspectPreviousEvent,
    inspectSelectedEvent,
  };
}
