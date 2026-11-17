import { useSyncExternalStore } from 'react';

export interface AnnotationDraft {
  tag: string;
  comment: string;
}

const EMPTY_DRAFT: AnnotationDraft = { tag: '', comment: '' };

// Unsent text belongs to the event it was typed for: a referenced event
// shows its own draft, and Back restores this one. The drafts live outside
// React state so that a keystroke re-renders only its field, not the pane
// with every tab; the pane reads a draft when it is saved.
export interface AnnotationDrafts {
  get: (eventId: string, field: keyof AnnotationDraft) => string;
  update: (eventId: string, field: keyof AnnotationDraft, update: (draft: string) => string) => void;
  subscribe: (listener: () => void) => () => void;
}

export function createAnnotationDrafts(): AnnotationDrafts {
  // Only events with unsent text keep an entry.
  const drafts = new Map<string, AnnotationDraft>();
  const listeners = new Set<() => void>();
  return {
    get: (eventId, field) => drafts.get(eventId)?.[field] ?? '',
    update: (eventId, field, update) => {
      if (!eventId) return;
      const previous = drafts.get(eventId) ?? EMPTY_DRAFT;
      const next = { ...previous, [field]: update(previous[field]) };
      if (next[field] === previous[field]) return;
      if (next.tag || next.comment) drafts.set(eventId, next);
      else drafts.delete(eventId);
      listeners.forEach((listener) => listener());
    },
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

export function useAnnotationDraft(drafts: AnnotationDrafts, eventId: string, field: keyof AnnotationDraft) {
  return useSyncExternalStore(drafts.subscribe, () => drafts.get(eventId, field));
}
