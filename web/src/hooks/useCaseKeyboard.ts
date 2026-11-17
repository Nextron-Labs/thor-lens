import { useEffect, useRef, type RefObject } from 'react';

// The Case view's keyboard shortcuts. They act while the Case view is shown,
// like the Timeline's shortcuts (useKeyboard) while the Timeline is: not in a
// text field, a dialog or an open menu, and not with Command, Ctrl or Alt.

export interface CaseKeyboardHandlers {
  // Makes the next (1) or previous (-1) item the current one.
  onMove: (step: 1 | -1) => void;
  onToggleChecked: () => void;
  // The verdict at index in the Verdict menu's order (CASE_VERDICT_KEYS).
  onVerdict: (index: number) => void;
  onRestore: () => void;
  onOpenMenu: () => void;
  onFocusSearch: () => void;
  // Returns whether there was a selection to clear.
  onClearChecked: () => boolean;
}

// The keys of the verdicts, in the order of the Verdict menu: the two
// confirmations, then the seven reasons to dismiss.
export const CASE_VERDICT_KEYS = ['1', '2', '3', '4', '5', '6', '7', '8', '9'];
export const CASE_RESTORE_KEY = '0';

export interface CaseShortcut {
  // The keys, as KeyboardEvent.key names them; Shift+F10 is F10 with Shift.
  keys: string[];
  // The keys as docs/timeline-ui.md and README.md list them, when they are a
  // range.
  documented?: string[];
  label: string;
}

export const CASE_SHORTCUTS: CaseShortcut[] = [
  { keys: ['j', 'ArrowDown'], label: 'Next item; it opens in the inspector' },
  { keys: ['k', 'ArrowUp'], label: 'Previous item' },
  { keys: ['x'], label: 'Select or unselect the item' },
  {
    keys: CASE_VERDICT_KEYS,
    documented: ['1', '9'],
    label: 'Verdict on the selected items, or on the item, in the order of the Verdict menu',
  },
  { keys: [CASE_RESTORE_KEY], label: 'Restore the items, or withdraw their confirmation' },
  { keys: ['Shift+F10', 'ContextMenu'], label: 'Open the event menu of the item' },
  { keys: ['/'], label: 'Search the lane' },
  { keys: ['Escape'], label: 'Clear the selection' },
];

// Text entry, modal content and an open menu keep every key.
const TEXT_ENTRY_OR_MODAL_SELECTOR =
  'input:not([type="checkbox"]), textarea, select, [contenteditable="true"], .mantine-Modal-root, [role="menu"]';

// A focused control of the Case view's own items gives the arrow keys to the
// items; any other control (the lanes, a menu button) keeps them.
const CASE_ITEM_SELECTOR = '.case-item';

// Runs the Case view's shortcuts while rootRef's view is shown. A key pressed
// in the view acts on it; one pressed elsewhere acts only while the view is
// laid out, so a hidden Case view leaves the Timeline's keys alone.
export function useCaseKeyboard(rootRef: RefObject<HTMLElement | null>, handlers: CaseKeyboardHandlers) {
  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey || event.defaultPrevented || event.isComposing) return;
      const root = rootRef.current;
      if (!root?.isConnected) return;
      const target = event.target instanceof Element ? event.target : null;
      const inView = Boolean(target && root.contains(target));
      if (!inView && root.getClientRects().length === 0) return;
      if (target?.closest(TEXT_ENTRY_OR_MODAL_SELECTOR)) return;
      // Narrow screens show the details of an event in a dialog over the view.
      if (!inView && document.querySelector('[data-evidence-dialog]')) return;

      const handlers = handlersRef.current;
      if (event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)) {
        // The event menu closes on a key pressed outside it.
        event.preventDefault();
        event.stopPropagation();
        handlers.onOpenMenu();
        return;
      }
      const arrow = event.key === 'ArrowDown' || event.key === 'ArrowUp';
      if (arrow && target && target !== document.body && !target.closest(CASE_ITEM_SELECTOR)) return;

      const verdict = CASE_VERDICT_KEYS.indexOf(event.key);
      if (verdict >= 0) {
        handlers.onVerdict(verdict);
      } else if (event.key === 'j' || event.key === 'ArrowDown') {
        handlers.onMove(1);
      } else if (event.key === 'k' || event.key === 'ArrowUp') {
        handlers.onMove(-1);
      } else if (event.key === 'x') {
        handlers.onToggleChecked();
      } else if (event.key === CASE_RESTORE_KEY) {
        handlers.onRestore();
      } else if (event.key === '/') {
        handlers.onFocusSearch();
      } else if (event.key === 'Escape') {
        if (!handlers.onClearChecked()) return;
      } else {
        return;
      }
      event.preventDefault();
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [rootRef]);
}
