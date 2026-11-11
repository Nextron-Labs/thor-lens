import type { EventsFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { expandTimeKinds } from './timeKind';

// The part of a Timeline query that is not a filter of the filter panel: the
// date window. The histogram and the event list cover different windows.
export type EventsFilterScope = Pick<
  EventsFilter,
  'from' | 'to' | 'minDate' | 'maxDate' | 'includeUntimed'
>;

function nonEmpty<T>(values: T[]): T[] | undefined {
  return values.length > 0 ? values : undefined;
}

// The query filter the Timeline requests send for the filter panel's state.
// `filters.search` is sent as given; the Timeline passes its debounced text.
export function buildEventsFilter(filters: Filters, scope: EventsFilterScope): EventsFilter {
  return {
    ...scope,
    objectTypes: nonEmpty(filters.selectedTypes),
    objectTypeMode: filters.objectTypeMode,
    // The Time Kind filter lists the spellings of a time kind as one entry.
    timeKinds: nonEmpty(expandTimeKinds(filters.selectedTimeKinds)),
    timeKindMode: filters.timeKindMode,
    timeBases: nonEmpty(filters.selectedTimeBases),
    timeBasisMode: filters.timeBasisMode,
    recordKinds: nonEmpty(filters.selectedRecordKinds),
    detectionBearing: filters.detectionBearing || undefined,
    search: filters.search || undefined,
    tags: nonEmpty(filters.selectedTags),
    tagLogic: filters.tagLogic,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minScore: filters.minScore > 0 ? filters.minScore : undefined,
    hostnames: nonEmpty(filters.selectedHostnames),
    scanStates: nonEmpty(filters.selectedScanStates),
  };
}
