// The timeline keyboard shortcuts: useKeyboard runs them, and the details
// pane goes back on the keys that close the details. The settings list them,
// KeyboardHints shows those that have a hint, and shortcutDocs.test.ts keeps
// the tables of README.md and docs/timeline-ui.md to them.

export interface KeyboardHandlers {
  onNext: () => void;
  onPrev: () => void;
  onToggleBookmark: () => void;
  onFocusSearch: () => void;
  onFocusTag: () => void;
  onOpenDetail: () => void;
  onCloseDetail: () => void;
  onClearBrushSelection: () => void;
  onAddEntityToExclusion: () => void;
  onAddPathToExclusion: () => void;
  onClearSearch: () => void;
}

export interface Shortcut {
  // The KeyboardEvent.key values that run it.
  keys: string[];
  handler: keyof KeyboardHandlers;
  // What it does, as the settings list it.
  label: string;
  // The key and the short label that the keyboard hints show.
  hint?: { key: string; label: string };
  // It acts on the event the evidence dialog of narrow screens shows, so it
  // stays on while that dialog is open.
  inEvidenceDialog?: boolean;
  // It acts on the search box the filters drawer of narrow screens shows, so
  // it stays on while that drawer is open.
  inFiltersDrawer?: boolean;
}

export const SHORTCUTS: Shortcut[] = [
  {
    keys: ['k', 'ArrowUp'],
    handler: 'onPrev',
    label: 'Previous event',
    hint: { key: 'ArrowUp', label: 'nav' },
  },
  {
    keys: ['j', 'ArrowDown'],
    handler: 'onNext',
    label: 'Next event',
    hint: { key: 'ArrowDown', label: 'nav' },
  },
  { keys: ['Enter', 'ArrowRight'], handler: 'onOpenDetail', label: 'Show detail pane' },
  {
    keys: ['ArrowLeft', 'Escape'],
    handler: 'onCloseDetail',
    label: 'Go back in reference inspection or hide detail pane',
  },
  {
    keys: ['b'],
    handler: 'onToggleBookmark',
    label: 'Toggle bookmark',
    hint: { key: 'b', label: 'bookmark' },
    inEvidenceDialog: true,
  },
  {
    keys: ['t'],
    handler: 'onFocusTag',
    label: 'Focus tag input',
    hint: { key: 't', label: 'tag' },
    inEvidenceDialog: true,
  },
  {
    keys: ['f'],
    handler: 'onAddEntityToExclusion',
    label: 'Add entity to exclusion filters',
    hint: { key: 'f', label: 'exclude' },
  },
  {
    keys: ['p'],
    handler: 'onAddPathToExclusion',
    label: 'Add parent path to exclusion filters',
    hint: { key: 'p', label: 'excl. path' },
  },
  {
    keys: ['d'],
    handler: 'onClearBrushSelection',
    label: 'Clear the histogram time range',
    hint: { key: 'd', label: 'clear range' },
  },
  {
    keys: ['c'],
    handler: 'onClearSearch',
    label: 'Clear search',
    hint: { key: 'c', label: 'clear search' },
    inFiltersDrawer: true,
  },
  {
    keys: ['/'],
    handler: 'onFocusSearch',
    label: 'Focus search',
    hint: { key: '/', label: 'search' },
    inFiltersDrawer: true,
  },
];

// The keys that close the details; with a referenced event open, the details
// pane takes them to go back to the event that references it.
export const CLOSE_DETAIL_KEYS = SHORTCUTS.find((shortcut) => shortcut.handler === 'onCloseDetail')!.keys;

const KEY_LABELS: Record<string, string> = {
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  Escape: 'Esc',
};

// How a key is printed on its key cap.
export function shortcutKeyLabel(key: string): string {
  return KEY_LABELS[key] ?? key;
}
