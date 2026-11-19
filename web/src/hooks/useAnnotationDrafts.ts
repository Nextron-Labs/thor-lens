import { createContext, useContext, useState, useSyncExternalStore } from 'react';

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
  // The events with unsent text other than blanks.
  count: () => number;
}

// onChange hears every change, as a listener does.
export function createAnnotationDrafts(onChange?: () => void): AnnotationDrafts {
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
      onChange?.();
    },
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    count: () => [...drafts.values()].filter((draft) => draft.tag.trim() || draft.comment.trim()).length,
  };
}

export function useAnnotationDraft(drafts: AnnotationDrafts, eventId: string, field: keyof AnnotationDraft) {
  return useSyncExternalStore(drafts.subscribe, () => drafts.get(eventId, field));
}

// What the evidence details remember of each event of a case: its unsent
// comment and tag text and its open tab. It lives above the views, so that a
// view switch, another row or closed details keep it, and the details read it
// when they mount. A case that another tab closes keeps it in this tab; Close
// case and Switch case here discard it, and their dialogs say so.
export interface DetailsMemory {
  drafts: AnnotationDrafts;
  // The open tab by event ID, for the 50 events opened last.
  tabs: Record<string, string | null>;
}

// The details memories of the cases this tab opened, by case name.
export interface DetailsMemories {
  of: (caseName: string) => DetailsMemory;
  discard: (caseName: string) => void;
  // Whether any case has unsent text, which the page asks about on unload.
  pending: () => boolean;
  subscribe: (listener: () => void) => () => void;
}

export function createDetailsMemories(): DetailsMemories {
  const memories = new Map<string, DetailsMemory>();
  const listeners = new Set<() => void>();
  const notify = () => listeners.forEach((listener) => listener());
  return {
    of: (caseName) => {
      let memory = memories.get(caseName);
      if (!memory) {
        memory = { drafts: createAnnotationDrafts(notify), tabs: {} };
        memories.set(caseName, memory);
      }
      return memory;
    },
    discard: (caseName) => {
      if (memories.delete(caseName)) notify();
    },
    pending: () => [...memories.values()].some((memory) => memory.drafts.count() > 0),
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

export const DetailsMemoryContext = createContext<DetailsMemory | null>(null);

// The open case's memory. Outside a case, such as in a test that renders the
// details alone, each component has memory of its own.
export function useDetailsMemory(): DetailsMemory {
  const [own] = useState<DetailsMemory>(() => ({ drafts: createAnnotationDrafts(), tabs: {} }));
  return useContext(DetailsMemoryContext) ?? own;
}

const NO_SUBSCRIPTION = () => () => {};

// The open case's events with unsent text.
export function useUnsentDraftCount(): number {
  const memory = useContext(DetailsMemoryContext);
  return useSyncExternalStore(memory?.drafts.subscribe ?? NO_SUBSCRIPTION, () => memory?.drafts.count() ?? 0);
}
