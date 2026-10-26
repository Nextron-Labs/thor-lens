import { describe, expect, it } from 'vitest';
import readme from '../../../README.md?raw';
import timelineGuide from '../../../docs/timeline-ui.md?raw';

// The keys of every timeline shortcut, one row per shortcut, as
// KeyboardEvent.key names.
const SHORTCUT_KEYS = [
  ['k', 'ArrowUp'],
  ['j', 'ArrowDown'],
  ['Enter', 'ArrowRight'],
  ['ArrowLeft', 'Escape'],
  ['b'],
  ['t'],
  ['f'],
  ['p'],
  ['d'],
  ['c'],
  ['/'],
];

// The key names of the documentation.
const DOCUMENTED_KEYS: Record<string, string> = {
  Up: 'ArrowUp',
  Down: 'ArrowDown',
  Left: 'ArrowLeft',
  Right: 'ArrowRight',
  Esc: 'Escape',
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

describe('the documented shortcuts', () => {
  it.each([
    ['README.md', readme, 'Keyboard shortcuts:'],
    ['docs/timeline-ui.md', timelineGuide, '## Keyboard shortcuts'],
  ])('%s lists every timeline shortcut once', (_, markdown, heading) => {
    expect(sorted(documentedShortcutKeys(markdown, heading))).toEqual(sorted(SHORTCUT_KEYS));
  });
});
