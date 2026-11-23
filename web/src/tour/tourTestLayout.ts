import { vi } from 'vitest';

// jsdom lays nothing out, so no element is "on screen" and no tour starts in
// the other tests. A test of the tours gives every element a box, except an
// element that is hidden or stands in a hidden one, as a view does that stays
// mounted while another one is shown.

const BOX = { left: 100, top: 100, right: 300, bottom: 150, width: 200, height: 50, x: 100, y: 100 };
const NO_BOX = { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0 };

function hidden(element: Element): boolean {
  for (let node: Element | null = element; node; node = node.parentElement) {
    if (node instanceof HTMLElement && (node.hidden || node.style.display === 'none')) return true;
  }
  return !element.isConnected;
}

// Restored by vi.restoreAllMocks().
export function stubLayout(): void {
  vi.spyOn(Element.prototype, 'getClientRects').mockImplementation(function clientRects(this: Element) {
    return (hidden(this) ? [] : [BOX]) as unknown as DOMRectList;
  });
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function boundingRect(this: Element) {
    return { ...(hidden(this) ? NO_BOX : BOX), toJSON: () => ({}) } as DOMRect;
  });
}
