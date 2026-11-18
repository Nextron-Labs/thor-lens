import { describe, expect, it } from 'vitest';
import readme from '../../../README.md?raw';
import timelineGuide from '../../../docs/timeline-ui.md?raw';
import { CASE_SHORTCUTS } from './useCaseKeyboard';

// The keys of each Case view shortcut as the documentation lists them: a range
// as its ends.
const SHORTCUT_KEYS = CASE_SHORTCUTS.map(({ keys, documented }) => documented ?? keys);

// The key names of the documentation.
const DOCUMENTED_KEYS: Record<string, string> = {
  Up: 'ArrowUp',
  Down: 'ArrowDown',
  Esc: 'Escape',
  Menu: 'ContextMenu',
};

// The keys of each row of the first table after the heading.
function documentedShortcutKeys(markdown: string, heading: string) {
  const lines = markdown.slice(markdown.indexOf(heading)).split('\n');
  const table = lines.slice(lines.findIndex((line) => line.startsWith('| Key')));
  const end = table.findIndex((line) => !line.startsWith('|'));
  return table.slice(2, end).map((row) => [...row.split('|')[1].matchAll(/`([^`]+)`/g)]
    .map(([, key]) => DOCUMENTED_KEYS[key] ?? key));
}

const sorted = (rows: string[][]) => rows.map((keys) => keys.join(' ')).sort();

describe('the documented Case view shortcuts', () => {
  it.each([
    ['README.md', readme, 'Case view shortcuts'],
    ['docs/timeline-ui.md', timelineGuide, '### Case view'],
  ])('%s lists every Case view shortcut once', (_, markdown, heading) => {
    expect(markdown).toContain(heading);
    expect(sorted(documentedShortcutKeys(markdown, heading))).toEqual(sorted(SHORTCUT_KEYS));
  });
});
