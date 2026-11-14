import { useCallback } from 'react';
import * as api from '../api/client';
import type { ExclusionFilter } from '../api/types';
import type { CaseBootstrap } from './useCaseBootstrap';
import type { EventList } from './useEventList';
import type { FacetCounts } from './useFacetCounts';
import type { LiveCaseRefresh } from './useLiveCaseRefresh';
import type { TimelineFilters } from './useTimelineFilters';

type AnnotationActionsOptions = Pick<FacetCounts, 'refreshTags'>
  & Pick<CaseBootstrap, 'exclusionFilters' | 'setExclusionFilters'>
  & Pick<TimelineFilters, 'filters' | 'setFilters' | 'listFilter'>
  & Pick<
    EventList,
    'selectedEvent' | 'eventDetail' | 'loadEventDetail' | 'loadEvents' | 'updateEvents'
  >
  & Pick<LiveCaseRefresh, 'noteAnnotationsChanged' | 'timelineShownRef'>;

// The tags, bookmarks and exclusion filters the analyst adds and removes on
// the Timeline. The writes to one event leave its detail to the caller, which
// reloads it once for the Timeline and the inspected references alike
// (App's refreshAnnotatedEvent).
export function useAnnotationActions({
  refreshTags,
  exclusionFilters,
  setExclusionFilters,
  filters,
  setFilters,
  listFilter,
  selectedEvent,
  eventDetail,
  loadEventDetail,
  loadEvents,
  updateEvents,
  noteAnnotationsChanged,
  timelineShownRef,
}: AnnotationActionsOptions) {
  // Tag operations
  // Resolves to whether the tag was added; false when the event already had it.
  const addTagToEvent = useCallback(async (eventId: string, tag: string): Promise<boolean> => {
    const normalizedTag = tag.trim();
    if (!normalizedTag) return false;
    const created = await api.addTag(eventId, normalizedTag);
    if (created) noteAnnotationsChanged();
    await refreshTags();
    return created;
  }, [noteAnnotationsChanged, refreshTags]);

  const removeTagFromEvent = useCallback(async (eventId: string, tag: string) => {
    await api.removeTag(eventId, tag);
    noteAnnotationsChanged();
    await refreshTags();
  }, [noteAnnotationsChanged, refreshTags]);

  const clearAllTags = useCallback(async () => {
    const hadTagFilter = filters.selectedTags.length > 0 || filters.taggedBy.length > 0;
    await api.clearAllTags();
    noteAnnotationsChanged();
    // The server removes human-owned tags only. Agent tags and a protected
    // case-disposition tag can remain, so reload the authoritative facet.
    await refreshTags();
    setFilters((prev) => ({
      ...prev,
      selectedTags: [],
      taggedBy: [],
    }));
    if (selectedEvent) {
      await loadEventDetail(selectedEvent.event_id);
    }
    // Dropping an active tag filter changes listFilter, so the effect reloads
    // the list with the new filters. This closure still holds the old ones:
    // loading them then would abort that reload and refetch with the tag
    // filter. Without a tag filter nothing else reloads the rows' tags, except
    // that a hidden Timeline reloads them when it is shown.
    if (!hadTagFilter && timelineShownRef.current) {
      loadEvents(listFilter);
    }
  }, [
    filters.selectedTags,
    filters.taggedBy,
    selectedEvent,
    loadEventDetail,
    loadEvents,
    listFilter,
    noteAnnotationsChanged,
    refreshTags,
    setFilters,
    timelineShownRef,
  ]);

  // Exclusion filter operations
  // Resolves to the filter this call created, or undefined when the pattern was
  // already saved: that filter is not this call's to undo.
  const addExclusionFilter = useCallback(async (
    pattern: string,
    filterType: 'entity' | 'path' = 'entity',
  ): Promise<ExclusionFilter | undefined> => {
    const normalizedPattern = pattern.trim();
    if (!normalizedPattern) return;
    const added = await api.addExclusionFilter(normalizedPattern, filterType);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    // The exclusion key refreshes events, histogram data, and facet counts together.
    return added.created ? updatedFilters.find((filter) => filter.id === added.id) : undefined;
  }, [setExclusionFilters]);

  const removeExclusionFilter = useCallback(async (id: number): Promise<ExclusionFilter | undefined> => {
    const removedFilter = exclusionFilters.find((filter) => filter.id === id);
    await api.removeExclusionFilter(id);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    return removedFilter;
  }, [exclusionFilters, setExclusionFilters]);

  // Bookmark operations
  const setHumanBookmark = useCallback(async (eventId: string, bookmarked: boolean) => {
    if (bookmarked) {
      await api.setBookmark(eventId);
    } else {
      await api.deleteBookmark(eventId);
    }
    noteAnnotationsChanged();
    updateEvents((previousEvents) => previousEvents.map((event) => {
      if (event.event_id !== eventId) return event;
      const currentCategories = event.bookmark_categories || [];
      const bookmarkCategories = bookmarked
        ? [...new Set([...currentCategories, 'human' as const])]
        : currentCategories.filter((category) => category !== 'human');
      return {
        ...event,
        bookmarked: bookmarkCategories.length > 0,
        bookmark_categories: bookmarkCategories,
      };
    }));
  }, [noteAnnotationsChanged, updateEvents]);

  // The rows show how many comments an event has. A comment write sets the
  // count from the event's reloaded details, so the row changes at once.
  const setEventCommentCount = useCallback((eventId: string, count: number) => {
    updateEvents((previousEvents) => previousEvents.map((event) => (
      event.event_id === eventId ? { ...event, comment_count: count } : event
    )));
  }, [updateEvents]);

  const toggleBookmark = useCallback(async () => {
    if (!selectedEvent) return;
    const detailMatchesSelection = eventDetail?.event_id === selectedEvent.event_id;
    const currentCategories = detailMatchesSelection
      ? eventDetail.bookmark_categories || []
      : selectedEvent.bookmark_categories || [];
    const previousState = currentCategories.includes('human');
    await setHumanBookmark(selectedEvent.event_id, !previousState);
    return {
      eventId: selectedEvent.event_id,
      previousState,
      nextState: !previousState,
    };
  }, [selectedEvent, eventDetail, setHumanBookmark]);

  return {
    addTagToEvent,
    removeTagFromEvent,
    clearAllTags,
    addExclusionFilter,
    removeExclusionFilter,
    setHumanBookmark,
    setEventCommentCount,
    toggleBookmark,
  };
}
