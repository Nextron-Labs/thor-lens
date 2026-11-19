import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, EventsFilter, EventsResponse, EventSummary } from '../api/types';
import { isAbortError } from '../utils/abort';
import { usePagedList } from './usePagedList';
import type { TimelineFilters } from './useTimelineFilters';

export type EventList = ReturnType<typeof useEventList>;

const PAGE_SIZE = 100;
// The most events the server returns for one request.
const MAX_EVENTS_LIMIT = 2000;
// The most events the list keeps: the table renders only the rows near its
// viewport, and a live refresh reloads every kept row, so one request.
const MAX_LOADED_EVENTS = MAX_EVENTS_LIMIT;

// Requests limit events of the list filter from offset.
function fetchEventsPage(filter: EventsFilter, limit: number, offset: number, signal: AbortSignal) {
  return api.getEvents({ ...filter, limit, offset }, signal);
}

// The Timeline's event list, its pages and the selected event with its
// detail.
export function useEventList({ listFilter }: Pick<TimelineFilters, 'listFilter'>) {
  const {
    items: events,
    hasMore,
    hasEarlier: hasEarlierEvents,
    // No list has loaded yet: show the loader, not an empty result, until the
    // first query (which can wait for metadata, see sortModeSettled) answers.
    loading,
    loadingMore,
    loadingEarlier,
    error: eventLoadError,
    load: loadEventList,
    reload: reloadEventList,
    loadMore: loadMoreEventList,
    loadEarlier: loadEarlierEventList,
    updateItems: updateEvents,
  } = usePagedList<EventsFilter, EventSummary, EventsResponse>({
    fetchPage: fetchEventsPage,
    pageSize: PAGE_SIZE,
    maxLimit: MAX_EVENTS_LIMIT,
    maxRows: MAX_LOADED_EVENTS,
  });
  const [totalEvents, setTotalEvents] = useState<number | null>(null);
  const [selectedEvent, setSelectedEvent] = useState<EventSummary | null>(null);
  const [eventDetail, setEventDetail] = useState<EventDetail | null>(null);
  const [eventDetailLoadError, setEventDetailLoadError] = useState<string | null>(null);
  const [hiddenEventsCount, setHiddenEventsCount] = useState(0);
  const [showDetailPanel, setShowDetailPanel] = useState(false);
  const eventDetailRequestId = useRef(0);
  const selectedEventRef = useRef<EventSummary | null>(null);
  const eventDetailAbortController = useRef<AbortController | null>(null);

  useEffect(() => () => {
    eventDetailAbortController.current?.abort();
    eventDetailAbortController.current = null;
  }, []);

  const clearSelection = useCallback(() => {
    selectedEventRef.current = null;
    eventDetailRequestId.current += 1;
    eventDetailAbortController.current?.abort();
    eventDetailAbortController.current = null;
    setSelectedEvent(null);
    setEventDetail(null);
    setEventDetailLoadError(null);
    setShowDetailPanel(false);
  }, []);

  // Load events (initial load) - uses brushSelection if set
  const loadEvents = useCallback(async (filter: EventsFilter) => {
    const selectedEventForFilter = selectedEventRef.current;
    const selectedEventId = selectedEventForFilter?.event_id;
    await loadEventList({
      ...filter,
      selectedEventId,
      selectedEventTs: selectedEventForFilter?.ts,
    }, {
      fallbackError: 'Failed to load events',
      onAnswer: (data, rows) => {
        if (selectedEventId) {
          const refreshedSelection = rows.find((event) => event.event_id === selectedEventId);
          if (refreshedSelection && selectedEventRef.current?.event_id === selectedEventId) {
            selectedEventRef.current = refreshedSelection;
            setSelectedEvent(refreshedSelection);
          }
        }
        setTotalEvents(typeof data.total === 'number' ? data.total : null);
        setHiddenEventsCount(data.hidden_by_time_range || 0);
        if (
          selectedEventId &&
          data.selected_event_matches === false &&
          selectedEventRef.current?.event_id === selectedEventId
        ) {
          clearSelection();
        }
      },
      onError: (err) => {
        console.error('Failed to load events:', err);
        setTotalEvents(null);
        setHiddenEventsCount(0);
      },
    });
  }, [clearSelection, loadEventList]);

  // Reloads the rows the list has loaded, at their offsets, for their current
  // annotations. The list keeps its length, so the table keeps its scroll
  // position. On a failure the rows stay; Refresh loads them again.
  const reloadLoadedEvents = useCallback(async (filter: EventsFilter) => {
    await reloadEventList(filter, {
      fallbackError: 'Failed to reload events',
      onAnswer: (data, rows) => {
        const refreshedSelection = rows.find((row) => row.event_id === selectedEventRef.current?.event_id);
        if (refreshedSelection) {
          selectedEventRef.current = refreshedSelection;
          setSelectedEvent(refreshedSelection);
        }
        setTotalEvents(typeof data.total === 'number' ? data.total : null);
        setHiddenEventsCount(data.hidden_by_time_range || 0);
      },
      onError: (err) => console.error('Failed to reload events:', err),
    });
  }, [reloadEventList]);

  // Load more events (infinite scroll) - uses brushSelection if set
  const loadMoreEvents = useCallback(async () => {
    await loadMoreEventList(listFilter, {
      fallbackError: 'Failed to load more events',
      onError: (err) => console.error('Failed to load more events:', err),
    });
  }, [listFilter, loadMoreEventList]);

  // Load the rows before a first page the server anchored on the selection
  const loadEarlierEvents = useCallback(async () => {
    await loadEarlierEventList(listFilter, {
      fallbackError: 'Failed to load earlier events',
      onError: (err) => console.error('Failed to load earlier events:', err),
    });
  }, [listFilter, loadEarlierEventList]);

  // Load event detail
  const loadEventDetail = useCallback(async (eventId: string) => {
    const requestId = eventDetailRequestId.current + 1;
    eventDetailRequestId.current = requestId;
    // A newer load (j/k key repeat, a live refresh) supersedes this one.
    eventDetailAbortController.current?.abort();
    const controller = new AbortController();
    eventDetailAbortController.current = controller;
    setEventDetailLoadError(null);
    try {
      const data = await api.getEventDetail(eventId, controller.signal);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(data);
      }
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load event detail:', err);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(null);
        setEventDetailLoadError(
          err instanceof Error ? err.message : 'Evidence details could not be loaded.',
        );
      }
    } finally {
      if (eventDetailAbortController.current === controller) {
        eventDetailAbortController.current = null;
      }
    }
  }, []);

  // Shows a detail that App loaded after an annotation write, while its event
  // is still the selected one. A load still in flight may predate the write:
  // it is dropped.
  const showEventDetail = useCallback((detail: EventDetail) => {
    if (selectedEventRef.current?.event_id !== detail.event_id) return;
    eventDetailRequestId.current += 1;
    eventDetailAbortController.current?.abort();
    eventDetailAbortController.current = null;
    setEventDetailLoadError(null);
    setEventDetail(detail);
  }, []);

  // Select an event
  const selectEvent = useCallback((event: EventSummary) => {
    selectedEventRef.current = event;
    setSelectedEvent(event);
    // Keep the current detail pane mounted until the next event is ready so
    // keyboard navigation does not repeatedly collapse and expand the layout.
    void loadEventDetail(event.event_id);
    setShowDetailPanel(true); // Auto-show detail pane when selecting an event
  }, [loadEventDetail]);

  // Navigate events
  const selectNext = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEventRef.current?.event_id);
    if (idx < events.length - 1) {
      selectEvent(events[idx + 1]);
    }
  }, [events, selectEvent]);

  const selectPrev = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEventRef.current?.event_id);
    if (idx > 0) {
      selectEvent(events[idx - 1]);
    }
  }, [events, selectEvent]);

  return {
    events,
    hasMore,
    hasEarlierEvents,
    loading,
    loadingMore,
    loadingEarlier,
    eventLoadError,
    totalEvents,
    hiddenEventsCount,
    selectedEvent,
    eventDetail,
    eventDetailLoadError,
    showDetailPanel,
    setShowDetailPanel,
    loadMoreEvents,
    loadEarlierEvents,
    loadEventDetail,
    showEventDetail,
    selectEvent,
    selectNext,
    selectPrev,
    // The live refresh and the annotation actions use these.
    loadEvents,
    reloadLoadedEvents,
    updateEvents,
    selectedEventRef,
    eventDetailAbortController,
  };
}
