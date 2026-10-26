// The timeline keyboard shortcuts: useKeyboard runs them, and the details
// pane goes back on the keys that close the details. KeyboardHints shows the
// shortcuts that have a hint.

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
  // The key and the short label that the keyboard hints show.
  hint?: { key: string; label: string };
  // It acts on the event the evidence dialog of narrow screens shows, so it
  // stays on while that dialog is open.
  inEvidenceDialog?: boolean;
}

export const SHORTCUTS: Shortcut[] = [
  { keys: ['k', 'ArrowUp'], handler: 'onPrev', hint: { key: 'ArrowUp', label: 'nav' } },
  { keys: ['j', 'ArrowDown'], handler: 'onNext', hint: { key: 'ArrowDown', label: 'nav' } },
  { keys: ['Enter', 'ArrowRight'], handler: 'onOpenDetail' },
  { keys: ['ArrowLeft', 'Escape'], handler: 'onCloseDetail' },
  { keys: ['b'], handler: 'onToggleBookmark', hint: { key: 'b', label: 'bookmark' }, inEvidenceDialog: true },
  { keys: ['t'], handler: 'onFocusTag', hint: { key: 't', label: 'tag' }, inEvidenceDialog: true },
  { keys: ['f'], handler: 'onAddEntityToExclusion', hint: { key: 'f', label: 'exclude' } },
  { keys: ['p'], handler: 'onAddPathToExclusion', hint: { key: 'p', label: 'excl. path' } },
  { keys: ['d'], handler: 'onClearBrushSelection', hint: { key: 'd', label: 'deselect' } },
  { keys: ['c'], handler: 'onClearSearch', hint: { key: 'c', label: 'clear search' } },
  { keys: ['/'], handler: 'onFocusSearch', hint: { key: '/', label: 'search' } },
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
